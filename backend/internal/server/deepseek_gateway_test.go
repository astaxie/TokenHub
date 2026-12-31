package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeepSeekJevForwardsDeclaredControls(t *testing.T) {
	for _, tc := range []struct{ model, path, body string }{
		{"deepseek-flash", "/chat/completions", `{"messages":[{"role":"user","content":"Return json"}],"response_format":{"type":"json_object"},"tools":[{"type":"function","function":{"name":"lookup"}}],"tool_choice":"auto","logprobs":true,"top_logprobs":5}`},
		{"deepseek-v4-pro", "/chat/completions", `{"messages":[{"role":"user","content":"Look up"}],"thinking":{"type":"disabled"},"tools":[{"type":"function","function":{"name":"lookup"}}],"tool_choice":"required","top_p":0.7}`},
		{"deepseek-v4-flash-vision-exp", "/responses", `{"input":"Return json","text":{"format":{"type":"json_object"}},"top_logprobs":5}`},
	} {
		t.Run(tc.model, func(t *testing.T) {
			var body map[string]any
			if err := json.Unmarshal([]byte(tc.body), &body); err != nil {
				t.Fatal(err)
			}
			body["model"] = "auto-chat"
			history := []any{
				map[string]any{"role": "user", "content": "Return json"},
				map[string]any{"role": "assistant", "content": "{}"},
				map[string]any{"role": "user", "content": "Continue"},
			}
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := calls.Add(1)
				var got map[string]any
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				if r.URL.Path != tc.path || got["model"] != tc.model {
					t.Errorf("unexpected upstream request %s %v", r.URL.Path, got)
				}
				expected := body
				if tc.path == "/responses" && call > 1 {
					expected = map[string]any{"input": history}
					if _, ok := got["previous_response_id"]; ok {
						t.Error("stateless provider received a previous response ID")
					}
				}
				for key, want := range expected {
					if key != "model" && !reflect.DeepEqual(got[key], want) {
						t.Errorf("%s changed: got %v want %v", key, got[key], want)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.path == "/responses" {
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "resp_example", "object": "response", "status": "completed", "model": tc.model, "output": []any{}})
				} else {
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "chat_example", "model": tc.model, "choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "{}"}}}})
				}
			}))
			defer upstream.Close()
			server := newDeepSeekJevGateway(t, upstream.URL, tc.model)
			result := doJSON(t, server.Handler(), http.MethodPost, "/v1"+tc.path, body, "thk_semantic_test")
			if result.Code != 200 || calls.Load() != 1 {
				t.Fatalf("expected one successful call: %d %s calls=%d", result.Code, result.Body, calls.Load())
			}
			if tc.path != "/responses" {
				return
			}
			var first struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal([]byte(result.Body), &first); err != nil || first.ID == "" {
				t.Fatalf("missing response ID: %s", result.Body)
			}
			follow := map[string]any{"model": "auto-chat", "input": "Continue", "previous_response_id": first.ID}
			denied := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", follow, "thk_semantic_test")
			if denied.Code != http.StatusConflict || !strings.Contains(denied.Body, "jev_previous_route_unavailable") || calls.Load() != 1 {
				t.Fatalf("bound continuation: %d %s calls=%d", denied.Code, denied.Body, calls.Load())
			}
			fresh := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", map[string]any{"model": "auto-chat", "input": history}, "thk_semantic_test")
			if fresh.Code != http.StatusOK || calls.Load() != 2 {
				t.Fatalf("full history: %d %s calls=%d", fresh.Code, fresh.Body, calls.Load())
			}
		})
	}
}

func newDeepSeekJevGateway(t *testing.T, url string, ids ...string) *Server {
	t.Helper()
	server, _, _, policy := jevFixture(t)
	server.config.SemanticRoutingEnabled = false
	store := server.store.(*GormStore)
	models := providerModelsByID(deepSeekCatalogSources(t)["package"].Models)
	var rows []ProviderCatalogModel
	for _, id := range ids {
		rows = append(rows, models[id])
	}
	configureJevCandidates(t, store, policy, url, "deepseek", `{"catalog_id":"deepseek","responses_store":"on"}`, rows)
	return server
}

