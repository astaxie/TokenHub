package server

import (
	"encoding/json"
	"strings"
)

// This profile applies only to catalog entries that opt in. Independent hosts
// serving the same model names have their own request contracts.
const jevDeepSeekProfile = "deepseek-v4-chat-responses-v1"

func jevDeepSeekConditions(modelID, endpoint string, raw map[string]json.RawMessage) jevCompatibility {
	if v := raw["top_logprobs"]; len(v) > 0 && string(v) != "null" {
		var count int
		if json.Unmarshal(v, &count) != nil || count < 0 || count > 20 {
			return jevReject("invalid_parameter_value", "top_logprobs")
		}
		if endpoint == "chat/completions" && string(raw["logprobs"]) != "true" {
			return jevReject("logprobs_required", "top_logprobs")
		}
	}
	// DeepSeek treats required as auto when its web tools are declared,
	// including in non-thinking mode and on the Responses endpoint.
	var choice string
	if json.Unmarshal(raw["tool_choice"], &choice) == nil && choice == "required" {
		var tools []struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw["tools"], &tools) == nil {
			for _, tool := range tools {
				if tool.Type == "deepseek_web_search" || tool.Type == "deepseek_read_url" {
					return jevReject("unsupported_tool_choice", "tool_choice")
				}
			}
		}
	}
	if endpoint == "responses" {
		// A Jev binding preserves route ownership, not upstream conversation state.
		if v := raw["previous_response_id"]; len(v) > 0 && string(v) != "null" {
			return jevReject("stateless_continuation_unsupported", "previous_response_id")
		}
		if result := jevDeepSeekResponseTools(modelID, raw["tools"]); result.Reason != "" {
			return result
		}
		return jevDeepSeekResponsesFormat(raw)
	}
	// Previously imported built-in entries advertised this unsupported wire name.
	if v := raw["max_completion_tokens"]; len(v) > 0 && string(v) != "null" {
		return jevReject("parameter_not_declared", "max_completion_tokens")
	}
	return jevDeepSeekChatControls(raw)
}

func jevDeepSeekResponsesFormat(raw map[string]json.RawMessage) jevCompatibility {
	if v := raw["thinking"]; len(v) > 0 && string(v) != "null" {
		return jevReject("parameter_endpoint_mismatch", "thinking")
	}
	if v := raw["text"]; len(v) > 0 && string(v) != "null" {
		var text struct {
			Format *struct {
				Type   string                     `json:"type"`
				Name   string                     `json:"name"`
				Schema map[string]json.RawMessage `json:"schema"`
			} `json:"format"`
		}
		if json.Unmarshal(v, &text) != nil {
			return jevReject("invalid_parameter_type", "text")
		}
		if f := text.Format; f != nil {
			switch f.Type {
			case "text", "json_object":
			case "json_schema":
				if strings.TrimSpace(f.Name) == "" || f.Schema == nil {
					return jevReject("invalid_parameter_value", "text")
				}
			default:
				return jevReject("invalid_parameter_value", "text")
			}
		}
	}
	return jevCompatibility{}
}

func jevDeepSeekChatControls(raw map[string]json.RawMessage) jevCompatibility {
	if v := raw["logprobs"]; len(v) > 0 && string(v) != "null" {
		var enabled bool
		if json.Unmarshal(v, &enabled) != nil {
			return jevReject("invalid_parameter_type", "logprobs")
		}
	}
	if v := raw["response_format"]; len(v) > 0 && string(v) != "null" {
		var format struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(v, &format) != nil || (format.Type != "text" && format.Type != "json_object") {
			return jevReject("invalid_parameter_value", "response_format")
		}
	}
	// An explicit thinking switch takes precedence over reasoning_effort.
	// Match the effort normalization used when forwarding Chat requests.
	var effort string
	thinking := json.Unmarshal(raw["reasoning_effort"], &effort) != nil || strings.TrimSpace(effort) != "none"
	if v := raw["thinking"]; len(v) > 0 && string(v) != "null" {
		var mode struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(v, &mode) != nil || (mode.Type != "enabled" && mode.Type != "disabled") {
			return jevReject("invalid_parameter_value", "thinking")
		}
		thinking = mode.Type == "enabled"
	}
	if choice := raw["tool_choice"]; thinking && len(choice) > 0 && string(choice) != "null" {
		switch string(choice) {
		case `"auto"`, `"none"`:
			return jevCompatibility{}
		}
		return jevReject("tools_reasoning_conflict", "tool_choice")
	}
	return jevCompatibility{}
}

// Responses silently ignores some unsupported tools. Exclude that candidate
// rather than executing the task without the requested capability.
func jevDeepSeekResponseTools(modelID string, raw json.RawMessage) jevCompatibility {
	if len(raw) == 0 || string(raw) == "null" {
		return jevCompatibility{}
	}
	var tools []struct {
		Type      string `json:"type"`
		Name      string `json:"name"`
		Execution string `json:"execution"`
	}
	if json.Unmarshal(raw, &tools) != nil {
		return jevReject("invalid_parameter_type", "tools")
	}
	var web, online bool
	unsupported := jevReject("tools_endpoint_unsupported", "tools")
	for _, tool := range tools {
		switch tool.Type {
		case "function":
		case "custom":
			if tool.Name != "apply_patch" {
				return unsupported
			}
		case "web_search":
			if modelID != "deepseek-v4-pro" {
				return unsupported
			}
			web = true
		case "tool_search":
			switch modelID {
			case "deepseek-flash", "deepseek-v4-flash", "deepseek-v4-flash-vision-exp":
				if tool.Execution != "client" {
					return unsupported
				}
			default:
				return unsupported
			}
		case "deepseek_web_search", "deepseek_read_url":
			online = true
		default:
			return unsupported
		}
	}
	if web && online {
		return unsupported
	}
	return jevCompatibility{}
}
