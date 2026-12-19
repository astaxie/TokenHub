package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func allowedToolsTestRequest(t *testing.T, choice any) ResponsesRequest {
	t.Helper()
	request, err := responsesRequestFromMap(map[string]any{
		"model": "public-model",
		"input": "Use an allowed tool.",
		"tools": []any{
			map[string]any{"type": "function", "name": "lookup"},
			map[string]any{"type": "custom", "name": "apply_patch"},
			map[string]any{
				"type": "namespace",
				"name": "editor",
				"tools": []any{
					map[string]any{"type": "function", "name": "write_file"},
					map[string]any{"type": "custom", "name": "patch"},
				},
			},
		},
		"tool_choice": choice,
	})
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestResponsesRequestToChatTranslatesAllowedTools(t *testing.T) {
	cases := []struct {
		name        string
		choice      map[string]any
		wantTools   string
		wantChoice  any
		wantNoTools bool
	}{
		{
			name: "auto filters to subset",
			choice: map[string]any{
				"type": "allowed_tools",
				"mode": "auto",
				"tools": []any{
					map[string]any{"type": "function", "name": "lookup"},
					map[string]any{"type": "custom", "name": "apply_patch"},
				},
			},
			wantTools:  "lookup,apply_patch",
			wantChoice: "auto",
		},
		{
			name: "required single forces function",
			choice: map[string]any{
				"type": "allowed_tools",
				"mode": "required",
				"tools": []any{
					map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}},
				},
			},
			wantTools: "lookup",
			wantChoice: map[string]any{
				"type":     "function",
				"function": map[string]any{"name": "lookup"},
			},
		},
		{
			name: "required multiple keeps required",
			choice: map[string]any{
				"type": "allowed_tools",
				"mode": "required",
				"tools": []any{
					map[string]any{"type": "function", "name": "lookup"},
					map[string]any{"type": "custom", "name": "apply_patch"},
				},
			},
			wantTools:  "lookup,apply_patch",
			wantChoice: "required",
		},
		{
			name: "nested allowed_tools shape and namespaced custom",
			choice: map[string]any{
				"type": "allowed_tools",
				"allowed_tools": map[string]any{
					"mode": "auto",
					"tools": []any{
						map[string]any{"type": "custom", "custom": map[string]any{"name": "patch", "namespace": "editor"}},
					},
				},
			},
			wantTools:  "editor__patch",
			wantChoice: "auto",
		},
		{
			name: "namespace group selects every child tool",
			choice: map[string]any{
				"type":  "allowed_tools",
				"mode":  "auto",
				"tools": []any{map[string]any{"type": "namespace", "name": "editor"}},
			},
			wantTools:  "editor__write_file,editor__patch",
			wantChoice: "auto",
		},
		{
			name: "flattened chat name resolves",
			choice: map[string]any{
				"type":  "allowed_tools",
				"mode":  "auto",
				"tools": []any{map[string]any{"type": "function", "name": "editor__write_file"}},
			},
			wantTools:  "editor__write_file",
			wantChoice: "auto",
		},
		{
			name: "mode none keeps all declarations",
			choice: map[string]any{
				"type":  "allowed_tools",
				"mode":  "none",
				"tools": []any{map[string]any{"type": "function", "name": "lookup"}},
			},
			wantTools:  "lookup,apply_patch,editor__write_file,editor__patch",
			wantChoice: "none",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := allowedToolsTestRequest(t, testCase.choice)
			chatRequest, err := responsesRequestToChatCompletion(request)
			if err != nil {
				t.Fatalf("convert request: %v", err)
			}
			tools, _ := anySlice(chatRequest.Tools)
			names := make([]string, 0, len(tools))
			for _, rawTool := range tools {
				tool, _ := rawTool.(map[string]any)
				function, _ := tool["function"].(map[string]any)
				names = append(names, mapStringValue(function, "name"))
			}
			if got := strings.Join(names, ","); got != testCase.wantTools {
				t.Fatalf("Chat tools = %q, want %q", got, testCase.wantTools)
			}
			if !reflect.DeepEqual(chatRequest.ToolChoice, testCase.wantChoice) {
				t.Fatalf("tool_choice = %#v, want %#v", chatRequest.ToolChoice, testCase.wantChoice)
			}
		})
	}
}