func configureJevCandidates(t *testing.T, store *GormStore, policy ModelRoutePolicy, url, providerType, options string, rows []ProviderCatalogModel) {
	t.Helper()
	for i, candidate := range policy.SemanticRouting.Candidates {
		model := rows[i%len(rows)]
		id := model.ID
		if model.ID == "" {
			t.Fatal("missing test model")
		}
		model.InputPriceUSDPer1M = 1
		store.AddProviderModel(providerModelFromCatalog(candidate.ProviderID, model))
		if err := store.db.Model(&Provider{}).Where("id = ?", candidate.ProviderID).Updates(map[string]any{"type": providerType, "base_url": url, "options": options}).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.db.Model(&ModelRoute{}).Where("id = ?", policy.Routes[i].RouteID).Update("provider_model", id).Error; err != nil {
			t.Fatal(err)
		}
		policy.SemanticRouting.Candidates[i].ProviderModel = id
	}
	if _, err := store.UpdateModelRoutePolicy("auto-chat", policy); err != nil {
		t.Fatal(err)
	}
}

func TestDeepSeekJevPreservesStatelessImageHistory(t *testing.T) {
	var recorded recordedResponses
	upstream := httptest.NewServer(recorded.handler("resp_vision"))
	defer upstream.Close()
	s := newDeepSeekJevGateway(t, upstream.URL, "deepseek-v4-flash-vision-exp")
	img := imageDataURL("X", 1100)
	for i, body := range []string{imageTurn("auto-chat", img), continuedImageTurn("auto-chat", img, "again")} {
		res := postResponses(t, s.Handler(), body, "thk_semantic_test", "vision-session")
		if res.Code != 200 || recorded.calls() != i+1 {
			t.Fatalf("turn %d: %d %s calls=%d", i, res.Code, res.Body, recorded.calls())
		}
		got := upstreamObject(t, recorded.last())
		if got["store"] != false || got["previous_response_id"] != nil || !reflect.DeepEqual(got["input"], upstreamObject(t, []byte(body))["input"]) {
			t.Errorf("turn %d: stateless image history was rewritten (store=%v previous=%v)", i, got["store"], got["previous_response_id"])
		}
	}
}

func TestDeepSeekJevChoosesCompatibleSearchModel(t *testing.T) {
	var recorded recordedResponses
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorded.handler(NewID("resp"))(w, r)
	}))
	defer upstream.Close()
	s := newDeepSeekJevGateway(t, upstream.URL, "deepseek-flash", "deepseek-v4-pro")
	for _, tc := range []struct{ tool, want string }{
		{`{"type":"web_search"}`, "deepseek-v4-pro"},
		{`{"type":"tool_search","execution":"client"}`, "deepseek-flash"},
	} {
		res := postResponses(t, s.Handler(), `{"model":"auto-chat","input":"Search","tools":[`+tc.tool+`],"tool_choice":"auto"}`, "thk_semantic_test", "")
		if res.Code != 200 {
			t.Fatalf("%s: %d %s", tc.tool, res.Code, res.Body)
		}
		if got := upstreamObject(t, recorded.last())["model"]; got != tc.want {
			t.Errorf("%s reached %v, want %s", tc.tool, got, tc.want)
		}
	}
}

