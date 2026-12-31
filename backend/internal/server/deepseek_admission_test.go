package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func deepSeekCatalogSources(t *testing.T) map[string]ProviderCatalogEntry {
	t.Helper()
	local, err := loadLocalProviderCatalog("../../../data/provider-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../../data/builtin-plugins/providers/deepseek/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	sources := map[string]ProviderCatalogEntry{"package": normalizeProviderCatalogEntry("deepseek", raw), "builtin": deepSeekBuiltinCatalogEntry()}
	for _, entry := range local {
		if entry.ID == "deepseek" {
			sources["source"] = entry
		}
	}
	if sources["source"].ID == "" {
		t.Fatal("missing DeepSeek provider")
	}
	models, err := defaultModelCatalog("../../../data/model-catalog.yaml")
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore()
	ids := []string{"deepseek-flash", "deepseek-v4-flash", "deepseek-v4-flash-vision-exp", "deepseek-v4-pro"}
	for _, model := range models {
		if slices.Contains(ids, model.Name) {
			store.AddModel(model)
		}
	}
	sources["standard"] = (&Server{store: store}).providerCatalogEntryWithSelectedStandardModels(ProviderCatalogEntry{ID: "deepseek"}, ids, "")
	return sources
}

func TestDeepSeekCatalogAdmission(t *testing.T) {
	for source, entry := range deepSeekCatalogSources(t) {
		models := providerModelsByID(entry.Models)
		for _, id := range []string{"deepseek-flash", "deepseek-v4-flash", "deepseek-v4-flash-vision-exp", "deepseek-v4-pro"} {
			t.Run(source+"/"+id, func(t *testing.T) {
				row, ok := models[id]
				if !ok {
					t.Fatal("missing model")
				}
				m := providerModelFromCatalog("native", row)
				if slices.Contains(m.SupportedParameters, "max_completion_tokens") || m.Metadata["responses_stateful"] != "false" {
					t.Fatalf("unexpected DeepSeek wire contract: %v, stateful=%q", m.SupportedParameters, m.Metadata["responses_stateful"])
				}
				checkDeepSeekAdmission(t, m)
				if id == "deepseek-v4-pro" {
					if !strings.Contains(m.Metadata["top_p_note"], "tools") || slices.Contains(m.InputModalities, "image") {
						t.Fatal("incorrect Pro sampling or image support")
					}
				} else {
					if !slices.Contains(m.InputModalities, "image") || m.Metadata["model_version"] != "DeepSeek-V4.1-Flash-1214" {
						t.Fatal("missing Flash image or version metadata")
					}
					if id != "deepseek-flash" && (m.Metadata["lifecycle_status"] != "redirected" || m.Metadata["replacement_model"] != "deepseek-flash") {
						t.Fatal("missing compatibility redirect")
					}
				}
			})
		}
	}
}

func checkDeepSeekAdmission(t *testing.T, m ProviderModel) {
	t.Helper()
	const tools = `"tools":[{"type":"function","function":{"name":"find"}}],`
	for _, tc := range []struct {
		extra  string
		reject bool
	}{
		{`"max_tokens":512`, false},
		{`"max_completion_tokens":512`, true},
		{`"max_output_tokens":512`, true},
		{`"response_format":{"type":"json_object"}`, false},
		{tools + `"tool_choice":"auto"`, false},
		{`"logprobs":true,"top_logprobs":20`, false},
		{`"top_p":0.7`, false},
		{tools + `"tool_choice":"required","reasoning_effort":"none"`, false},
		{tools + `"tool_choice":"required","reasoning_effort":" none "`, false},
		{tools + `"tool_choice":"required","reasoning_effort":"n\u006fne"`, false},
		{tools + `"tool_choice":{"type":"function","function":{"name":"find"}},"thinking":{"type":"disabled"}`, false},
		{`"tools":[{"type":"deepseek_web_search"}],"tool_choice":"required"`, true},
		{`"tools":[{"type":"deepseek_read_url"}],"tool_choice":"required","thinking":{"type":"enabled"}`, true},
		{`"tools":[{"type":"deepseek_web_search"}],"tool_choice":"required","reasoning_effort":"none"`, true},
		{`"tools":[{"type":"deepseek_read_url"}],"tool_choice":"auto"`, false},
		{tools + `"tool_choice":"required"`, true},
		{tools + `"tool_choice":{"type":"function","function":{"name":"find"}}`, true},
		{tools + `"tool_choice":"required","thinking":{"type":"enabled"},"reasoning_effort":"none"`, true},
		{`"response_format":{"type":"json_schema"}`, true},
		{`"top_logprobs":5`, true},
		{`"logprobs":true,"top_logprobs":21`, true},
		{`"logprobs":"false"`, true},
		{`"logprobs":false,"top_logprobs":0`, true},
		{`"logprobs":true,"top_logprobs":0,"tool_choice":null,"response_format":null`, false},
		{`"text":{"format":{"type":"json_object"}}`, true},
		{`"parallel_tool_calls":true`, true},
	} {
		var req ChatCompletionRequest
		if err := json.Unmarshal([]byte(`{"model":"auto-chat","messages":[{"role":"user","content":"Return json"}],`+tc.extra+`}`), &req); err != nil {
			t.Fatal(err)
		}
		if got := jevChatAdmission(m, req, true); got.rejected() != tc.reject {
			t.Errorf("Chat %s: unexpected admission %+v", tc.extra, got)
		}
	}
	for _, tc := range []struct {
		extra  string
		reject bool
	}{
		{`"max_output_tokens":512`, false},
		{`"tools":[{"type":"web_search"}],"tool_choice":"auto"`, m.UpstreamModel != "deepseek-v4-pro"},
		{`"tools":[{"type":"tool_search","execution":"client"}]`, m.UpstreamModel == "deepseek-v4-pro"},
		{`"tools":[{"type":"tool_search","execution":"server"}]`, true},
		{`"tools":[{"type":"custom","name":"apply_patch"}]`, false},
		{`"tools":[{"type":"custom","name":"other"}]`, true},
		{`"tools":[{"type":"file_search"}]`, true},
		{`"tools":[{"type":"deepseek_read_url"},{"type":"deepseek_web_search"}]`, false},
		{`"tools":[{"type":"deepseek_web_search"}],"tool_choice":"required"`, true},
		{`"tools":[{"type":"deepseek_read_url"}],"tool_choice":"required"`, true},
		{`"tools":[{"type":"function","name":"lookup"}],"tool_choice":"required"`, false},
		{`"tools":[{"type":"web_search"},{"type":"deepseek_read_url"}]`, true},
		{`"max_tokens":512`, true},
		{`"max_completion_tokens":512`, true},
		{`"previous_response_id":"resp_example"`, true},
		{`"previous_response_id":null`, false},
		{`"top_logprobs":5`, false},
		{`"text":{"format":{"type":"json_object"}}`, false},
		{`"text":{"format":{"type":"json_schema","name":"info","schema":{"type":"object"}}}`, false},
		{`"text":{"format":{"type":"json_schema"}}`, true},
		{`"thinking":{"type":"disabled"}`, true},
		{`"tools":[{"type":"function","name":"find"}],"tool_choice":"auto"`, false},
		{`"logprobs":true`, true},
		{`"response_format":{"type":"json_object"}`, true},
		{`"top_logprobs":-1`, true},
	} {
		var req ResponsesRequest
		if err := json.Unmarshal([]byte(`{"model":"auto-chat","input":"Return json",`+tc.extra+`}`), &req); err != nil {
			t.Fatal(err)
		}
		if got := jevResponsesAdmission(m, req, true); got.rejected() != tc.reject {
			t.Errorf("Responses %s: unexpected admission %+v", tc.extra, got)
		}
	}
}

func TestDeepSeekLegacyBudgetDeclarationDoesNotBypassAdmission(t *testing.T) {
	m := providerModelFromCatalog("native", deepSeekBuiltinCatalogEntry().Models[0])
	m.SupportedParameters = append(m.SupportedParameters, "max_completion_tokens")
	var req ChatCompletionRequest
	if err := json.Unmarshal([]byte(`{"messages":[{"role":"user","content":"test"}],"max_completion_tokens":512}`), &req); err != nil {
		t.Fatal(err)
	}
	if got := jevChatAdmission(m, req, true).first(); got.Parameter != "max_completion_tokens" || got.Reason != "parameter_not_declared" {
		t.Fatalf("accepted stale fallback declaration: %+v", got)
	}
	delete(m.Metadata, "request_parameter_profile")
	if got := jevChatAdmission(m, req, true); got.rejected() {
		t.Fatalf("DeepSeek constraint leaked to an unprofiled route: %+v", got)
	}
}

func TestDeepSeekRetirementIsScopedToOfficialCatalog(t *testing.T) {
	sources := deepSeekCatalogSources(t)
	store := NewMemoryStore()
	app := New(store)
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	direct := Provider{ID: "direct", Type: "deepseek", Options: map[string]string{"catalog_id": "deepseek"}}
	other := Provider{ID: "hosted", Type: ProviderOpenAICompatible, Options: map[string]string{"catalog_id": "independent"}}
	for _, source := range []string{"source", "package", "builtin"} {
		entry := sources[source]
		if err := store.SaveProviderCatalogSnapshot([]ProviderCatalogEntry{entry}, "test", time.Now()); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"deepseek-chat", "deepseek-reasoner"} {
			row := providerModelsByID(entry.Models)[id]
			if source != "builtin" && (row.Metadata["shutdown_date"] != "2026-07-24" || row.Metadata["replacement_model"] != "deepseek-flash" || row.InputPriceUSDPer1M != 0 || row.CacheReadPriceUSDPer1M != 0 || row.OutputPriceUSDPer1M != 0) {
				t.Errorf("%s: stale retirement or price on %s", source, id)
			}
			route := ModelRoute{ProviderModel: id}
			if err := app.validateCatalogModelPublication(direct, route); err == nil || AsHTTPError(err).Code != "provider_model_retired" {
				t.Errorf("%s: retired %s publication: %v", source, id, err)
			}
			if err := app.validateCatalogModelPublication(other, route); err != nil {
				t.Errorf("%s: retirement leaked to another provider: %v", source, err)
			}
		}
	}
}

