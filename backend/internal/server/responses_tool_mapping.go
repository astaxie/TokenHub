package server

import (
	"fmt"
	"strings"
)

const responsesChatToolNameLimit = 64

// responsesToolIdentity keeps the Responses-facing tool identity separate from
// the flattened Chat Completions function name. Namespaces and freeform custom
// tools exist in Responses but not in Chat, Anthropic, or Gemini function calling.
type responsesToolIdentity struct {
	ChatName    string
	Name        string
	Namespace   string
	Description string
	Parameters  map[string]any
	Strict      *bool
	Custom      bool
}

type responsesToolRegistry struct {
	byChatName     map[string]responsesToolIdentity
	byKey          map[string]string
	chatTools      []any
	webSearchTools []map[string]any
}

func newResponsesToolRegistry() *responsesToolRegistry {
	return &responsesToolRegistry{
		byChatName: map[string]responsesToolIdentity{},
		byKey:      map[string]string{},
	}
}

// chatToolNameSet returns the flattened upstream names declared to the Chat
// upstream. Stream reassembly uses these names to distinguish a genuine name
// fragment from a provider repeating an already-complete name.
func (r *responsesToolRegistry) chatToolNameSet() map[string]struct{} {
	if r == nil || len(r.byChatName) == 0 {
		return nil
	}
	names := make(map[string]struct{}, len(r.byChatName))
	for name := range r.byChatName {
		names[name] = struct{}{}
	}
	return names
}

func responsesToolKey(namespace string, name string) string {
	return namespace + "\x00" + name
}

// responsesToolRegistryFromPayload collects Chat-compatible function and custom
// tools, flattening namespace tools into stable qualified function names.
// Hosted/server-side Responses tools require a provider-specific transport and
// are carried separately rather than being mistaken for client functions.
func responsesToolRegistryFromPayload(payload map[string]any) (*responsesToolRegistry, error) {
	registry := newResponsesToolRegistry()
	if err := registry.addTools(payload["tools"], ""); err != nil {
		return nil, err
	}
	if items, ok := anySlice(payload["input"]); ok {
		for _, rawItem := range items {
			item, _ := rawItem.(map[string]any)
			if item == nil || item["type"] != "additional_tools" {
				continue
			}
			if err := registry.addTools(item["tools"], ""); err != nil {
				return nil, err
			}
		}
	}
	return registry, nil
}

func responsesToolRegistryFor(req ResponsesRequest) (*responsesToolRegistry, error) {
	payload, err := responsesRequestPayloadMap(req)
	if err != nil {
		return nil, err
	}
	return responsesToolRegistryFromPayload(payload)
}

func (r *responsesToolRegistry) addTools(value any, namespace string) error {
	if value == nil {
		return nil
	}
	rawTools, ok := anySlice(value)
	if !ok {
		return unsupportedResponsesTranslationError("invalid_tools", "Responses tools must be an array")
	}
	for _, rawTool := range rawTools {
		tool, ok := rawTool.(map[string]any)
		if !ok {
			return unsupportedResponsesTranslationError("invalid_tool", "each Responses tool must be an object")
		}
		toolType := strings.ToLower(strings.TrimSpace(mapStringValue(tool, "type")))
		switch toolType {
		case "namespace":
			childNamespace := strings.TrimSpace(mapStringValue(tool, "name"))
			if childNamespace == "" {
				return unsupportedResponsesTranslationError("invalid_tool", "Responses namespace tool requires a name")
			}
			if namespace != "" {
				childNamespace = namespace + "__" + childNamespace
			}
			if err := r.addTools(tool["tools"], childNamespace); err != nil {
				return err
			}
		case "", "function", "custom":
			name := strings.TrimSpace(mapStringValue(tool, "name"))
			if name == "" {
				label := toolType
				if label == "" {
					label = "function"
				}
				return unsupportedResponsesTranslationError("invalid_tool", fmt.Sprintf("Responses %s tool requires a name", label))
			}
			r.addTool(tool, namespace, name, toolType == "custom")
		default:
			if isWebSearchResponsesToolType(toolType) {
				r.addWebSearchTool(tool)
			}
			continue
		}
	}
	return nil
}

func isWebSearchResponsesToolType(toolType string) bool {
	switch strings.ToLower(strings.TrimSpace(toolType)) {
	case "web_search", "web_search_2025_08_26", "web_search_preview", "web_search_preview_2025_03_11":
		return true
	default:
		return false
	}
}