func TestIndependentHostDoesNotInheritDeepSeekProfile(t *testing.T) {
	var recorded recordedResponses
	upstream := httptest.NewServer(recorded.handler("resp_independent"))
	defer upstream.Close()
	s, _, _, policy := jevFixture(t)
	s.config.SemanticRoutingEnabled = false
	store := s.store.(*GormStore)
	models, err := defaultModelCatalog("../../../data/model-catalog.yaml")
	if err != nil {
		t.Fatal(err)
	}
	const id = "deepseek-flash"
	for _, m := range models {
		if m.Name == id {
			store.AddModel(m)
		}
	}
	for i, candidate := range policy.SemanticRouting.Candidates {
		patchDeepSeekTestCatalog(t, s, candidate.ProviderID, upstream.URL, "ollama-cloud", ProviderOpenAICompatible, id)
		if err := store.db.Model(&ModelRoute{}).Where("id = ?", policy.Routes[i].RouteID).Update("provider_model", id).Error; err != nil {
			t.Fatal(err)
		}
		policy.SemanticRouting.Candidates[i].ProviderModel = id
	}
	if _, err := store.UpdateModelRoutePolicy("auto-chat", policy); err != nil {
		t.Fatal(err)
	}
	checkIndependentContinuation(t, s, &recorded)

	// Move back to the original provider without reimporting the inventory.
	// Its native controls and stateless image history must apply again.
	for _, candidate := range policy.SemanticRouting.Candidates {
		patchDeepSeekTestCatalog(t, s, candidate.ProviderID, upstream.URL, "deepseek", "deepseek")
	}
	img := imageDataURL("X", 1100)
	for _, body := range []string{imageTurn("auto-chat", img), continuedImageTurn("auto-chat", img, "again")} {
		res := postResponses(t, s.Handler(), body, "thk_semantic_test", "back-to-direct")
		got := upstreamObject(t, recorded.last())
		if res.Code != 200 || got["store"] != false || got["previous_response_id"] != nil || !reflect.DeepEqual(got["input"], upstreamObject(t, []byte(body))["input"]) {
			t.Fatalf("official image history after switch: status=%d store=%v previous=%v", res.Code, got["store"], got["previous_response_id"])
		}
	}
	bad := postResponses(t, s.Handler(), `{"model":"auto-chat","input":"test","thinking":{"type":"disabled"}}`, "thk_semantic_test", "")
	if bad.Code != http.StatusServiceUnavailable || recorded.calls() != 4 {
		t.Fatalf("Chat-only control sent to Responses: status=%d calls=%d", bad.Code, recorded.calls())
	}
}

func TestIndependentHostRetainsInventoryAfterCatalogSwitch(t *testing.T) {
	sources := deepSeekCatalogSources(t)
	for _, source := range []string{"source", "builtin", "package", "legacy-builtin"} {
		t.Run(source, func(t *testing.T) {
			var recorded recordedResponses
			upstream := httptest.NewServer(recorded.handler("resp_independent"))
			defer upstream.Close()
			s, _, _, policy := jevFixture(t)
			s.config.SemanticRoutingEnabled = false
			store := s.store.(*GormStore)
			entries := builtinProviderCatalog(true)
			for i := range entries {
				if entries[i].ID != "deepseek" {
					continue
				}
				if source == "legacy-builtin" {
					for _, m := range entries[i].Models {
						delete(m.Metadata, "provider_catalog_id")
						delete(m.Metadata, "provider_model_id")
					}
				} else {
					entries[i] = sources[source]
				}
			}
			if err := store.SaveProviderCatalogSnapshot(entries, "builtin", time.Now()); err != nil {
				t.Fatal(err)
			}
			query := doJSON(t, s.Handler(), http.MethodGet, "/api/admin/provider-catalog/deepseek", nil, "")
			var catalog struct {
				Data ProviderCatalogEntry `json:"data"`
			}
			if query.Code != http.StatusOK || json.Unmarshal([]byte(query.Body), &catalog) != nil {
				t.Fatalf("catalog query: %d %.200s", query.Code, query.Body)
			}
			row := providerModelsByID(catalog.Data.Models)["deepseek-flash"]
			if source != "legacy-builtin" && (row.Metadata["provider_catalog_id"] != "deepseek" || row.Metadata["provider_model_id"] != row.ID) {
				t.Fatalf("missing provenance for %s", source)
			}
			row.InputPriceUSDPer1M = 1
			for i, c := range policy.SemanticRouting.Candidates {
				if err := store.db.Model(&Provider{}).Where("id = ?", c.ProviderID).Updates(map[string]any{"type": "deepseek", "options": `{"catalog_id":"deepseek"}`}).Error; err != nil {
					t.Fatal(err)
				}
				payload := ProviderModelImportRequest{ProviderID: c.ProviderID, Models: []ProviderCatalogModel{row}}
				res := doJSON(t, s.Handler(), http.MethodPost, "/api/admin/provider-models/import", payload, "")
				if res.Code != http.StatusCreated {
					t.Fatal(res.Body)
				}
				if err := store.db.Model(&ModelRoute{}).Where("id = ?", policy.Routes[i].RouteID).Update("provider_model", row.ID).Error; err != nil {
					t.Fatal(err)
				}
				policy.SemanticRouting.Candidates[i].ProviderModel = row.ID
			}
			if _, err := store.UpdateModelRoutePolicy("auto-chat", policy); err != nil {
				t.Fatal(err)
			}
			// Omitting selected_models leaves previously imported inventory in place.
			for _, candidate := range policy.SemanticRouting.Candidates {
				patchDeepSeekTestCatalog(t, s, candidate.ProviderID, upstream.URL, "ollama-cloud", ProviderOpenAICompatible)
			}
			checkIndependentContinuation(t, s, &recorded)
		})
	}
}

