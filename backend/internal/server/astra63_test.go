package server

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func TestAstra63CatalogAndStandardTemplate(t *testing.T) {
	entries, err := loadLocalProviderCatalog("../../../data/provider-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	standard, err := defaultModelCatalog("../../../data/model-catalog.yaml")
	if err != nil {
		t.Fatal(err)
	}
	const id = "gpt-6.3-astra"
	i := slices.IndexFunc(entries, func(e ProviderCatalogEntry) bool { return e.ID == "openai" })
	j := slices.IndexFunc(standard, func(m Model) bool { return m.Name == id })
	if i < 0 || j < 0 {
		t.Fatal("OpenAI catalog or Astra 6.3 template missing")
	}
	k := slices.IndexFunc(entries[i].Models, func(m ProviderCatalogModel) bool { return m.ID == id })
	if k < 0 {
		t.Fatal("OpenAI offer missing")
	}
	offer, template := entries[i].Models[k], standard[j]
	if offer.ContextWindow != 1050000 || template.ContextWindow != offer.ContextWindow || offer.MaxOutputTokens != 128000 {
		t.Fatal("incorrect direct API limits")
	}
	for _, capability := range []string{"chat", "vision", "audio_input", "reasoning"} {
		if !slices.Contains(offer.Capabilities, capability) || !slices.Contains(template.Capabilities, capability) {
			t.Errorf("missing %s capability", capability)
		}
	}
	if !slices.Contains(offer.Capabilities, "tool_call") || !slices.Contains(template.Capabilities, "tools") {
		t.Error("missing tool capability")
	}
	for _, key := range []string{"max_input_tokens", "call_support", "context_price_threshold_tokens", "reference_token_prices", "pricing_tiers"} {
		if offer.Metadata[key] == "" || template.Metadata[key] != offer.Metadata[key] {
			t.Errorf("catalog and template disagree on %s", key)
		}
	}
	if offer.Metadata["call_support"] != "unsupported" || offer.Metadata["max_input_tokens"] != "922000" || !slices.Contains(offer.InputModalities, "audio") || slices.Contains(offer.InputModalities, "video") {
		t.Fatal("unexpected publication or native media contract")
	}
}

// Keep the forwarded Responses wire contract separate from live account entitlement.
func TestAstra63ResponsesNativePayloads(t *testing.T) {
	for name, fields := range map[string]string{
		"audio":      `"input":[{"role":"user","content":[{"type":"input_audio","file_id":"file-audio"}]}]`,
		"video":      `"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-video"}]}],"tools":[{"type":"video_read","execution":"server"}]`,
		"persistent": `"input":"Inspect the draft","tools":[{"type":"clock"}],"reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			var sent capturedRequest
			upstream := chatUpstream(t, &sent)
			defer upstream.Close()
			payload := []byte(`{"model":"client-alias",` + fields + `}`)
			var request ResponsesRequest
			if err := json.Unmarshal(payload, &request); err != nil {
				t.Fatal(err)
			}
			var want map[string]any
			if err := json.Unmarshal(payload, &want); err != nil {
				t.Fatal(err)
			}
			want["model"] = "gpt-6.3-astra"
			want["stream"] = false
			adapter := OpenAICompatibleAdapter{Client: upstream.Client()}
			if _, _, err := adapter.Responses(context.Background(), Provider{BaseURL: upstream.URL + "/v1"}, "gpt-6.3-astra", request); err != nil {
				t.Fatal(err)
			}
			if sent.escapedPath != "/v1/responses" || !reflect.DeepEqual(sent.body, want) {
				t.Fatalf("unexpected Responses request at %s: %#v", sent.escapedPath, sent.body)
			}
		})
	}
}