func (r *responsesToolRegistry) addWebSearchTool(tool map[string]any) {
	cloned := cloneAnyMap(tool)
	cloned["type"] = strings.ToLower(strings.TrimSpace(mapStringValue(tool, "type")))
	if name := strings.TrimSpace(mapStringValue(tool, "name")); name != "" {
		cloned["name"] = name
	}
	key := mapStringValue(cloned, "type") + "\x00" + mapStringValue(cloned, "name")
	for _, existing := range r.webSearchTools {
		if mapStringValue(existing, "type")+"\x00"+mapStringValue(existing, "name") == key {
			return
		}
	}
	r.webSearchTools = append(r.webSearchTools, cloned)
}

func (r *responsesToolRegistry) hasWebSearch() bool {
	return r != nil && len(r.webSearchTools) > 0
}

func (r *responsesToolRegistry) webSearchToolsForSelection(selection responsesToolSelection) []map[string]any {
	if r == nil || len(r.webSearchTools) == 0 || !selection.allowWebSearch {
		return nil
	}
	return r.webSearchTools
}

func (r *responsesToolRegistry) addTool(tool map[string]any, namespace string, name string, custom bool) {
	key := responsesToolKey(namespace, name)
	if _, exists := r.byKey[key]; exists {
		return
	}
	parameters, _ := tool["parameters"].(map[string]any)
	if parameters == nil && !custom {
		parameters, _ = tool["input_schema"].(map[string]any)
	}
	if parameters == nil && !custom {
		parameters = map[string]any{"type": "object", "properties": map[string]any{}}
	} else if parameters != nil {
		parameters = cloneAnyMap(parameters)
		delete(parameters, "$schema")
	}
	if custom {
		parameters = map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"input": map[string]any{"type": "string"}},
			"required":             []any{"input"},
			"additionalProperties": false,
		}
	}
	var strict *bool
	if value, ok := tool["strict"].(bool); ok {
		strict = &value
	}
	identity := responsesToolIdentity{
		Name:        name,
		Namespace:   namespace,
		Description: mapStringValue(tool, "description"),
		Parameters:  parameters,
		Strict:      strict,
		Custom:      custom,
	}
	identity.ChatName = r.uniqueChatName(responsesToolChatName(namespace, name), identity)
	r.byKey[key] = identity.ChatName
	r.byChatName[identity.ChatName] = identity

	function := map[string]any{
		"name":       identity.ChatName,
		"parameters": parameters,
	}
	if identity.Description != "" {
		function["description"] = identity.Description
	}
	if !identity.Custom && identity.Strict != nil {
		function["strict"] = *identity.Strict
	}
	r.chatTools = append(r.chatTools, map[string]any{"type": "function", "function": function})
}

func (r *responsesToolRegistry) uniqueChatName(base string, identity responsesToolIdentity) string {
	if existing, exists := r.byChatName[base]; !exists || (existing.Namespace == identity.Namespace && existing.Name == identity.Name) {
		return base
	}
	for suffix := 2; ; suffix++ {
		suffixText := fmt.Sprintf("_%d", suffix)
		limit := responsesChatToolNameLimit - len(suffixText)
		prefix := base
		if len(prefix) > limit {
			prefix = prefix[:limit]
		}
		prefix = strings.TrimRight(prefix, "_-")
		if prefix == "" {
			prefix = "tool"
		}
		candidate := prefix + suffixText
		if _, exists := r.byChatName[candidate]; !exists {
			return candidate
		}
	}
}

func responsesToolChatName(namespace string, name string) string {
	qualified := strings.TrimSpace(name)
	if namespace = strings.TrimSpace(namespace); namespace != "" {
		switch {
		case qualified == namespace || strings.HasPrefix(qualified, namespace+"__"):
		case strings.HasSuffix(namespace, "__"):
			qualified = namespace + qualified
		default:
			qualified = namespace + "__" + qualified
		}
	}
	var sanitized strings.Builder
	sanitized.Grow(len(qualified))
	for _, r := range qualified {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			sanitized.WriteRune(r)
		default:
			sanitized.WriteByte('_')
		}
	}
	result := sanitized.String()
	if result == "" {
		result = "tool"
	}
	if len(result) > responsesChatToolNameLimit {
		result = result[len(result)-responsesChatToolNameLimit:]
		result = strings.TrimLeft(result, "_-")
		if result == "" {
			result = "tool"
		}
	}
	return result
}

