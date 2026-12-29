package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"unicode"

	"golang.org/x/text/width"
)

func (s *Server) rejectOversizedInput(w http.ResponseWriter, r *http.Request, request any) bool {
	limit := s.config.MaxRequestInputTokens
	if limit <= 0 {
		return false
	}
	estimate := estimateRequestInputTokens(request)
	if estimate <= int64(limit) {
		return false
	}
	writeError(w, r, NewHTTPError(http.StatusBadRequest, "input_tokens_exceeded",
		fmt.Sprintf("estimated input of %d tokens exceeds the configured limit of %d tokens", estimate, limit)))
	return true
}

// Keep this heuristic independent of quota and output token reservations.
func estimateRequestInputTokens(request any) int64 {
	var total int64
	add := func(tokens int64) { total = saturatingAddNonNegative(total, tokens) }
	var fields map[string]json.RawMessage
	switch req := request.(type) {
	case ChatCompletionRequest:
		for _, message := range req.Messages {
			add(estimateInputContent(message.Content))
			add(estimateInputText(message.ReasoningContent))
			add(estimateInputJSON(message.ToolCalls))
			add(estimateInputJSON(message.raw["function_call"]))
			// Assistant refusals have no typed field but are forwarded from raw.
			var refusal any
			if decodeResponsesJSON(message.raw["refusal"], &refusal) == nil {
				add(estimateInputContent(refusal))
			}
		}
		add(estimateInputJSON(req.Tools))
		add(estimateInputJSON(req.ToolChoice))
		// Legacy Chat function calling is forwarded from raw, so count it like tools.
		add(estimateInputJSON(req.raw["functions"]))
		add(estimateInputJSON(req.raw["function_call"]))
		add(estimateInputJSON(req.ResponseFormat))
		return total
	case ResponsesRequest:
		add(estimateInputText(req.Instructions))
		add(estimateInputContent(req.Input))
		fields = req.raw
	case map[string]json.RawMessage:
		for _, key := range []string{"instructions", "input"} {
			var value any
			if decodeResponsesJSON(req[key], &value) == nil {
				add(estimateInputContent(value))
			}
		}
		fields = req
	}
	for _, key := range []string{"tools", "text"} {
		add(estimateInputJSON(fields[key]))
	}
	return total
}

func estimateInputJSON(value any) int64 {
	if value == nil {
		return 0
	}
	encoded, err := json.Marshal(value)
	if err != nil || string(encoded) == "null" {
		return 0
	}
	// Raw request fields keep client escapes such as \u4e2d, so re-encode the
	// decoded value to count literal and escaped JSON the same way.
	var decoded any
	if decodeResponsesJSON(encoded, &decoded) == nil {
		var buf bytes.Buffer
		encoder := json.NewEncoder(&buf)
		encoder.SetEscapeHTML(false)
		if encoder.Encode(decoded) == nil {
			encoded = bytes.TrimSpace(buf.Bytes())
		}
	}
	return estimateInputText(string(encoded))
}

// Walk message parts and function calls without treating media URLs or data as text.
func estimateInputContent(value any) int64 {
	var total int64
	switch v := value.(type) {
	case nil:
		return 0
	case string:
		return estimateInputText(v)
	case []any:
		for _, item := range v {
			total = saturatingAddNonNegative(total, estimateInputContent(item))
		}
	case map[string]any:
		kind, _ := v["type"].(string)
		switch kind {
		// Chat sends files as {"type":"file","file":{...}}; skip their inline data like Responses input_file.
		case "image", "input_image", "image_url", "input_audio", "audio", "input_file", "file":
			return 0
		}
		found := false
		for _, key := range []string{"content", "text", "arguments", "output", "input", "refusal", "summary"} {
			if part, ok := v[key]; ok {
				found = true
				total = saturatingAddNonNegative(total, estimateInputContent(part))
			}
		}
		if !found && v["role"] == nil && v["image_url"] == nil && v["input_audio"] == nil {
			return estimateInputJSON(v)
		}
	default:
		return estimateInputJSON(v)
	}
	return total
}

func estimateInputText(text string) int64 {
	var wide, other, words int64
	inWord := false
	for _, r := range text {
		switch width.LookupRune(r).Kind() {
		case width.EastAsianWide, width.EastAsianFullwidth:
			wide++
		default:
			other++
		}
		space := unicode.IsSpace(r)
		if !space && !inWord {
			words++
		}
		inWord = !space
	}
	return max(words, wide+(other+3)/4)
}