func TestDeepSeekRetirementWithoutCatalogService(t *testing.T) {
	app := &Server{store: NewMemoryStore()}
	route := ModelRoute{ProviderModel: "deepseek-chat"}
	for _, id := range []string{"deepseek", "independent"} {
		err := app.validateCatalogModelPublication(Provider{Options: map[string]string{"catalog_id": id}}, route)
		if id == "deepseek" && (err == nil || AsHTTPError(err).Code != "provider_model_retired") || id != "deepseek" && err != nil {
			t.Fatalf("catalog %q: %v", id, err)
		}
	}
}

func TestDeepSeekRequestScopePreservesDeclaredContracts(t *testing.T) {
	for _, tc := range []struct{ source, target string }{
		{providerCatalogLocalSource, "deepseek"},
		{"builtin", "deepseek"},
		{"tokenhub-standard-catalog", "deepseek"},
		{"manual", "independent"},
	} {
		metadata := map[string]string{
			"source": tc.source, "provider_catalog_id": "deepseek",
			"request_parameter_profile": jevDeepSeekProfile, "responses_stateful": "false",
		}
		got := scopedRequestMetadata(metadata, tc.target)
		if got["request_parameter_profile"] != jevDeepSeekProfile || got["responses_stateful"] != "false" {
			t.Errorf("%s -> %s lost declared contract: %v", tc.source, tc.target, got)
		}
	}
}

