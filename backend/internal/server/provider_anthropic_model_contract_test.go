package server

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestCurrentAnthropicModelContractBoundaries(t *testing.T) {
	tests := []struct {
		model string
		want  string
	}{
		{model: "claude-fable-5-2", want: "claude-fable-5-2"},
		{model: "claude-fable-5-1", want: "claude-fable-5-1"},
		{model: "claude-opus-5-6", want: "claude-opus-5-6"},
		{model: "claude-opus-5-5", want: "claude-opus-5-5"},
		{model: "claude-sonnet-5-6", want: "claude-sonnet-5-6"},
		{model: "claude-sonnet-5-5", want: "claude-sonnet-5-5"},
		{model: "claude-haiku-5-5", want: "claude-haiku-5-5"},
		{model: "anthropic.claude-opus-5-6", want: "claude-opus-5-6"},
		{model: "us.anthropic.claude-sonnet-5-6-20261221-v1:0", want: "claude-sonnet-5-6"},
		{model: "anthropic/claude-fable-5-2", want: "claude-fable-5-2"},
		{model: "claude-fable-5-2@20261109", want: "claude-fable-5-2"},
		{model: "claude-opus-5-6.proxy/claude-haiku-5-5", want: "claude-haiku-5-5"},
		{model: "claude-opus-5-60", want: ""},
		{model: "claude-sonnet-5-60", want: ""},
		{model: "claude-fable-5-20", want: ""},
		{model: "myclaude-opus-5-6", want: ""},
		{model: "claude-sonnet-5-6beta", want: ""},
		{model: "claude-haiku-5-6", want: ""},
		{model: "claude-sonnet-4-6", want: ""},
	}
	for _, tc := range tests {
		if got := currentAnthropicModelContract(tc.model); got != tc.want {
			t.Fatalf("currentAnthropicModelContract(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
}

func TestCurrentAnthropicModelsPreserveEffort(t *testing.T) {
	models := []string{
		"claude-fable-5-2",
		"claude-fable-5-1",
		"claude-opus-5-6",
		"claude-opus-5-5",
		"claude-sonnet-5-6",
		"claude-sonnet-5-5",
		"claude-haiku-5-5",
		"anthropic.claude-opus-5-5",
		"anthropic.claude-opus-5-6",
		"us.anthropic.claude-sonnet-5-6-20261221-v1:0",
		"anthropic/claude-fable-5-2",
	}
	for _, model := range models {
		for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
			request := ChatCompletionRequest{Messages: []ChatMessage{{Role: "user", Content: "hello"}}, ReasoningEffort: &effort}
			payload, err := (AnthropicAdapter{}).buildRequest(model, request)
			if err != nil {
				t.Fatalf("%s/%s: %v", model, effort, err)
			}
			config, _ := payload["output_config"].(map[string]any)
			if config["effort"] != effort {
				t.Fatalf("%s dropped %s: %+v", model, effort, payload)
			}
		}
		if _, err := (AnthropicAdapter{}).buildRequest(model, ChatCompletionRequest{Messages: []ChatMessage{{Role: "user", Content: "hello"}}}); err != nil {
			t.Fatalf("%s omitted effort: %v", model, err)
		}
		for _, invalid := range []string{"none", "minimal"} {
			effort := invalid
			if _, err := (AnthropicAdapter{}).buildRequest(model, ChatCompletionRequest{Messages: []ChatMessage{{Role: "user", Content: "hello"}}, ReasoningEffort: &effort}); err == nil {
				t.Fatalf("%s silently enabled adaptive thinking for unsupported effort %q", model, invalid)
			}
		}
	}
}

func TestCurrentAnthropicForcedToolsRespectModelContract(t *testing.T) {
	namedTool := map[string]any{
		"type":     "function",
		"function": map[string]any{"name": "lookup"},
	}
	choices := []struct {
		name   string
		choice any
		forced bool
	}{
		{name: "required", choice: "required", forced: true},
		{name: "tool", choice: namedTool, forced: true},
		{name: "auto", choice: "auto", forced: false},
		{name: "none", choice: "none", forced: false},
	}
	models := []struct {
		model        string
		rejectForced bool
	}{
		{model: "claude-fable-5-2", rejectForced: true},
		{model: "claude-fable-5-1", rejectForced: true},
		{model: "claude-opus-5-6", rejectForced: true},
		{model: "claude-opus-5-5", rejectForced: true},
		{model: "claude-sonnet-5-6", rejectForced: true},
		{model: "claude-sonnet-5-5", rejectForced: true},
		{model: "anthropic.claude-opus-5-6", rejectForced: true},
		{model: "us.anthropic.claude-sonnet-5-6-20261221-v1:0", rejectForced: true},
		{model: "claude-fable-5-2@20261109", rejectForced: true},
		{model: "claude-haiku-5-5", rejectForced: false},
		{model: "claude-sonnet-4-6", rejectForced: false},
		{model: "claude-opus-5-60", rejectForced: false},
		{model: "claude-sonnet-5-6beta", rejectForced: false},
		{model: "myclaude-fable-5-2", rejectForced: false},
		{model: "claude-opus-5-6.proxy/claude-haiku-5-5", rejectForced: false},
	}
	for _, tc := range models {
		for _, choice := range choices {
			request := ChatCompletionRequest{
				Messages:   []ChatMessage{{Role: "user", Content: "hello"}},
				ToolChoice: choice.choice,
				Tools:      []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}},
			}
			_, err := (AnthropicAdapter{}).buildRequest(tc.model, request)
			wantError := tc.rejectForced && choice.forced
			if wantError {
				request.Tools = nil
				if _, emptyErr := (AnthropicAdapter{}).buildRequest(tc.model, request); emptyErr == nil || AsHTTPError(emptyErr).Code != "unsupported_tool_choice" {
					t.Fatalf("%s/%s omitted tools: %v", tc.model, choice.name, emptyErr)
				}
			}
			if (err != nil) != wantError {
				t.Fatalf("%s/%s: error=%v, want rejection=%v", tc.model, choice.name, err, wantError)
			}
		}
	}
}