func patchDeepSeekTestCatalog(t *testing.T, s *Server, providerID, upstream, catalogID, providerType string, models ...string) {
	t.Helper()
	patch := map[string]any{
		"catalog_id": catalogID, "type": providerType, "base_url": "https://example.com",
		"options": map[string]string{"responses_store": "on"},
	}
	if len(models) > 0 {
		patch["selected_models"] = models
	}
	res := doJSON(t, s.Handler(), http.MethodPatch, "/api/admin/providers/"+providerID, patch, "")
	var updated ProviderCreateResult
	if res.Code != http.StatusOK || json.Unmarshal([]byte(res.Body), &updated) != nil || updated.ImportedModels != len(models) {
		t.Fatalf("catalog switch to %s: %d %.200s", catalogID, res.Code, res.Body)
	}
	// Point the validated provider at the in-process test server.
	if err := s.store.(*GormStore).db.Model(&Provider{}).Where("id = ?", providerID).Update("base_url", upstream).Error; err != nil {
		t.Fatal(err)
	}
}

func checkIndependentContinuation(t *testing.T, s *Server, recorded *recordedResponses) {
	t.Helper()
	body := map[string]any{"model": "auto-chat", "input": "test"}
	first := doJSON(t, s.Handler(), http.MethodPost, "/v1/responses", body, "thk_semantic_test")
	if first.Code != 200 {
		t.Fatal(first.Body)
	}
	body["previous_response_id"] = upstreamObject(t, []byte(first.Body))["id"]
	next := doJSON(t, s.Handler(), http.MethodPost, "/v1/responses", body, "thk_semantic_test")
	if next.Code != 200 || recorded.calls() != 2 || previousResponseID(t, recorded.last()) != "resp_independent" {
		t.Fatalf("independent continuation: %d %s calls=%d", next.Code, next.Body, recorded.calls())
	}
}

func TestIndependentHostStoresImagesFromLegacyDeepSeekTemplate(t *testing.T) {
	for _, source := range []string{"standard", "deepseek-api", deepSeekBuiltinSource} {
		t.Run(source, func(t *testing.T) {
			var recorded recordedResponses
			upstream := httptest.NewServer(recorded.handler("resp_legacy"))
			defer upstream.Close()
			s, _, _, policy := jevFixture(t)
			s.config.SemanticRoutingEnabled = false
			legacy := providerModelsByID(deepSeekCatalogSources(t)["standard"].Models)["deepseek-v4-flash"]
			// Older templates declared statelessness before request profiles existed.
			delete(legacy.Metadata, "request_parameter_profile")
			if source != "standard" {
				delete(legacy.Metadata, "provider_catalog_id")
				delete(legacy.Metadata, "provider_model_id")
				legacy.Metadata["source"] = "builtin"
				legacy.Metadata["upstream_source"] = source
			}
			if legacy.Metadata["responses_stateful"] != "false" {
				t.Fatal("expected stateless standard template")
			}
			configureJevCandidates(t, s.store.(*GormStore), policy, upstream.URL, ProviderOpenAICompatible, `{"catalog_id":"ollama-cloud","responses_store":"on"}`, []ProviderCatalogModel{legacy})
			img := imageDataURL("X", 1100)
			first := postResponses(t, s.Handler(), imageTurn("auto-chat", img), "thk_semantic_test", "independent")
			if first.Code != 200 || !upstreamBool(t, recorded.last(), "store") {
				t.Errorf("expected storage on independent host, got %d", first.Code)
			}
			s.config.MaxMultimodalRequestBytes = 1000
			next := postResponses(t, s.Handler(), continuedImageTurn("auto-chat", img, "again"), "thk_semantic_test", "independent")
			if next.Code != 200 || recorded.calls() != 2 || previousResponseID(t, recorded.last()) != "resp_legacy" {
				t.Fatalf("independent replay: %d %s calls=%d", next.Code, next.Body, recorded.calls())
			}
			if legacy.Metadata["responses_stateful"] != "false" {
				t.Fatal("mutated template provenance")
			}
		})
	}
}