func TestDeepSeekManualProviderRetirementWithoutCatalogID(t *testing.T) {
	for _, tc := range []struct {
		name, base string
		retired    bool
	}{
		{"default", "", true},
		{"official", "https://api.deepseek.com", true},
		{"versioned", "https://API.DeepSeek.com:443/v1/", true},
		{"independent", "https://api.deepseek.com.example.org/v1", false},
		{"independent-path", "https://example.org/api.deepseek.com", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewMemoryStore()
			s := New(store)
			t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
			create := doJSON(t, s.Handler(), http.MethodPost, "/api/admin/providers", map[string]any{
				"name": "Manual DeepSeek", "type": "deepseek", "base_url": tc.base, "api_key": "synthetic", "healthy": true,
			}, "")
			var created ProviderCreateResult
			if create.Code != http.StatusCreated || json.Unmarshal([]byte(create.Body), &created) != nil {
				t.Fatalf("create: %d %.180s", create.Code, create.Body)
			}
			provider, found := store.GetProvider(created.Provider.ID)
			if !found || provider.Options["catalog_id"] != "" {
				t.Fatal("expected an uncatalogued provider")
			}
			for _, id := range []string{"deepseek-chat", "deepseek-reasoner"} {
				route := ModelRoute{ProviderID: provider.ID, ProviderModel: id, ModelName: "alias-" + id, Status: StatusActive}
				if err := s.validateCatalogModelPublication(provider, route); (err != nil) != tc.retired || err != nil && AsHTTPError(err).Code != "provider_model_retired" {
					t.Errorf("unimported %s on %s: %v", id, provider.BaseURL, err)
				}
				row := ProviderCatalogModel{ID: id, Type: "chat", InputPriceUSDPer1M: 1, OutputPriceUSDPer1M: 2}
				imp := doJSON(t, s.Handler(), http.MethodPost, "/api/admin/provider-models/import", ProviderModelImportRequest{ProviderID: provider.ID, Models: []ProviderCatalogModel{row}}, "")
				if imp.Code != http.StatusCreated {
					t.Fatal(imp.Body)
				}
				store.AddModel(Model{Name: route.ModelName, Modality: "chat", Status: StatusActive})
				res := doJSON(t, s.Handler(), http.MethodPost, "/api/admin/routing-rules", route, "")
				if tc.retired && (res.Code != 400 || !strings.Contains(res.Body, "provider_model_retired")) || !tc.retired && res.Code != http.StatusCreated {
					t.Errorf("imported %s on %s: %d %.180s", id, provider.BaseURL, res.Code, res.Body)
				}
			}
		})
	}
}