func TestAnthropicSchemaEnforcementFailure(t *testing.T) {
	body := map[string]any{"stop_reason": "schema_enforcement_failed", "content": []any{map[string]any{"type": "text", "text": "partial"}}}
	if result, err := anthropicChatResponse(body, "claude-opus-5-6", Usage{}); err == nil || result != nil || !strings.Contains(err.Error(), "schema_enforcement_failed") {
		t.Fatalf("schema failure returned %v, %v", result, err)
	}
	for _, events := range [][]string{
		{`{"type":"message_start","message":{"stop_reason":"schema_enforcement_failed"}}`},
		{`{"type":"message_start","message":{"usage":{"input_tokens":10}}}`, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`, `{"type":"message_delta","delta":{"stop_reason":"schema_enforcement_failed"},"usage":{"output_tokens":5}}`},
	} {
		var buf bytes.Buffer
		sse := "data: " + strings.Join(events, "\n\ndata: ") + "\n\ndata: {\"type\":\"message_stop\"}\n\n"
		usage, err := streamAnthropicChat(strings.NewReader(sse), newOpenAIChatStreamEncoder(&buf, "model", false))
		if err == nil || !strings.Contains(err.Error(), "schema_enforcement_failed") || strings.Contains(buf.String(), "[DONE]") || strings.Contains(buf.String(), `"finish_reason":"stop"`) {
			t.Fatalf("unexpected output: %s err=%v", buf.String(), err)
		}
		if len(events) > 1 && (usage.PromptTokens != 10 || usage.CompletionTokens != 5) {
			t.Fatalf("lost streamed usage: %+v", usage)
		}
	}
}

func TestAnthropicDecemberCatalogAdmission(t *testing.T) {
	entries, err := loadLocalProviderCatalog("../../../data/provider-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"claude-opus-5-6": true, "claude-sonnet-5-6": true, "claude-fable-5-2": true}
	for _, entry := range entries {
		if entry.ID != "anthropic" {
			continue
		}
		for _, row := range entry.Models {
			if !want[row.ID] {
				continue
			}
			delete(want, row.ID)
			m := providerModelFromCatalog("direct", row)
			for _, tc := range []struct {
				extra  string
				reject bool
			}{
				{`"tool_choice":"auto","reasoning_effort":"medium","max_completion_tokens":128000`, false},
				{`"tool_choice":"none"`, false},
				{`"tool_choice":"required"`, true},
				{`"tool_choice":{"type":"function","function":{"name":"lookup"}}`, true},
				{`"max_tokens":128001`, true},
				{`"reasoning_effort":"none"`, true},
				{`"reasoning":{"effort":"low"}`, true},
				{`"thinking":{"type":"disabled"}`, true},
			} {
				var req ChatCompletionRequest
				if err := json.Unmarshal([]byte(`{"messages":[{"role":"user","content":"test"}],"tools":[{"type":"function","function":{"name":"lookup"}}],`+tc.extra+`}`), &req); err != nil {
					t.Fatal(err)
				}
				if admission := jevChatAdmission(m, req, false); admission.rejected() != tc.reject {
					t.Errorf("%s %s unexpected Jev admission: %+v", row.ID, tc.extra, admission)
				}
				if _, err := (AnthropicAdapter{}).buildRequest(row.ID, req); (err != nil) != tc.reject {
					t.Errorf("%s %s unexpected adapter error: %v", row.ID, tc.extra, err)
				}
			}
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing December contracts: %v", want)
	}
}
