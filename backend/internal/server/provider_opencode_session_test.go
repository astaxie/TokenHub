package server

import (
	"context"
	"net/http"
	"testing"
)

func TestOpenCodeUpstreamMatchesGatewayHosts(t *testing.T) {
	cases := map[string]bool{
		"https://opencode.ai/inference/go/openai/v1": true,
		"https://opencode.ai/inference/openai/v1":    true,
		"https://api.opencode.ai/v1":                 true,
		"https://opencode.ai.evil.example/v1":        false,
		"https://api.example.com/v1":                 false,
		"":                                           false,
		"://bad":                                     false,
	}
	for baseURL, want := range cases {
		if got := openCodeUpstream(baseURL); got != want {
			t.Fatalf("openCodeUpstream(%q) = %v, want %v", baseURL, got, want)
		}
	}
}

func openCodeTestProvider() Provider {
	return Provider{Type: ProviderOpenAICompatible, APIKey: "provider-key", BaseURL: "https://opencode.ai/inference/go/openai/v1"}
}

func TestOpenAICompatibleRequestForwardsClientSession(t *testing.T) {
	ctx := withOpenCodeSession(context.Background(), "secret", "key-1", "conversation-1")
	want, err := sessionAffinityKey("secret", "key-1", "conversation-1")
	if err != nil {
		t.Fatalf("sessionAffinityKey: %v", err)
	}

	request, err := openAICompatibleRequest(ctx, openCodeTestProvider(), http.MethodPost, "", "/chat/completions", nil)
	if err != nil {
		t.Fatalf("openAICompatibleRequest: %v", err)
	}
	if got := request.Header.Get(openCodeSessionHeaderName); got != want {
		t.Fatalf("session header = %q, want %q", got, want)
	}
	if got := request.Header.Get("authorization"); got != "Bearer provider-key" {
		t.Fatalf("authorization = %q", got)
	}
}

func TestOpenCodeSessionFallbackUsesConversationPrefix(t *testing.T) {
	provider := openCodeTestProvider()
	ctx := withOpenCodeSession(context.Background(), "secret", "key-1", "")

	first := `{"model":"m","messages":[{"role":"system","content":"be brief"},{"role":"user","content":"explain go maps"}]}`
	grown := `{"model":"m","messages":[{"role":"system","content":"be brief"},{"role":"user","content":"explain go maps"},{"role":"assistant","content":"ok"},{"role":"user","content":"now with generics"}]}`
	other := `{"model":"m","messages":[{"role":"system","content":"be brief"},{"role":"user","content":"write a haiku"}]}`

	valueOf := func(body string) string {
		request, err := openAICompatibleRequest(ctx, provider, http.MethodPost, "", "/chat/completions", []byte(body))
		if err != nil {
			t.Fatalf("openAICompatibleRequest: %v", err)
		}
		return request.Header.Get(openCodeSessionHeaderName)
	}

	firstValue := valueOf(first)
	if firstValue == "" {
		t.Fatal("fallback produced no session header")
	}
	if got := valueOf(grown); got != firstValue {
		t.Fatalf("same conversation produced %q and %q", firstValue, got)
	}
	if got := valueOf(other); got == firstValue {
		t.Fatalf("different conversations shared session value %q", got)
	}
}

func TestOpenCodeSessionFallbackReadsResponsesInput(t *testing.T) {
	provider := openCodeTestProvider()
	ctx := withOpenCodeSession(context.Background(), "secret", "key-1", "")
	body := []byte(`{"model":"m","instructions":"be brief","input":[{"role":"user","content":[{"type":"input_text","text":"explain go maps"}]}]}`)

	request, err := openAICompatibleRequest(ctx, provider, http.MethodPost, "", "/responses", body)
	if err != nil {
		t.Fatalf("openAICompatibleRequest: %v", err)
	}
	want, err := sessionAffinityKey("secret", "key-1", conversationFingerprint(body))
	if err != nil {
		t.Fatalf("sessionAffinityKey: %v", err)
	}
	if got := request.Header.Get(openCodeSessionHeaderName); got != want || got == "" {
		t.Fatalf("responses session header = %q, want %q", got, want)
	}
}

func TestOpenAICompatibleRequestOpenCodeSessionFallbacks(t *testing.T) {
	static := openCodeTestProvider()
	static.Headers = map[string]string{openCodeSessionHeaderName: "admin-default"}
	ctx := withOpenCodeSession(context.Background(), "secret", "key-1", "conversation-1")

	t.Run("static default survives without a session", func(t *testing.T) {
		request, err := openAICompatibleRequest(context.Background(), static, http.MethodPost, "", "/chat/completions", nil)
		if err != nil {
			t.Fatalf("openAICompatibleRequest: %v", err)
		}
		if got := request.Header.Get(openCodeSessionHeaderName); got != "admin-default" {
			t.Fatalf("session header = %q, want the configured default", got)
		}
	})

	t.Run("session value overrides the static default", func(t *testing.T) {
		request, err := openAICompatibleRequest(ctx, static, http.MethodPost, "", "/chat/completions", nil)
		if err != nil {
			t.Fatalf("openAICompatibleRequest: %v", err)
		}
		want, err := sessionAffinityKey("secret", "key-1", "conversation-1")
		if err != nil {
			t.Fatalf("sessionAffinityKey: %v", err)
		}
		if got := request.Header.Get(openCodeSessionHeaderName); got != want {
			t.Fatalf("session header = %q, want %q", got, want)
		}
	})

	t.Run("other upstreams never receive the header", func(t *testing.T) {
		other := Provider{Type: ProviderOpenAICompatible, APIKey: "provider-key", BaseURL: "https://api.example.com/v1"}
		request, err := openAICompatibleRequest(ctx, other, http.MethodPost, "", "/chat/completions", nil)
		if err != nil {
			t.Fatalf("openAICompatibleRequest: %v", err)
		}
		if got := request.Header.Get(openCodeSessionHeaderName); got != "" {
			t.Fatalf("session header = %q, want it absent", got)
		}
	})
}

func TestConversationPrefixNeedsAUserMessage(t *testing.T) {
	if got := conversationPrefix([]byte(`{"model":"m","messages":[{"role":"system","content":"be brief"}]}`)); got != "" {
		t.Fatalf("conversationPrefix without a user message = %q, want empty", got)
	}
	if got := conversationPrefix(nil); got != "" {
		t.Fatalf("conversationPrefix(nil) = %q, want empty", got)
	}
}