func TestIndependentHostUsingDeepSeekAdapterWithoutCatalog(t *testing.T) {
	var recorded recordedResponses
	upstream := httptest.NewServer(recorded.handler("resp_independent"))
	defer upstream.Close()
	s, _, _, policy := jevFixture(t)
	s.config.SemanticRoutingEnabled = false
	row := providerModelsByID(deepSeekCatalogSources(t)["standard"].Models)["deepseek-flash"]
	configureJevCandidates(t, s.store.(*GormStore), policy, upstream.URL, "deepseek", `{"responses_store":"on"}`, []ProviderCatalogModel{row})
	checkIndependentContinuation(t, s, &recorded)
	direct := Provider{Type: "deepseek", BaseURL: "https://api.deepseek.com/v1"}
	model := scopedJevModel(providerModelFromCatalog("direct", row), direct)
	if model.Metadata["responses_stateful"] != "false" || model.Metadata["request_parameter_profile"] != jevDeepSeekProfile {
		t.Fatal("official direct provider lost its request contract")
	}
}

func TestDeepSeekMixedOriginsUsePerResourceAdmission(t *testing.T) {
	const official, independent = "https://api.deepseek.com", "https://example.org/v1"
	s, base, _, policy := jevFixture(t)
	s.config.SemanticRoutingEnabled = false
	store := s.store.(*GormStore)
	row := providerModelsByID(deepSeekCatalogSources(t)["standard"].Models)["deepseek-flash"]
	configureJevCandidates(t, store, policy, official, "deepseek", "{}", []ProviderCatalogModel{row})
	for _, m := range store.ListModels() {
		if m.Name == "auto-chat" {
			base.Call.Model = m
		}
	}
	for i, host := range []string{official, independent} {
		_, err := store.AddProviderResource(ProviderResource{
			ProviderID: policy.SemanticRouting.Candidates[0].ProviderID, Name: host, BaseURL: host, Priority: i + 1,
			ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", Healthy: true, Status: StatusActive,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	routes, err := store.SelectRouteCandidates("auto-chat")
	if err != nil {
		t.Fatal(err)
	}
	var req ChatCompletionRequest
	if err := json.Unmarshal([]byte(`{"model":"auto-chat","messages":[{"role":"user","content":"test"}],"tool_choice":"required","tools":[{"type":"deepseek_web_search"}]}`), &req); err != nil {
		t.Fatal(err)
	}
	for _, reverse := range []bool{false, true} {
		if reverse {
			slices.Reverse(routes)
		}
		for _, bound := range []bool{false, true} {
			routed := base
			routed.Routes = slices.Clone(routes)
			if bound {
				routed.Affinity = &RequestAffinity{}
			}
			if err := s.applySemanticRouting(context.Background(), &routed, req, nil); err != nil {
				t.Fatal(err)
			}
			if len(routed.Routes) != 1 || routed.Routes[0].Provider.BaseURL != independent || routed.Routes[0].responsesStateless {
				t.Fatalf("reverse=%v bound=%v: expected only independent route, got %d", reverse, bound, len(routed.Routes))
			}
		}
	}
}

func TestJevAdmissionReusesEquivalentResourceContracts(t *testing.T) {
	s, routed, _, policy := jevFixture(t)
	s.config.SemanticRoutingEnabled = false
	first := routed.Routes[0]
	for i := 0; i < 249; i++ {
		additional := first
		additional.Resource = &ProviderResource{ID: NewID("resource")}
		routed.Routes = append(routed.Routes, additional)
	}
	calls := 0
	err := s.applyJevRouting(context.Background(), &routed, "test", true, func(ProviderModel, bool) jevAdmission {
		calls++
		return jevAdmission{}
	})
	if err != nil || calls != len(policy.SemanticRouting.Candidates) || len(routed.Routes) != len(policy.SemanticRouting.Candidates)+249 {
		t.Fatalf("equivalent resources: checks=%d routes=%d err=%v", calls, len(routed.Routes), err)
	}
}