func TestDeepSeekPublicationUsesPinnedResourceOrigin(t *testing.T) {
	store := NewMemoryStore()
	s := New(store)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	provider := store.AddProvider(Provider{ID: "manual", Name: "Manual", Type: "deepseek", BaseURL: "https://api.deepseek.com", Status: StatusActive, Healthy: true})
	for _, tc := range []struct {
		name, base string
		retired    bool
	}{
		{"direct", "https://api.deepseek.com/v1", true},
		{"hosted", "https://example.org/v1", false},
	} {
		resource, err := store.AddProviderResource(ProviderResource{ID: tc.name, ProviderID: provider.ID, Name: tc.name, BaseURL: tc.base, ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", Healthy: true, Status: StatusActive})
		if err != nil {
			t.Fatal(err)
		}
		route := ModelRoute{ProviderID: provider.ID, ProviderResourceID: resource.ID, ProviderModel: "deepseek-chat"}
		err = s.validateCatalogModelPublication(provider, route)
		if (err != nil) != tc.retired || err != nil && AsHTTPError(err).Code != "provider_model_retired" {
			t.Fatalf("resource %s: %v", tc.name, err)
		}
	}
}

func TestDeepSeekGroupPublicationFollowsResourceHosts(t *testing.T) {
	const official, independent = "https://api.deepseek.com", "https://example.org/v1"
	for _, tc := range []struct {
		name, base, override, group string
		healthy, retired            bool
	}{
		{"independent-group", official, independent, "pool", true, true},
		{"official-group", independent, official, "pool", true, true},
		{"implicit-independent", official, independent, "", true, true},
		{"implicit-official", independent, official, "", true, true},
		{"inherits-official", official, "", "pool", true, true},
		{"unavailable-falls-back", official, independent, "pool", false, true},
		{"other-group", independent, official, "other", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewMemoryStore()
			s := New(store)
			t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
			provider := store.AddProvider(Provider{ID: "manual", Name: "Manual", Type: "deepseek", BaseURL: tc.base, Status: StatusActive, Healthy: true})
			r, err := store.AddProviderResource(ProviderResource{ID: "r", ProviderID: provider.ID, Name: "Resource", Group: "pool", BaseURL: tc.override, ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", Status: StatusActive, Healthy: true})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.healthy {
				if err := store.db.Model(&ProviderResource{}).Where("id = ?", r.ID).Update("healthy", false).Error; err != nil {
					t.Fatal(err)
				}
			}
			route := ModelRoute{ModelName: "alias", ProviderID: provider.ID, ProviderModel: "deepseek-chat", ResourceGroup: tc.group, Status: StatusActive}
			store.AddModel(Model{Name: route.ModelName, Modality: "chat", Status: StatusActive})
			row := ProviderCatalogModel{ID: route.ProviderModel, Type: "chat", InputPriceUSDPer1M: 1, OutputPriceUSDPer1M: 2}
			store.AddProviderModel(providerModelFromCatalog(provider.ID, row))
			if tc.healthy && tc.group != "other" {
				inventory := doJSON(t, s.Handler(), http.MethodGet, "/api/admin/provider-models?provider_id="+provider.ID, nil, "")
				var list struct {
					Data []ProviderModel `json:"data"`
				}
				// The inventory can still be pinned directly even when a pool
				// would allow fallback to a retired provider offer.
				retiredInventory := firstNonEmpty(tc.override, tc.base) == official
				if inventory.Code != 200 || json.Unmarshal([]byte(inventory.Body), &list) != nil || len(list.Data) != 1 ||
					list.Data[0].CallSupported == nil || *list.Data[0].CallSupported == retiredInventory ||
					(list.Data[0].Metadata["lifecycle_status"] == "retired") != retiredInventory {
					t.Errorf("inventory disagrees with effective host for %s", tc.name)
				}
			}
			res := doJSON(t, s.Handler(), http.MethodPost, "/api/admin/routing-rules", route, "")
			if tc.retired && (res.Code != 400 || !strings.Contains(res.Body, "provider_model_retired")) || !tc.retired && res.Code != http.StatusCreated {
				t.Fatalf("publication status=%d %.180s", res.Code, res.Body)
			}
			if tc.base == official && tc.override == independent && tc.healthy {
				// A resource-only pool has no provider-level fallback.
				required := provider
				required.Options = map[string]string{providerRouteRequiresResourceOption: "true"}
				if err := s.validateCatalogModelPublication(required, route); err != nil {
					t.Fatalf("resource-only route rejected: %v", err)
				}
				route.ProviderResourceID, route.ResourceGroup = r.ID, ""
				created := doJSON(t, s.Handler(), http.MethodPost, "/api/admin/routing-rules", route, "")
				if created.Code != http.StatusCreated {
					t.Fatalf("independent pin: %d %.150s", created.Code, created.Body)
				}
				routes, err := store.SelectRouteCandidates(route.ModelName)
				if err != nil || len(routes) != 1 || routes[0].Provider.BaseURL != independent {
					t.Fatalf("expected active independent pin: %v", err)
				}
				if err := store.db.Model(&ProviderResource{}).Where("id = ?", r.ID).Updates(map[string]any{"healthy": false, "cooldown_until": time.Now().Add(time.Hour)}).Error; err != nil {
					t.Fatal(err)
				}
				if routes, err = store.SelectRouteCandidates(route.ModelName); len(routes) != 0 || err == nil {
					t.Fatalf("pinned route fell back during cooldown: candidates=%d err=%v", len(routes), err)
				}
			}
			if !tc.retired {
				routes, err := store.SelectRouteCandidates(route.ModelName)
				if err != nil || len(routes) != 1 || routes[0].Provider.BaseURL != independent {
					t.Fatalf("expected one independent host: candidates=%d err=%v", len(routes), err)
				}
			}
		})
	}
}

func TestDeepSeekExplicitResourceCatalogMatchesRouting(t *testing.T) {
	for _, tc := range []struct{ base, catalog string }{
		{"https://example.org/v1", "deepseek"},
		{"https://api.deepseek.com", "independent"},
	} {
		t.Run(tc.catalog, func(t *testing.T) {
			store := NewMemoryStore()
			s := New(store)
			t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
			p := store.AddProvider(Provider{ID: "manual", Name: "Manual", Type: "deepseek", BaseURL: tc.base, Status: StatusActive, Healthy: true})
			r, err := store.AddProviderResource(ProviderResource{
				ID: "r", ProviderID: p.ID, Name: "Selected catalog", Group: "pool", ResourceType: ProviderResourceAPIKey,
				Options: map[string]string{"catalog_id": tc.catalog}, Status: StatusActive, Healthy: true, APIKey: "synthetic",
			})
			if err != nil {
				t.Fatal(err)
			}
			model := ProviderModel{UpstreamModel: "deepseek-chat", Modality: "chat"}
			index, err := s.catalogAdvisories()
			if err != nil {
				t.Fatal(err)
			}
			_, allowed := s.inventoryOffer(index, p, model, store.ListProviderResources(), time.Now())
			if allowed == (tc.catalog == "deepseek") {
				t.Fatalf("wrong inventory support for %s", tc.catalog)
			}
			for _, route := range []ModelRoute{{ProviderResourceID: r.ID}, {ResourceGroup: "pool"}, {}} {
				route.ProviderID, route.ProviderModel = p.ID, "deepseek-chat"
				if got := s.routePublicationCatalogIDs(p, route); !slices.Contains(got, tc.catalog) {
					t.Errorf("publication catalog %q", got)
				}
				err := s.validateCatalogModelPublication(p, route)
				if (err != nil) != (tc.catalog == "deepseek" || route.ProviderResourceID == "") {
					t.Errorf("publication error: %v", err)
				}
			}
		})
	}
}

func TestExplicitDeepSeekPublicationProtectsProviderFallback(t *testing.T) {
	for _, kind := range []string{"deepseek", ProviderOpenAICompatible} {
		t.Run(kind, func(t *testing.T) {
			store := NewMemoryStore()
			s := New(store)
			t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
			p := store.AddProvider(Provider{ID: "manual", Name: "Manual", Type: kind, Options: map[string]string{"catalog_id": "deepseek"}, BaseURL: "https://api.deepseek.com", Status: StatusActive, Healthy: true})
			r, err := store.AddProviderResource(ProviderResource{
				ID: "independent", ProviderID: p.ID, Name: "Independent", Group: "pool", BaseURL: "https://example.org/v1",
				Options: map[string]string{"catalog_id": "independent"}, ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", Status: StatusActive, Healthy: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			route := ModelRoute{ProviderID: p.ID, ProviderModel: "deepseek-chat", ResourceGroup: "pool"}
			if err := s.validateCatalogModelPublication(p, route); err == nil || AsHTTPError(err).Code != "provider_model_retired" {
				t.Fatalf("official provider fallback not protected: %v", err)
			}
			route.ProviderResourceID = r.ID
			if err := s.validateCatalogModelPublication(p, route); err != nil {
				t.Fatalf("independent pin: %v", err)
			}
			p.Options["catalog_id"] = "independent"
			_, err = store.AddProviderResource(ProviderResource{
				ID: "official", ProviderID: p.ID, Name: "Direct", Group: "direct", BaseURL: "https://api.deepseek.com",
				Options: map[string]string{"catalog_id": "deepseek"}, ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", Status: StatusActive, Healthy: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			route.ResourceGroup, route.ProviderResourceID = "direct", ""
			if err := s.validateCatalogModelPublication(p, route); err == nil || AsHTTPError(err).Code != "provider_model_retired" {
				t.Fatalf("official resource override not protected: %v", err)
			}
		})
	}
}

func TestPublicationChecksEveryPossiblePoolCatalog(t *testing.T) {
	store := NewMemoryStore()
	s := New(store)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	raw, err := os.ReadFile("../../../data/builtin-plugins/providers/stepfun-plan/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var catalog map[string]any
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	entry := normalizeProviderCatalogEntry("stepfun-plan", catalog)
	if err := store.SaveProviderCatalogSnapshot([]ProviderCatalogEntry{entry}, "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	p := store.AddProvider(Provider{ID: "pool", Name: "Pool", Type: ProviderOpenAICompatible, BaseURL: entry.BaseURL,
		Options: map[string]string{"catalog_id": entry.ID}, Status: StatusActive, Healthy: true})
	route := ModelRoute{ProviderID: p.ID, ProviderModel: "step-router-v1", ResourceGroup: "pool"}
	for _, id := range []string{"independent", "deepseek", "stepfun-plan"} {
		_, err := store.AddProviderResource(ProviderResource{ID: id, Name: id, ProviderID: p.ID, Group: "pool", BaseURL: "https://example.org",
			Options: map[string]string{"catalog_id": id}, ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", Status: StatusActive, Healthy: true})
		if err != nil {
			t.Fatal(err)
		}
		if id == "stepfun-plan" {
			// The retired offer is now a pool member, not the provider default.
			p.Options["catalog_id"] = "independent"
		}
		if err := s.validateCatalogModelPublication(p, route); err == nil || AsHTTPError(err).Code != "provider_model_retired" {
			t.Fatalf("missed retired StepFun offer after adding %s: %v", id, err)
		}
	}
	route.ProviderResourceID = "independent"
	if err := s.validateCatalogModelPublication(p, route); err != nil {
		t.Fatalf("pinned independent offer: %v", err)
	}
}

func TestNativeProviderUsesExplicitResourceCatalogForRetirement(t *testing.T) {
	store := NewMemoryStore()
	s := New(store)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	raw, err := os.ReadFile("../../../data/builtin-plugins/providers/openai/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var catalog map[string]any
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	entry := normalizeProviderCatalogEntry("openai", catalog)
	if err := store.SaveProviderCatalogSnapshot([]ProviderCatalogEntry{entry}, "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	p := store.AddProvider(Provider{ID: "native", Name: "Native", Type: ProviderOpenAI, BaseURL: "https://example.org",
		Options: map[string]string{"catalog_id": "independent"}, Status: StatusActive, Healthy: true})
	add := func(id string) {
		t.Helper()
		_, err := store.AddProviderResource(ProviderResource{ID: id, Name: id, ProviderID: p.ID, Group: "pool",
			Options: map[string]string{"catalog_id": id}, ResourceType: ProviderResourceAPIKey, APIKey: "synthetic", Status: StatusActive, Healthy: true})
		if err != nil {
			t.Fatal(err)
		}
	}
	add("openai")
	const model = "gpt-5-chat-latest"
	store.AddProviderModel(providerModelFromCatalog(p.ID, ProviderCatalogModel{ID: model, Type: "chat", InputPriceUSDPer1M: 1, OutputPriceUSDPer1M: 2}))
	checkInventory := func(supported bool) {
		t.Helper()
		res := doJSON(t, s.Handler(), http.MethodGet, "/api/admin/provider-models?provider_id="+p.ID, nil, "")
		var list struct {
			Data []ProviderModel `json:"data"`
		}
		if res.Code != 200 || json.Unmarshal([]byte(res.Body), &list) != nil || len(list.Data) != 1 || list.Data[0].CallSupported == nil || *list.Data[0].CallSupported != supported {
			t.Fatalf("inventory support mismatch: want %v", supported)
		}
	}
	checkInventory(false)
	add("independent")
	checkInventory(true)
	for _, pin := range []string{"", "openai", "independent"} {
		route := ModelRoute{ProviderID: p.ID, ProviderModel: model, ResourceGroup: "pool", ProviderResourceID: pin}
		err := s.validateCatalogModelPublication(p, route)
		if (err != nil) != (pin != "independent") || err != nil && AsHTTPError(err).Code != "provider_model_retired" {
			t.Fatalf("pin=%s: %v", pin, err)
		}
	}
}