func TestResponsesRequestToChatRejectsUnrepresentableToolChoice(t *testing.T) {
	cases := []struct {
		name   string
		choice map[string]any
	}{
		{
			name: "hosted only allowed set",
			choice: map[string]any{
				"type":  "allowed_tools",
				"mode":  "auto",
				"tools": []any{map[string]any{"type": "web_search"}},
			},
		},
		{
			name: "undeclared allowed tool",
			choice: map[string]any{
				"type":  "allowed_tools",
				"mode":  "auto",
				"tools": []any{map[string]any{"type": "function", "name": "missing"}},
			},
		},
		{
			name: "required empty allowed set",
			choice: map[string]any{
				"type":  "allowed_tools",
				"mode":  "required",
				"tools": []any{},
			},
		},
		{
			name:   "unsupported hosted forced choice",
			choice: map[string]any{"type": "web_search"},
		},
		{
			name:   "undeclared forced function",
			choice: map[string]any{"type": "function", "name": "missing"},
		},
		{
			name: "unsupported allowed mode",
			choice: map[string]any{
				"type":  "allowed_tools",
				"mode":  "always",
				"tools": []any{map[string]any{"type": "function", "name": "lookup"}},
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := allowedToolsTestRequest(t, testCase.choice)
			_, err := responsesRequestToChatCompletion(request)
			if err == nil {
				t.Fatal("expected an explicit client error")
			}
			httpErr := AsHTTPError(err)
			if httpErr == nil || httpErr.Code != "unsupported_tool_choice" || httpErr.Status != http.StatusBadRequest {
				t.Fatalf("error = %#v, want 400 unsupported_tool_choice", err)
			}
		})
	}
}

func TestAnthropicRequestPreservesMidConversationSystemOrder(t *testing.T) {
	payload := mustBuildAnthropic(t, ChatCompletionRequest{
		Messages: []ChatMessage{
			{Role: "system", Content: "base instructions"},
			{Role: "user", Content: "first question"},
			{Role: "assistant", Content: "first answer"},
			{Role: "developer", Content: "mid developer instruction"},
			{Role: "system", Content: "second mid instruction"},
			{Role: "user", Content: "second question"},
		},
	})
	system, _ := payload["system"].([]map[string]any)
	if len(system) != 1 {
		t.Fatalf("top-level system = %#v, want only leading instruction", payload["system"])
	}
	firstSystem := system[0]
	if firstSystem["text"] != "base instructions" {
		t.Fatalf("top-level system block = %#v", firstSystem)
	}
	messages, _ := payload["messages"].([]map[string]any)
	wantRoles := []string{"user", "assistant", "system", "system", "user"}
	if len(messages) != len(wantRoles) {
		t.Fatalf("messages = %#v", messages)
	}
	for index, wantRole := range wantRoles {
		if messages[index]["role"] != wantRole {
			t.Fatalf("message %d role = %v, want %s", index, messages[index]["role"], wantRole)
		}
	}
	for index, wantText := range map[int]string{2: "mid developer instruction", 3: "second mid instruction"} {
		blocks, _ := messages[index]["content"].([]map[string]any)
		if len(blocks) != 1 || blocks[0]["type"] != "text" || blocks[0]["text"] != wantText {
			t.Fatalf("message %d content = %#v", index, messages[index]["content"])
		}
	}
}

func TestResponsesToAnthropicPreservesMidConversationSystem(t *testing.T) {
	var (
		mu       sync.Mutex
		captured map[string]any
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode upstream body: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		captured = body
		mu.Unlock()
		writeUpstreamJSON(w, map[string]any{
			"id": "msg_mid_system", "type": "message", "role": "assistant", "model": "claude-opus-5.5",
			"content":     []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 5, "output_tokens": 1},
		})
	}))
	defer upstream.Close()

	server, _, secret := newProtocolTranslationGatewayServer(
		t,
		upstream.URL+"/anthropic",
		ProviderAnthropic,
		"claude-opus-5.5",
		"public-model",
		map[string]string{"upstream_protocol": string(UpstreamProtocolAnthropicMessages)},
		nil,
	)
	result := doJSON(t, server.Handler(), http.MethodPost, "/v1/responses", map[string]any{
		"model":             "public-model",
		"instructions":      "base instructions",
		"max_output_tokens": 32,
		"input": []any{
			map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": "leading developer"}}},
			map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "first"}}},
			map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "answer"}}},
			map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": "mid developer"}}},
			map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "second"}}},
		},
	}, secret)
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", result.Code, result.Body)
	}
	mu.Lock()
	upstreamBody := captured
	mu.Unlock()
	system, _ := anySlice(upstreamBody["system"])
	if len(system) != 2 {
		t.Fatalf("upstream system = %#v, want instructions plus leading developer", upstreamBody["system"])
	}
	if system[0].(map[string]any)["text"] != "base instructions" || system[1].(map[string]any)["text"] != "leading developer" {
		t.Fatalf("upstream system order = %#v", system)
	}
	messages, _ := anySlice(upstreamBody["messages"])
	roles := make([]string, 0, len(messages))
	for _, rawMessage := range messages {
		message, _ := rawMessage.(map[string]any)
		roles = append(roles, mapStringValue(message, "role"))
	}
	if strings.Join(roles, ",") != "user,assistant,system,user" {
		t.Fatalf("upstream message roles = %v", roles)
	}
	mid, _ := messages[2].(map[string]any)
	midBlocks, _ := anySlice(mid["content"])
	if len(midBlocks) != 1 || midBlocks[0].(map[string]any)["text"] != "mid developer" {
		t.Fatalf("upstream mid system message = %#v", mid)
	}
}
