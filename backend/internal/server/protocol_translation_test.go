package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestValidateProviderUpstreamProtocol(t *testing.T) {
	server := New(NewMemoryStore())
	cases := []struct {
		name         string
		providerType string
		value        string
		want         UpstreamProtocol
		wantCode     string
	}{
		{"openai chat", ProviderOpenAICompatible, "OpenAI-Chat", UpstreamProtocolOpenAIChat, ""},
		{"openai responses", ProviderOpenAICompatible, "openai_responses", UpstreamProtocolOpenAIResponses, ""},
		{"anthropic", ProviderAnthropic, "anthropic_messages", UpstreamProtocolAnthropicMessages, ""},
		{"gemini", ProviderGemini, "gemini", UpstreamProtocolGemini, ""},
		{"invalid value", ProviderOpenAICompatible, "grpc", "", "provider_upstream_protocol_invalid"},
		{"wrong provider chat", ProviderAnthropic, "openai_chat", "", "provider_upstream_protocol_unsupported"},
		{"wrong provider anthropic", ProviderOpenAICompatible, "anthropic_messages", "", "provider_upstream_protocol_unsupported"},
		{"wrong provider gemini", ProviderOpenAICompatible, "gemini", "", "provider_upstream_protocol_unsupported"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			descriptor, ok := server.adapterRegistry.Describe(test.providerType)
			if !ok {
				t.Fatalf("missing descriptor for %s", test.providerType)
			}
			provider := Provider{Type: test.providerType, Options: map[string]string{providerUpstreamProtocolOption: test.value}}
			err := validateProviderUpstreamProtocol(&provider, descriptor)
			if test.wantCode != "" {
				if err == nil || AsHTTPError(err).Code != test.wantCode {
					t.Fatalf("error = %v, want %s", err, test.wantCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("validate protocol: %v", err)
			}
			if got := provider.Options[providerUpstreamProtocolOption]; got != string(test.want) {
				t.Fatalf("stored protocol = %q, want %q", got, test.want)
			}
			if got := providerUpstreamProtocol(provider); got != test.want {
				t.Fatalf("effective protocol = %q, want %q", got, test.want)
			}
		})
	}
}

func TestProviderUpstreamProtocolDefaultsByType(t *testing.T) {
	cases := []struct {
		providerType string
		want         UpstreamProtocol
	}{
		{ProviderOpenAICompatible, ""},
		{ProviderAnthropic, UpstreamProtocolAnthropicMessages},
		{ProviderGemini, UpstreamProtocolGemini},
		{ProviderOpenAICodex, ""},
	}
	for _, test := range cases {
		if got := providerUpstreamProtocol(Provider{Type: test.providerType}); got != test.want {
			t.Fatalf("%s effective protocol = %q, want %q", test.providerType, got, test.want)
		}
	}
}

func TestRouteValidationAllowsTranslatedAnthropicModel(t *testing.T) {
	store := NewMemoryStore()
	server := New(store)
	provider := store.AddProvider(Provider{
		ID:      "prv_translated_anthropic",
		Name:    "Translated Anthropic",
		Type:    ProviderAnthropic,
		BaseURL: "https://example.com/anthropic",
		Status:  StatusActive,
		Healthy: true,
		Options: map[string]string{providerUpstreamProtocolOption: string(UpstreamProtocolAnthropicMessages)},
	})
	store.AddProviderModel(ProviderModel{ProviderID: provider.ID, UpstreamModel: "claude-opus-5.5", Status: StatusActive})
	model := store.AddModel(Model{
		Name:     "gemini-4-neon",
		Modality: "chat",
		Status:   StatusActive,
		Metadata: map[string]string{"endpoints": "gemini"},
	})
	route := ModelRoute{
		ID:            "route_translated_anthropic",
		ModelName:     model.Name,
		ProviderID:    provider.ID,
		ProviderModel: "claude-opus-5.5",
		Status:        StatusActive,
		Weight:        100,
	}
	if err := server.validateRouteAdapterForModel(route, &model); err != nil {
		t.Fatalf("protocol-translated route was rejected: %v", err)
	}
}
func TestAdminProviderUpstreamProtocolCreateAndPatchContract(t *testing.T) {
	app := newTestServer()

	created := doJSON(t, app, http.MethodPost, "/api/admin/providers", map[string]any{
		"id":       "prv_protocol_contract",
		"name":     "Protocol Contract",
		"type":     ProviderOpenAICompatible,
		"base_url": "https://example.invalid/v1",
		"status":   StatusActive,
		"healthy":  true,
		"priority": 5,
		"options":  map[string]string{"upstream_protocol": "OpenAI-Chat", "region": "keep"},
	}, "")
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d body = %s", created.Code, created.Body)
	}
	var createResult ProviderCreateResult
	if err := json.Unmarshal([]byte(created.Body), &createResult); err != nil {
		t.Fatal(err)
	}
	if createResult.Provider.Options[providerUpstreamProtocolOption] != string(UpstreamProtocolOpenAIChat) || createResult.Provider.Options["region"] != "keep" {
		t.Fatalf("created options = %#v", createResult.Provider.Options)
	}

	invalid := doJSON(t, app, http.MethodPost, "/api/admin/providers", map[string]any{
		"name":     "Invalid Protocol",
		"type":     ProviderOpenAICompatible,
		"base_url": "https://example.invalid/v1",
		"healthy":  true,
		"options":  map[string]string{"upstream_protocol": "grpc"},
	}, "")
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body, `"code":"provider_upstream_protocol_invalid"`) {
		t.Fatalf("invalid protocol status = %d body = %s", invalid.Code, invalid.Body)
	}

	patched := doJSON(t, app, http.MethodPatch, "/api/admin/providers/prv_protocol_contract", map[string]any{
		"options": map[string]string{"upstream_protocol": "", "region": "keep"},
	}, "")
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d body = %s", patched.Code, patched.Body)
	}
	var patchResult ProviderCreateResult
	if err := json.Unmarshal([]byte(patched.Body), &patchResult); err != nil {
		t.Fatal(err)
	}
	if _, exists := patchResult.Provider.Options[providerUpstreamProtocolOption]; exists || patchResult.Provider.Options["region"] != "keep" {
		t.Fatalf("patched options = %#v", patchResult.Provider.Options)
	}
}