func (r *responsesToolRegistry) chatName(namespace string, name string) string {
	if r != nil {
		if chatName, ok := r.byKey[responsesToolKey(strings.TrimSpace(namespace), strings.TrimSpace(name))]; ok {
			return chatName
		}
	}
	return responsesToolChatName(namespace, name)
}

func (r *responsesToolRegistry) identityForChatName(chatName string) (responsesToolIdentity, bool) {
	if r == nil {
		return responsesToolIdentity{}, false
	}
	identity, ok := r.byChatName[chatName]
	return identity, ok
}

func (r *responsesToolRegistry) identityFor(namespace string, name string) (responsesToolIdentity, bool) {
	if r == nil {
		return responsesToolIdentity{}, false
	}
	chatName, ok := r.byKey[responsesToolKey(strings.TrimSpace(namespace), strings.TrimSpace(name))]
	if !ok {
		return responsesToolIdentity{}, false
	}
	identity, ok := r.byChatName[chatName]
	return identity, ok
}

// matchingIdentity resolves a Responses tool reference against declared tools.
// It accepts the exact namespace-qualified identity, a flattened Chat name, or
// a namespace__child spelling, while rejecting a function/custom type mismatch.
func (r *responsesToolRegistry) matchingIdentity(namespace string, name string, toolType string) (responsesToolIdentity, bool) {
	if r == nil {
		return responsesToolIdentity{}, false
	}
	namespace = strings.TrimSpace(namespace)
	name = strings.TrimSpace(name)
	if name == "" {
		return responsesToolIdentity{}, false
	}
	identity, ok := r.identityFor(namespace, name)
	if !ok {
		if mapped, exists := r.identityForChatName(name); exists && (namespace == "" || mapped.Namespace == namespace) {
			identity, ok = mapped, true
		}
	}
	if !ok && namespace == "" {
		if separator := strings.Index(name, "__"); separator > 0 {
			identity, ok = r.identityFor(name[:separator], name[separator+2:])
		}
	}
	if !ok {
		return responsesToolIdentity{}, false
	}
	switch strings.ToLower(strings.TrimSpace(toolType)) {
	case "function":
		if identity.Custom {
			return responsesToolIdentity{}, false
		}
	case "custom":
		if !identity.Custom {
			return responsesToolIdentity{}, false
		}
	}
	return identity, true
}

func (r *responsesToolRegistry) identitiesInNamespace(namespace string) []responsesToolIdentity {
	if r == nil {
		return nil
	}
	namespace = strings.TrimSpace(namespace)
	result := make([]responsesToolIdentity, 0)
	for _, rawTool := range r.chatTools {
		tool, _ := rawTool.(map[string]any)
		function, _ := tool["function"].(map[string]any)
		chatName, _ := function["name"].(string)
		identity, ok := r.byChatName[chatName]
		if ok && identity.Namespace == namespace {
			result = append(result, identity)
		}
	}
	return result
}

func isHostedResponsesToolType(toolType string) bool {
	toolType = strings.ToLower(strings.TrimSpace(toolType))
	if strings.HasPrefix(toolType, "web_search") {
		return true
	}
	switch toolType {
	case "file_search", "computer", "computer_use", "computer_use_preview",
		"code_interpreter", "image_generation", "mcp", "tool_search",
		"local_shell", "file_search_preview", "computer_use_preview_2025_03_11":
		return true
	default:
		return false
	}
}

func (r *responsesToolRegistry) chatToolDefinitions() []any {
	if r == nil {
		return nil
	}
	return r.chatTools
}

// filteredChatToolDefinitions preserves declaration order while restricting
// the upstream tool list to an allowed_tools subset. A nil slice means no
// restriction; an empty non-nil slice would mean no client tools are allowed.
func (r *responsesToolRegistry) filteredChatToolDefinitions(allowedChatNames []string) []any {
	if r == nil {
		return nil
	}
	if allowedChatNames == nil {
		return r.chatToolDefinitions()
	}
	allowed := make(map[string]struct{}, len(allowedChatNames))
	for _, name := range allowedChatNames {
		if name = strings.TrimSpace(name); name != "" {
			allowed[name] = struct{}{}
		}
	}
	filtered := make([]any, 0, len(allowed))
	for _, rawTool := range r.chatTools {
		tool, _ := rawTool.(map[string]any)
		function, _ := tool["function"].(map[string]any)
		chatName, _ := function["name"].(string)
		if _, ok := allowed[chatName]; ok {
			filtered = append(filtered, rawTool)
		}
	}
	return filtered
}
