package server

import (
	"encoding/base64"
	"encoding/json"
	"strings"
)

const geminiToolSignatureCarrierPrefix = "tokenhub-gemini-tool-signatures-v1:"

type geminiToolSignatureCarrier struct {
	Signatures map[string]string `json:"signatures"`
}

func encodeGeminiToolSignatureCarrier(signatures map[string]string) string {
	clean := make(map[string]string, len(signatures))
	for callID, signature := range signatures {
		callID = strings.TrimSpace(callID)
		signature = strings.TrimSpace(signature)
		if callID != "" && signature != "" {
			clean[callID] = signature
		}
	}
	if len(clean) == 0 {
		return ""
	}
	encoded, err := json.Marshal(geminiToolSignatureCarrier{Signatures: clean})
	if err != nil {
		return ""
	}
	return geminiToolSignatureCarrierPrefix + base64.RawURLEncoding.EncodeToString(encoded)
}

func decodeGeminiToolSignatureCarrierEither(value string) (map[string]string, bool) {
	value = strings.TrimSpace(value)
	if raw, ok := decodeProviderSignature(codexSignatureProvider, value); ok {
		value = raw
	}
	return decodeGeminiToolSignatureCarrier(value)
}

func decodeGeminiToolSignatureCarrier(value string) (map[string]string, bool) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, geminiToolSignatureCarrierPrefix) {
		return nil, false
	}
	encoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(value, geminiToolSignatureCarrierPrefix))
	if err != nil {
		return nil, false
	}
	var carrier geminiToolSignatureCarrier
	if err := json.Unmarshal(encoded, &carrier); err != nil || len(carrier.Signatures) == 0 {
		return nil, false
	}
	clean := make(map[string]string, len(carrier.Signatures))
	for callID, signature := range carrier.Signatures {
		callID = strings.TrimSpace(callID)
		signature = strings.TrimSpace(signature)
		if callID != "" && signature != "" {
			clean[callID] = signature
		}
	}
	if len(clean) == 0 {
		return nil, false
	}
	return clean, true
}

// geminiToolSignatureReasoningItem is an opaque carrier that survives a
// Responses round trip. Codex replays reasoning.encrypted_content verbatim, so
// the tool signature does not depend on a nonstandard function_call field.
func geminiToolSignatureReasoningItem(signatures map[string]string) map[string]any {
	encoded := encodeGeminiToolSignatureCarrier(signatures)
	if encoded == "" {
		return nil
	}
	return map[string]any{
		"id":                NewID("rs"),
		"type":              "reasoning",
		"status":            "completed",
		"summary":           []any{},
		"encrypted_content": encoded,
	}
}

func geminiToolSignaturesFromChatToolCalls(toolCalls []any) map[string]string {
	signatures := map[string]string{}
	for _, rawCall := range toolCalls {
		call, _ := rawCall.(map[string]any)
		if call == nil {
			continue
		}
		callID, _ := call["id"].(string)
		if strings.TrimSpace(callID) == "" {
			continue
		}
		signature, ok := geminiRawToolSignature(mapStringValue(call, "thought_signature"))
		if ok {
			signatures[callID] = signature
		}
	}
	return signatures
}

func geminiToolSignaturesFromResponsesItems(items []any) map[string]string {
	signatures := map[string]string{}
	for _, rawItem := range items {
		item, _ := rawItem.(map[string]any)
		if item == nil || item["type"] != "reasoning" {
			continue
		}
		encrypted, _ := item["encrypted_content"].(string)
		if encrypted == "" {
			continue
		}
		if decoded, ok := decodeGeminiToolSignatureCarrierEither(encrypted); ok {
			for callID, signature := range decoded {
				signatures[callID] = signature
			}
		}
	}
	return signatures
}

func geminiRawToolSignature(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	if raw, ok := decodeProviderSignature(geminiSignatureProvider, value); ok {
		return raw, true
	}
	for _, provider := range []string{
		anthropicSignatureProvider,
		geminiSignatureProvider,
		geminiTextSignatureProvider,
		codexSignatureProvider,
		reasoningSignatureProvider,
	} {
		if strings.HasPrefix(value, provider+":") {
			return "", false
		}
	}
	return value, true
}
