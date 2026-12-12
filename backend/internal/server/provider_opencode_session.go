package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// openCodeSessionHeaderName is the session header OpenCode's inference gateway
// requires on every request: it pins one conversation to one upstream backend
// and lets prompt caching work. Go answers 400 MissingSessionID without it.
const openCodeSessionHeaderName = "x-opencode-session"

type openCodeSessionContextKey struct{}

type openCodeSessionInput struct {
	secret     string
	apiKeyID   string
	identifier string
}

// openCodeSessionInput returns the per-call session inputs recorded by the
// gateway handlers.
func openCodeSessionInputFor(ctx context.Context) (openCodeSessionInput, bool) {
	input, ok := ctx.Value(openCodeSessionContextKey{}).(openCodeSessionInput)
	return input, ok
}

// withOpenCodeSession records the tenant and the optional client session
// identifier for this call. An empty identifier lets a provider opt into the
// conversation-prefix fallback.
func withOpenCodeSession(ctx context.Context, secret string, apiKeyID string, identifier string) context.Context {
	input := openCodeSessionInput{secret: secret, apiKeyID: apiKeyID, identifier: strings.TrimSpace(identifier)}
	return context.WithValue(ctx, openCodeSessionContextKey{}, input)
}

// openCodeSessionRequest records this call's session identifier for the
// upstream request builders, ignoring user-scoped identifiers.
func (s *Server) openCodeSessionRequest(r *http.Request, apiKeyID string, identifier string, scope sessionIdentifierScope) *http.Request {
	if scope != sessionScopeSession {
		identifier = ""
	}
	return r.WithContext(withOpenCodeSession(r.Context(), s.config.SecretKey, apiKeyID, identifier))
}

// openCodeUpstream reports whether a provider base URL targets OpenCode's
// inference gateway. Pay-as-you-go and Go share the host; only Go requires the
// session header, and sending it to the other placement is harmless.
func openCodeUpstream(baseURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "opencode.ai" || strings.HasSuffix(host, ".opencode.ai")
}

// openCodeSessionValue resolves the value TokenHub sends upstream: the client
// identifier when present, otherwise a fingerprint of how the conversation
// starts. Both derive through the same tenant-scoped key so a raw client
// identifier never reaches a third-party upstream.
func openCodeSessionValue(input openCodeSessionInput, body []byte) string {
	canonical := input.identifier
	if canonical == "" {
		canonical = conversationFingerprint(body)
	}
	if canonical == "" {
		return ""
	}
	value, err := sessionAffinityKey(input.secret, input.apiKeyID, canonical)
	if err != nil {
		return ""
	}
	return value
}

// applyOpenCodeSessionHeader forwards this call's session value to OpenCode
// upstreams. It runs after the configured provider headers, so a per-call value
// wins over a static administrator-configured default and that default stays in
// effect for calls without any session value.
func applyOpenCodeSessionHeader(ctx context.Context, header http.Header, provider Provider, body []byte) {
	if !openCodeUpstream(provider.BaseURL) {
		return
	}
	input, ok := openCodeSessionInputFor(ctx)
	if !ok {
		return
	}
	if value := openCodeSessionValue(input, body); value != "" {
		header.Set(openCodeSessionHeaderName, value)
	}
}

// conversationFingerprint hashes the conversation prefix so the derived
// identifier always satisfies the identifier character rules.
func conversationFingerprint(body []byte) string {
	prefix := conversationPrefix(body)
	if prefix == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(prefix))
	return hex.EncodeToString(sum[:])
}

// conversationPrefix returns a stable fingerprint of how a conversation starts:
// the leading system prompt plus the first user message. Clients resend the full
// history every turn, so the prefix stays constant while the conversation grows.
//
// ponytail: opening-message heuristic. Clients that reuse one opening prompt for
// every conversation collapse into one bucket, which is no worse than a shared
// constant. Switch clients to a real session identifier when they support one.
func conversationPrefix(body []byte) string {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil {
		return ""
	}
	system, user := conversationPrefixParts(envelope)
	if user == "" {
		return ""
	}
	return system + "\x00" + user
}

// conversationPrefixParts reads both supported request shapes: Chat Completions
// "messages" and Responses "instructions" plus "input".
func conversationPrefixParts(envelope map[string]json.RawMessage) (string, string) {
	var system, user string
	if raw, ok := envelope["messages"]; ok {
		var messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw, &messages) == nil {
			for _, message := range messages {
				switch strings.ToLower(strings.TrimSpace(message.Role)) {
				case "system":
					if system == "" {
						system = textFromContent(message.Content)
					}
				case "user":
					if user == "" {
						user = textFromContent(message.Content)
					}
				}
				if system != "" && user != "" {
					break
				}
			}
		}
	}
	if raw, ok := envelope["instructions"]; ok && system == "" {
		var instructions string
		if json.Unmarshal(raw, &instructions) == nil {
			system = strings.TrimSpace(instructions)
		}
	}
	if user == "" {
		if raw, ok := envelope["input"]; ok {
			user = firstInputText(raw)
		}
	}
	return system, user
}

// firstInputText reads Responses input, which is either a string or a list of
// items whose content is a string or a list of typed text parts.
func firstInputText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var items []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
		Text    string          `json:"text"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return ""
	}
	for _, item := range items {
		if role := strings.ToLower(strings.TrimSpace(item.Role)); role != "" && role != "user" {
			continue
		}
		if value := textFromContent(item.Content); value != "" {
			return value
		}
		if value := strings.TrimSpace(item.Text); value != "" {
			return value
		}
	}
	return ""
}

// textFromContent reads message content, which is either a string or a list of
// parts that each carry a "text" field.
func textFromContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part.Text); value != "" {
			texts = append(texts, value)
		}
	}
	return strings.Join(texts, " ")
}
