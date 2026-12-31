package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// chatSSEStreamBridge converts an OpenAI Chat Completions SSE stream into a
// protocol-agnostic stream sink. It is used both to rebuild /v1/responses
// streams and to feed the existing Gemini compatibility sink when a Gemini
// client is backed by a Chat, Anthropic, or Gemini transport.
type chatSSEStreamBridge struct {
	decoder *chatSSEStreamDecoder
	sse     *sseStreamWriter
}

func newChatSSEStreamBridge(sink codexResponsesStreamSink, model string) *chatSSEStreamBridge {
	return newChatSSEStreamBridgeWithTools(sink, model, nil)
}

func newChatSSEStreamBridgeWithTools(sink codexResponsesStreamSink, model string, tools *responsesToolRegistry) *chatSSEStreamBridge {
	decoder := &chatSSEStreamDecoder{
		sink:              sink,
		model:             model,
		tools:             map[int]*chatSSEToolState{},
		declaredToolNames: tools.chatToolNameSet(),
	}
	return &chatSSEStreamBridge{
		decoder: decoder,
		sse:     newSSEStreamWriter(decoder.consume),
	}
}

func (b *chatSSEStreamBridge) Write(data []byte) (int, error) {
	return b.sse.Write(data)
}

func (b *chatSSEStreamBridge) Finish(usage Usage) (Usage, error) {
	if err := b.sse.Close(); err != nil {
		b.decoder.Abort()
		return b.decoder.usage, err
	}
	return b.decoder.Finalize(usage)
}

type chatSSEToolState struct {
	index         int
	key           string
	id            string
	name          string
	nameFragments []string
	signature     string
	signatureSent string
	started       bool
	done          bool
	arguments     strings.Builder
	emittedLen    int
}

type chatSSEStreamDecoder struct {
	sink       codexResponsesStreamSink
	model      string
	responseID string
	createdAt  int64
	started    bool
	aborted    bool
	sawChunk   bool

	finishReason      string
	sawFinish         bool
	sawDone           bool
	closedContent     bool
	usage             Usage
	textSeen          bool
	refusalSeen       bool
	hasContent        bool
	reasoningSeen     bool
	reasoningDone     bool
	signature         string
	hasTools          bool
	tools             map[int]*chatSSEToolState
	toolSequence      int
	declaredToolNames map[string]struct{}
}

func (d *chatSSEStreamDecoder) consume(event serverSentEvent) error {
	if strings.TrimSpace(event.Data) == "[DONE]" {
		d.sawDone = true
		return nil
	}
	payload, err := decodeSSEData(event)
	if err != nil {
		return err
	}
	if payload == nil {
		return nil
	}
	if errPayload, exists := payload["error"]; exists && errPayload != nil {
		detail := "upstream Chat stream returned an error"
		if object, ok := errPayload.(map[string]any); ok {
			if message, _ := object["message"].(string); message != "" {
				detail = message
			}
		}
		return NewHTTPError(http.StatusBadGateway, "provider_stream_error", detail)
	}
	d.sawChunk = true
	if usage, ok := payload["usage"].(map[string]any); ok && len(usage) > 0 {
		d.usage = usageFromMap(payload)
	}
	choices, _ := anySlice(payload["choices"])
	if len(choices) == 0 {
		return nil
	}
	choice, _ := choices[0].(map[string]any)
	if choice == nil {
		return nil
	}
	if err := d.ensureStarted(payload); err != nil {
		return err
	}
	delta, _ := choice["delta"].(map[string]any)
	if delta != nil {
		if err := d.consumeDelta(delta); err != nil {
			return err
		}
	}
	if finish, _ := choice["finish_reason"].(string); finish != "" {
		d.finishReason = finish
		d.sawFinish = true
		return d.closeContent()
	}
	return nil
}

func (d *chatSSEStreamDecoder) ensureStarted(payload map[string]any) error {
	if d.started {
		return nil
	}
	d.started = true
	d.createdAt = time.Now().Unix()
	if created := int64FromAny(payload["created"]); created > 0 {
		d.createdAt = created
	}
	id, _ := payload["id"].(string)
	if strings.HasPrefix(id, "resp_") {
		d.responseID = id
	} else {
		d.responseID = NewID("resp")
	}
	return d.sink.Start(map[string]any{
		"id":         d.responseID,
		"object":     "response",
		"created_at": d.createdAt,
		"model":      d.model,
		"status":     "in_progress",
		"output":     []any{},
	})
}

func (d *chatSSEStreamDecoder) consumeDelta(delta map[string]any) error {
	if d.closedContent {
		// Once finish_reason has closed the current content, a new content
		// fragment starts a new logical item in the sink.
		d.closedContent = false
		d.textSeen = false
		d.refusalSeen = false
		d.reasoningSeen = false
		d.reasoningDone = false
	}
	if reasoning, _ := delta["reasoning_content"].(string); reasoning != "" {
		d.reasoningSeen = true
		d.hasContent = true
		d.reasoningDone = false
		if err := d.sink.ReasoningDelta(reasoning); err != nil {
			return err
		}
	}
	if reasoning, _ := delta["reasoning"].(string); reasoning != "" {
		d.reasoningSeen = true
		d.hasContent = true
		d.reasoningDone = false
		if err := d.sink.ReasoningDelta(reasoning); err != nil {
			return err
		}
	}
	if signature, _ := delta["reasoning_signature"].(string); signature != "" {
		d.signature += signature
		d.reasoningSeen = true
		d.reasoningDone = false
		d.hasContent = true
	}
	if details, ok := anySlice(delta["reasoning_details"]); ok {
		for _, rawDetail := range details {
			detail, _ := rawDetail.(map[string]any)
			if detail == nil || detail["type"] != "reasoning.encrypted" {
				continue
			}
			if data, _ := detail["data"].(string); data != "" {
				d.signature += data
				d.reasoningSeen = true
				d.reasoningDone = false
				d.hasContent = true
			}
		}
	}
	if hostedCalls, ok := anySlice(delta["hosted_tool_calls"]); ok {
		for _, rawCall := range hostedCalls {
			call, ok := rawCall.(map[string]any)
			if !ok {
				return invalidProviderResponseError("upstream Chat stream returned an invalid hosted tool call")
			}
			normalized := normalizeResponsesWebSearchCall(call)
			if normalized == nil || mapStringValue(normalized, "type") != "web_search_call" {
				continue
			}
			if sink, ok := d.sink.(codexHostedToolStreamSink); ok {
				if err := sink.HostedToolCall(normalized); err != nil {
					return err
				}
			}
			d.hasContent = true
		}
	}
	if text := chatDeltaText(delta["content"]); text != "" {
		if err := d.flushReasoningDone(); err != nil {
			return err
		}
		d.textSeen = true
		d.hasContent = true
		if err := d.sink.TextDelta(text); err != nil {
			return err
		}
	}
	if refusal := mapStringValue(delta, "refusal"); refusal != "" {
		if err := d.flushReasoningDone(); err != nil {
			return err
		}
		d.hasContent = true
		if sink, ok := d.sink.(codexRefusalStreamSink); ok {
			d.refusalSeen = true
			if err := sink.RefusalDelta(refusal); err != nil {
				return err
			}
		} else {
			d.textSeen = true
			if err := d.sink.TextDelta(refusal); err != nil {
				return err
			}
		}
	}
	rawToolCalls, _ := anySlice(delta["tool_calls"])
	for _, rawCall := range rawToolCalls {
		call, ok := rawCall.(map[string]any)
		if !ok {
			return invalidProviderResponseError("upstream Chat stream returned an invalid tool call")
		}
		if err := d.consumeToolCall(call); err != nil {
			return err
		}
	}
	return nil
}

func chatDeltaText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	parts, _ := anySlice(value)
	var result strings.Builder
	for _, rawPart := range parts {
		part, _ := rawPart.(map[string]any)
		if part == nil {
			continue
		}
		if text, _ := part["text"].(string); text != "" {
			result.WriteString(text)
		}
	}
	return result.String()
}

func (d *chatSSEStreamDecoder) consumeToolCall(call map[string]any) error {
	index := int(int64FromAny(call["index"]))
	id, _ := call["id"].(string)
	name := ""
	arguments := ""
	if function, ok := call["function"].(map[string]any); ok {
		name, _ = function["name"].(string)
		arguments, _ = function["arguments"].(string)
	}
	var signature string
	if rawSignature, ok := call["thought_signature"].(string); ok {
		if parsed, valid := geminiRawToolSignature(rawSignature); valid {
			signature = parsed
		}
	}
	state := d.tools[index]
	if state != nil && state.done {
		if id == "" && name == "" && arguments == "" && signature == "" {
			return nil
		}
		if (id == "" || id == state.id) && (name == "" || name == state.name) {
			return nil
		}
	}
	if state == nil || state.done {
		state = &chatSSEToolState{index: index, key: fmt.Sprintf("tool:%d", d.toolSequence)}
		d.toolSequence++
		d.tools[index] = state
	}
	if id != "" {
		state.id = appendStreamIdentity(state.id, id)
	}
	if name != "" && !state.started {
		state.nameFragments = append(state.nameFragments, name)
	}
	if signature != "" {
		state.signature = appendStreamIdentity(state.signature, signature)
	}
	if arguments != "" {
		state.arguments.WriteString(arguments)
	}
	if arguments != "" || state.arguments.Len() > 0 {
		if err := d.maybeStartTool(state, false); err != nil {
			return err
		}
	}
	if err := d.emitToolSignature(state); err != nil {
		return err
	}
	if state.started && state.arguments.Len() > state.emittedLen {
		delta := state.arguments.String()[state.emittedLen:]
		if err := d.sink.ToolArguments(state.key, delta); err != nil {
			return err
		}
		state.emittedLen = state.arguments.Len()
	}
	d.hasTools = true
	d.hasContent = true
	return nil
}

func (d *chatSSEStreamDecoder) emitToolSignature(state *chatSSEToolState) error {
	if state == nil || !state.started || state.signature == "" || state.signatureSent == state.signature {
		return nil
	}
	if sink, ok := d.sink.(codexToolSignatureStreamSink); ok {
		if err := sink.ToolSignature(state.key, state.signature); err != nil {
			return err
		}
	}
	state.signatureSent = state.signature
	return nil
}

// appendStreamIdentity accepts fragmented deltas and providers that repeat the
// complete identity on later chunks. A suffix match is not evidence of a
// duplicate: a genuine fragment can repeat the character the current value ends
// with (for example "get_al" followed by "l").
func appendStreamIdentity(current string, incoming string) string {
	if incoming == "" {
		return current
	}
	if current == "" {
		return incoming
	}
	if incoming == current || strings.HasPrefix(incoming, current) {
		return incoming
	}
	return current + incoming
}

// resolveToolName turns the name fragments received for one tool call into the
// name sent to the Responses client. Providers stream either deltas
// ("get_" + "weather"), cumulative snapshots ("get_" + "get_weather"), or the
// complete name on every chunk. Declared tool names disambiguate those forms;
// the fragments are buffered until they identify a declared name (or until the
// tool call terminates) so a partial fragment never starts the wrong function.
func (d *chatSSEStreamDecoder) resolveToolName(state *chatSSEToolState) (string, bool) {
	if state == nil {
		return "", false
	}
	fragments := make([]string, 0, len(state.nameFragments))
	for _, fragment := range state.nameFragments {
		if fragment != "" {
			fragments = append(fragments, fragment)
		}
	}
	if len(fragments) == 0 {
		return "", false
	}
	if len(d.declaredToolNames) > 0 {
		if name, ok := d.declaredToolNameFromFragments(fragments); ok {
			return name, true
		}
	}
	return foldToolNameFragments(fragments), false
}

func (d *chatSSEStreamDecoder) declaredToolNameFromFragments(fragments []string) (string, bool) {
	// A provider that repeats one complete declared name on every chunk is
	// repeating the identity, even when concatenating the repetition would also
	// spell another declared tool ("ha" + "ha" while both "ha" and "haha" exist).
	allSame := true
	for _, fragment := range fragments[1:] {
		if fragment != fragments[0] {
			allSame = false
			break
		}
	}
	if allSame && d.isDeclaredToolName(fragments[0]) {
		return fragments[0], true
	}
	// Concatenating every delta is the strongest signal for genuinely fragmented
	// names. It deliberately comes before a single fragment matching another
	// declared tool: "get_" + "weather" is get_weather even when weather exists.
	if joined := strings.Join(fragments, ""); d.isDeclaredToolName(joined) {
		return joined, true
	}
	if folded := foldToolNameFragments(fragments); d.isDeclaredToolName(folded) {
		return folded, true
	}
	if compacted := compactToolNameFragments(fragments); len(compacted) < len(fragments) {
		if joined := strings.Join(compacted, ""); d.isDeclaredToolName(joined) {
			return joined, true
		}
	}
	best := ""
	for _, fragment := range fragments {
		if d.isDeclaredToolName(fragment) && len(fragment) > len(best) {
			best = fragment
		}
	}
	if best != "" {
		return best, true
	}
	return "", false
}

// foldToolNameFragments joins delta fragments while treating an incoming value
// that repeats or extends the accumulated value as a cumulative snapshot.
func foldToolNameFragments(fragments []string) string {
	folded := ""
	for _, fragment := range fragments {
		if fragment == "" {
			continue
		}
		if folded == "" {
			folded = fragment
			continue
		}
		if fragment == folded || strings.HasPrefix(fragment, folded) {
			folded = fragment
			continue
		}
		folded += fragment
	}
	return folded
}

func compactToolNameFragments(fragments []string) []string {
	compacted := make([]string, 0, len(fragments))
	for _, fragment := range fragments {
		if fragment == "" {
			continue
		}
		if len(compacted) > 0 && compacted[len(compacted)-1] == fragment {
			continue
		}
		compacted = append(compacted, fragment)
	}
	return compacted
}

func (d *chatSSEStreamDecoder) isDeclaredToolName(name string) bool {
	if d == nil || name == "" || len(d.declaredToolNames) == 0 {
		return false
	}
	_, ok := d.declaredToolNames[name]
	return ok
}

func (d *chatSSEStreamDecoder) hasDeclaredToolPrefix(value string) bool {
	if d == nil || value == "" || len(d.declaredToolNames) == 0 {
		return false
	}
	for name := range d.declaredToolNames {
		if strings.HasPrefix(name, value) {
			return true
		}
	}
	return false
}

func (d *chatSSEStreamDecoder) maybeStartTool(state *chatSSEToolState, force bool) error {
	if state.started || state.done || state.id == "" {
		return nil
	}
	name, declared := d.resolveToolName(state)
	if name == "" {
		return nil
	}
	// If the buffered name is still only a prefix of a declared tool, arguments
	// may have arrived alongside the name deltas. Keep buffering them until the
	// complete declared name arrives or the stream forces resolution on close.
	if !force && !declared && d.hasDeclaredToolPrefix(name) {
		return nil
	}
	if err := d.flushReasoningDone(); err != nil {
		return err
	}
	if err := d.sink.ToolStart(state.key, state.id, name); err != nil {
		return err
	}
	state.name = name
	state.started = true
	return nil
}

func (d *chatSSEStreamDecoder) closeContent() error {
	if d.closedContent {
		return nil
	}
	d.closedContent = true
	if err := d.flushReasoningDone(); err != nil {
		return err
	}
	if d.textSeen {
		if err := d.sink.TextDone(); err != nil {
			return err
		}
		d.textSeen = false
	}
	if d.refusalSeen {
		if sink, ok := d.sink.(codexRefusalStreamSink); ok {
			if err := sink.RefusalDone(); err != nil {
				return err
			}
		} else if err := d.sink.TextDone(); err != nil {
			return err
		}
		d.refusalSeen = false
	}
	indexes := make([]int, 0, len(d.tools))
	for index := range d.tools {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	for _, index := range indexes {
		state := d.tools[index]
		if state.done {
			continue
		}
		if err := d.maybeStartTool(state, true); err != nil {
			return err
		}
		if !state.started {
			return invalidProviderResponseError("upstream Chat stream returned a tool call without id or function name")
		}
		if err := d.emitToolSignature(state); err != nil {
			return err
		}
		if state.arguments.Len() > state.emittedLen {
			delta := state.arguments.String()[state.emittedLen:]
			if err := d.sink.ToolArguments(state.key, delta); err != nil {
				return err
			}
			state.emittedLen = state.arguments.Len()
		}
		arguments := strings.TrimSpace(state.arguments.String())
		if arguments != "" {
			if err := validateCodexStreamArguments(arguments); err != nil {
				return err
			}
		}
		if err := d.sink.ToolDone(state.key); err != nil {
			return err
		}
		state.done = true
	}
	return nil
}

func (d *chatSSEStreamDecoder) flushReasoningDone() error {
	if d.reasoningDone {
		return nil
	}
	if !d.reasoningSeen && d.signature == "" {
		return nil
	}
	d.reasoningDone = true
	signature := d.signature
	d.signature = ""
	return d.sink.ReasoningDone(signature)
}

func (d *chatSSEStreamDecoder) Finalize(adapterUsage Usage) (Usage, error) {
	if d.aborted {
		return d.usage, NewHTTPError(http.StatusBadGateway, "provider_stream_error", "upstream Chat stream was aborted")
	}
	if !d.sawChunk {
		d.sink.Abort()
		return d.usage, invalidProviderResponseError("upstream Chat stream closed before sending any content")
	}
	if !d.sawFinish && !d.sawDone {
		d.sink.Abort()
		return d.usage, NewHTTPError(http.StatusBadGateway, "provider_stream_error", "upstream Chat stream ended before a finish reason or [DONE]")
	}
	if !d.sawFinish {
		if !d.hasContent {
			d.sink.Abort()
			return d.usage, invalidProviderResponseError("upstream Chat stream closed before sending a finish reason or content")
		}
		d.finishReason = "stop"
	}
	if err := d.closeContent(); err != nil {
		d.sink.Abort()
		return d.usage, err
	}
	usage := mergeStreamUsage(adapterUsage, d.usage)
	response := map[string]any{
		"id":            d.responseID,
		"model":         d.model,
		"created_at":    d.createdAt,
		"finish_reason": d.finishReason,
	}
	if err := d.sink.Finalize(response, usage, d.hasTools); err != nil {
		return usage, err
	}
	return usage, nil
}

func mergeStreamUsage(preferred Usage, observed Usage) Usage {
	if preferred.TotalTokens == 0 && preferred.PromptTokens == 0 && preferred.CompletionTokens == 0 {
		preferred = observed
	} else {
		if preferred.PromptTokens == 0 {
			preferred.PromptTokens = observed.PromptTokens
		}
		if preferred.CompletionTokens == 0 {
			preferred.CompletionTokens = observed.CompletionTokens
		}
		if preferred.TotalTokens == 0 {
			preferred.TotalTokens = preferred.PromptTokens + preferred.CompletionTokens
		}
	}
	return preferred
}

func (d *chatSSEStreamDecoder) Abort() {
	d.aborted = true
	if d.sink != nil {
		d.sink.Abort()
	}
}

type responsesStreamState struct {
	index int
	id    string
	open  bool
	done  bool
	text  strings.Builder
	sig   string
}

type responsesToolStreamState struct {
	key       string
	item      responsesStreamState
	name      string
	namespace string
	callID    string
	signature string
	custom    bool
	arguments strings.Builder
}

type responsesSSEStreamSink struct {
	writer       io.Writer
	model        string
	toolRegistry *responsesToolRegistry
	responseID   string
	createdAt    int64
	sequence     int
	started      bool
	finalized    bool
	aborted      bool

	nextIndex int
	order     []int
	items     map[int]map[string]any

	reasoning         *responsesStreamState
	text              *responsesStreamState
	refusal           *responsesStreamState
	tools             map[string]*responsesToolStreamState
	toolOrder         []string
	pendingSignatures map[string]string

	finalResponse map[string]any
}

func newResponsesSSEStreamSink(writer io.Writer, model string, tools *responsesToolRegistry) *responsesSSEStreamSink {
	return &responsesSSEStreamSink{
		writer:            writer,
		model:             model,
		toolRegistry:      tools,
		items:             map[int]map[string]any{},
		tools:             map[string]*responsesToolStreamState{},
		pendingSignatures: map[string]string{},
	}
}

func (s *responsesSSEStreamSink) Start(response map[string]any) error {
	if s.started {
		return nil
	}
	s.started = true
	if id, _ := response["id"].(string); strings.HasPrefix(id, "resp_") {
		s.responseID = id
	} else {
		s.responseID = NewID("resp")
	}
	s.createdAt = int64FromAny(response["created_at"])
	if s.createdAt == 0 {
		s.createdAt = time.Now().Unix()
	}
	if s.model == "" {
		s.model, _ = response["model"].(string)
	}
	return s.emit("response.created", map[string]any{
		"response": map[string]any{
			"id":         s.responseID,
			"object":     "response",
			"created_at": s.createdAt,
			"status":     "in_progress",
			"model":      s.model,
			"output":     []any{},
		},
	})
}

func (s *responsesSSEStreamSink) TextDelta(delta string) error {
	if delta == "" {
		return nil
	}
	if err := s.Start(nil); err != nil {
		return err
	}
	if err := s.closeReasoning(); err != nil {
		return err
	}
	if err := s.closeRefusal(); err != nil {
		return err
	}
	if s.text == nil || s.text.done || !s.text.open {
		state := &responsesStreamState{
			index: s.allocateIndex(),
			id:    NewID("msg"),
			open:  true,
		}
		s.text = state
		s.order = append(s.order, state.index)
		if err := s.emit("response.output_item.added", map[string]any{
			"output_index": state.index,
			"item": map[string]any{
				"id":      state.id,
				"type":    "message",
				"status":  "in_progress",
				"role":    "assistant",
				"content": []any{},
			},
		}); err != nil {
			return err
		}
		if err := s.emit("response.content_part.added", map[string]any{
			"item_id":       state.id,
			"output_index":  state.index,
			"content_index": 0,
			"part": map[string]any{
				"type":        "output_text",
				"text":        "",
				"annotations": []any{},
				"logprobs":    []any{},
			},
		}); err != nil {
			return err
		}
	}
	s.text.text.WriteString(delta)
	return s.emit("response.output_text.delta", map[string]any{
		"item_id":       s.text.id,
		"output_index":  s.text.index,
		"content_index": 0,
		"delta":         delta,
		"logprobs":      []any{},
	})
}

func (s *responsesSSEStreamSink) TextDone() error {
	if s.text == nil || s.text.done {
		return nil
	}
	state := s.text
	state.done = true
	state.open = false
	text := state.text.String()
	if err := s.emit("response.output_text.done", map[string]any{
		"item_id":       state.id,
		"output_index":  state.index,
		"content_index": 0,
		"text":          text,
		"logprobs":      []any{},
	}); err != nil {
		return err
	}
	part := map[string]any{
		"type":        "output_text",
		"text":        text,
		"annotations": []any{},
		"logprobs":    []any{},
	}
	if err := s.emit("response.content_part.done", map[string]any{
		"item_id":       state.id,
		"output_index":  state.index,
		"content_index": 0,
		"part":          part,
	}); err != nil {
		return err
	}
	item := map[string]any{
		"id":      state.id,
		"type":    "message",
		"status":  "completed",
		"role":    "assistant",
		"content": []any{part},
	}
	s.items[state.index] = item
	return s.emit("response.output_item.done", map[string]any{
		"output_index": state.index,
		"item":         item,
	})
}

func (s *responsesSSEStreamSink) RefusalDelta(delta string) error {
	if delta == "" {
		return nil
	}
	if err := s.Start(nil); err != nil {
		return err
	}
	if err := s.closeReasoning(); err != nil {
		return err
	}
	if err := s.closeText(); err != nil {
		return err
	}
	if s.refusal == nil || s.refusal.done || !s.refusal.open {
		state := &responsesStreamState{
			index: s.allocateIndex(),
			id:    NewID("msg"),
			open:  true,
		}
		s.refusal = state
		s.order = append(s.order, state.index)
		if err := s.emit("response.output_item.added", map[string]any{
			"output_index": state.index,
			"item": map[string]any{
				"id":      state.id,
				"type":    "message",
				"status":  "in_progress",
				"role":    "assistant",
				"content": []any{},
			},
		}); err != nil {
			return err
		}
		if err := s.emit("response.content_part.added", map[string]any{
			"item_id":       state.id,
			"output_index":  state.index,
			"content_index": 0,
			"part": map[string]any{
				"type":    "refusal",
				"refusal": "",
			},
		}); err != nil {
			return err
		}
	}
	s.refusal.text.WriteString(delta)
	return s.emit("response.refusal.delta", map[string]any{
		"item_id":       s.refusal.id,
		"output_index":  s.refusal.index,
		"content_index": 0,
		"delta":         delta,
	})
}

func (s *responsesSSEStreamSink) RefusalDone() error {
	if s.refusal == nil || s.refusal.done {
		return nil
	}
	state := s.refusal
	state.done = true
	state.open = false
	refusal := state.text.String()
	if err := s.emit("response.refusal.done", map[string]any{
		"item_id":       state.id,
		"output_index":  state.index,
		"content_index": 0,
		"refusal":       refusal,
	}); err != nil {
		return err
	}
	part := map[string]any{
		"type":    "refusal",
		"refusal": refusal,
	}
	if err := s.emit("response.content_part.done", map[string]any{
		"item_id":       state.id,
		"output_index":  state.index,
		"content_index": 0,
		"part":          part,
	}); err != nil {
		return err
	}
	item := map[string]any{
		"id":      state.id,
		"type":    "message",
		"status":  "completed",
		"role":    "assistant",
		"content": []any{part},
	}
	s.items[state.index] = item
	return s.emit("response.output_item.done", map[string]any{
		"output_index": state.index,
		"item":         item,
	})
}

func (s *responsesSSEStreamSink) ReasoningDelta(delta string) error {
	if delta == "" {
		return nil
	}
	if err := s.Start(nil); err != nil {
		return err
	}
	if err := s.closeText(); err != nil {
		return err
	}
	if err := s.closeRefusal(); err != nil {
		return err
	}
	if s.reasoning == nil || s.reasoning.done || !s.reasoning.open {
		state := &responsesStreamState{
			index: s.allocateIndex(),
			id:    NewID("rs"),
			open:  true,
		}
		s.reasoning = state
		s.order = append(s.order, state.index)
		if err := s.emit("response.output_item.added", map[string]any{
			"output_index": state.index,
			"item": map[string]any{
				"id":      state.id,
				"type":    "reasoning",
				"status":  "in_progress",
				"summary": []any{},
			},
		}); err != nil {
			return err
		}
		if err := s.emit("response.reasoning_summary_part.added", map[string]any{
			"item_id":       state.id,
			"output_index":  state.index,
			"summary_index": 0,
			"part":          map[string]any{"type": "summary_text", "text": ""},
		}); err != nil {
			return err
		}
	}
	s.reasoning.text.WriteString(delta)
	return s.emit("response.reasoning_summary_text.delta", map[string]any{
		"item_id":       s.reasoning.id,
		"output_index":  s.reasoning.index,
		"summary_index": 0,
		"delta":         delta,
	})
}

func (s *responsesSSEStreamSink) ReasoningDone(signature string) error {
	if s.reasoning == nil && signature == "" {
		return nil
	}
	if err := s.Start(nil); err != nil {
		return err
	}
	if err := s.closeText(); err != nil {
		return err
	}
	if err := s.closeRefusal(); err != nil {
		return err
	}
	if s.reasoning == nil {
		s.reasoning = &responsesStreamState{
			index: s.allocateIndex(),
			id:    NewID("rs"),
			open:  true,
		}
		s.order = append(s.order, s.reasoning.index)
		if err := s.emit("response.output_item.added", map[string]any{
			"output_index": s.reasoning.index,
			"item": map[string]any{
				"id":      s.reasoning.id,
				"type":    "reasoning",
				"status":  "in_progress",
				"summary": []any{},
			},
		}); err != nil {
			return err
		}
		if err := s.emit("response.reasoning_summary_part.added", map[string]any{
			"item_id":       s.reasoning.id,
			"output_index":  s.reasoning.index,
			"summary_index": 0,
			"part":          map[string]any{"type": "summary_text", "text": ""},
		}); err != nil {
			return err
		}
	}
	if s.reasoning.done {
		if signature != "" {
			s.reasoning.sig = signature
		}
		return nil
	}
	if signature != "" {
		s.reasoning.sig = signature
	}
	state := s.reasoning
	state.done = true
	state.open = false
	text := state.text.String()
	if text != "" {
		if err := s.emit("response.reasoning_summary_text.done", map[string]any{
			"item_id":       state.id,
			"output_index":  state.index,
			"summary_index": 0,
			"text":          text,
		}); err != nil {
			return err
		}
	}
	summary := []any{}
	if text != "" {
		summary = []any{map[string]any{"type": "summary_text", "text": text}}
	}
	if err := s.emit("response.reasoning_summary_part.done", map[string]any{
		"item_id":       state.id,
		"output_index":  state.index,
		"summary_index": 0,
		"part":          map[string]any{"type": "summary_text", "text": text},
	}); err != nil {
		return err
	}
	item := map[string]any{
		"id":      state.id,
		"type":    "reasoning",
		"status":  "completed",
		"summary": summary,
	}
	if state.sig != "" {
		item["encrypted_content"] = state.sig
	}
	s.items[state.index] = item
	return s.emit("response.output_item.done", map[string]any{
		"output_index": state.index,
		"item":         item,
	})
}

func (s *responsesSSEStreamSink) ToolStart(key string, id string, name string) error {
	if err := s.Start(nil); err != nil {
		return err
	}
	if err := s.closeText(); err != nil {
		return err
	}
	if err := s.closeReasoning(); err != nil {
		return err
	}
	if err := s.closeRefusal(); err != nil {
		return err
	}
	if _, exists := s.tools[key]; exists {
		return invalidProviderResponseError("upstream reopened a tool call")
	}
	identity := responsesToolIdentity{Name: name}
	if mapped, ok := s.toolRegistry.identityForChatName(name); ok {
		identity = mapped
	}
	custom := identity.Custom
	state := &responsesStreamState{
		index: s.allocateIndex(),
		id:    NewID("fc"),
		open:  true,
	}
	if custom {
		state.id = NewID("ctc")
	}
	tool := &responsesToolStreamState{
		key:       key,
		item:      *state,
		name:      identity.Name,
		namespace: identity.Namespace,
		callID:    id,
		custom:    custom,
	}
	if signature := s.pendingSignatures[key]; signature != "" {
		tool.signature = signature
		delete(s.pendingSignatures, key)
	}
	s.tools[key] = tool
	s.toolOrder = append(s.toolOrder, key)
	s.order = append(s.order, state.index)
	item := map[string]any{
		"id":      state.id,
		"status":  "in_progress",
		"call_id": id,
		"name":    identity.Name,
	}
	if identity.Namespace != "" {
		item["namespace"] = identity.Namespace
	}
	if custom {
		item["type"] = "custom_tool_call"
		item["input"] = ""
	} else {
		item["type"] = "function_call"
		item["arguments"] = ""
	}
	return s.emit("response.output_item.added", map[string]any{
		"output_index": state.index,
		"item":         item,
	})
}

func (s *responsesSSEStreamSink) HostedToolCall(item map[string]any) error {
	normalized := normalizeResponsesWebSearchCall(item)
	if normalized == nil || mapStringValue(normalized, "type") != "web_search_call" {
		return nil
	}
	if err := s.Start(nil); err != nil {
		return err
	}
	if err := s.closeReasoning(); err != nil {
		return err
	}
	if err := s.closeText(); err != nil {
		return err
	}
	if err := s.closeRefusal(); err != nil {
		return err
	}
	index := s.allocateIndex()
	s.order = append(s.order, index)
	s.items[index] = normalized
	added := map[string]any{
		"id":     normalized["id"],
		"type":   "web_search_call",
		"status": "in_progress",
	}
	if action, ok := normalized["action"]; ok {
		added["action"] = action
	}
	if err := s.emit("response.output_item.added", map[string]any{
		"output_index": index,
		"item":         added,
	}); err != nil {
		return err
	}
	return s.emit("response.output_item.done", map[string]any{
		"output_index": index,
		"item":         normalized,
	})
}

func (s *responsesSSEStreamSink) ToolSignature(key string, signature string) error {
	if raw, ok := geminiRawToolSignature(signature); ok {
		signature = raw
	} else {
		return nil
	}
	signature = strings.TrimSpace(signature)
	if signature == "" {
		return nil
	}
	if tool := s.tools[key]; tool != nil {
		tool.signature = signature
		return nil
	}
	s.pendingSignatures[key] = signature
	return nil
}

func (s *responsesSSEStreamSink) ToolArguments(key string, delta string) error {
	if delta == "" {
		return nil
	}
	tool := s.tools[key]
	if tool == nil {
		return invalidProviderResponseError("upstream sent arguments for an unknown tool call")
	}
	tool.arguments.WriteString(delta)
	if tool.custom {
		return nil
	}
	return s.emit("response.function_call_arguments.delta", map[string]any{
		"item_id":      tool.item.id,
		"output_index": tool.item.index,
		"delta":        delta,
	})
}

func (s *responsesSSEStreamSink) ToolDone(key string) error {
	tool := s.tools[key]
	if tool == nil {
		return invalidProviderResponseError("upstream completed an unknown tool call")
	}
	if tool.item.done {
		return nil
	}
	tool.item.done = true
	tool.item.open = false
	arguments := tool.arguments.String()
	var item map[string]any
	if tool.custom {
		input := unwrapResponsesCustomToolInput(arguments)
		if input != "" {
			if err := s.emit("response.custom_tool_call_input.delta", map[string]any{
				"item_id":      tool.item.id,
				"output_index": tool.item.index,
				"call_id":      tool.callID,
				"delta":        input,
			}); err != nil {
				return err
			}
		}
		if err := s.emit("response.custom_tool_call_input.done", map[string]any{
			"item_id":      tool.item.id,
			"output_index": tool.item.index,
			"call_id":      tool.callID,
			"input":        input,
		}); err != nil {
			return err
		}
		item = map[string]any{
			"id":      tool.item.id,
			"type":    "custom_tool_call",
			"status":  "completed",
			"call_id": tool.callID,
			"name":    tool.name,
			"input":   input,
		}
	} else {
		if strings.TrimSpace(arguments) == "" {
			arguments = "{}"
		}
		donePayload := map[string]any{
			"item_id":      tool.item.id,
			"output_index": tool.item.index,
			"arguments":    arguments,
			"name":         tool.name,
		}
		if tool.namespace != "" {
			donePayload["namespace"] = tool.namespace
		}
		if err := s.emit("response.function_call_arguments.done", donePayload); err != nil {
			return err
		}
		item = map[string]any{
			"id":        tool.item.id,
			"type":      "function_call",
			"status":    "completed",
			"call_id":   tool.callID,
			"name":      tool.name,
			"arguments": arguments,
		}
	}
	if tool.namespace != "" {
		item["namespace"] = tool.namespace
	}
	s.items[tool.item.index] = item
	return s.emit("response.output_item.done", map[string]any{
		"output_index": tool.item.index,
		"item":         item,
	})
}

func (s *responsesSSEStreamSink) Finalize(response map[string]any, usage Usage, hasToolCalls bool) error {
	if s.aborted || s.finalized {
		return nil
	}
	s.finalized = true
	if err := s.Start(response); err != nil {
		return err
	}
	if err := s.closeReasoning(); err != nil {
		return err
	}
	if err := s.closeText(); err != nil {
		return err
	}
	if err := s.closeRefusal(); err != nil {
		return err
	}
	for _, key := range append([]string(nil), s.toolOrder...) {
		tool := s.tools[key]
		if tool != nil && !tool.item.done {
			if err := s.ToolDone(key); err != nil {
				return err
			}
		}
	}
	if err := s.emitGeminiToolSignatureCarrier(); err != nil {
		return err
	}
	items := make([]any, 0, len(s.order))
	var outputText strings.Builder
	sort.Ints(s.order)
	for _, index := range s.order {
		if item, ok := s.items[index]; ok {
			items = append(items, item)
			if item["type"] == "message" {
				outputText.WriteString(chatMessageText(item))
			}
		}
	}
	status := responsesStatusForFinishReason(mapStringValue(response, "finish_reason"))
	final := map[string]any{
		"id":          s.responseID,
		"object":      "response",
		"created_at":  s.createdAt,
		"status":      status,
		"model":       s.model,
		"output":      items,
		"output_text": outputText.String(),
		"usage":       openAIResponsesUsageObject(usage),
	}
	if status == "incomplete" {
		final["incomplete_details"] = map[string]any{"reason": responsesIncompleteReason(mapStringValue(response, "finish_reason"))}
	}
	s.finalResponse = final
	eventType := "response.completed"
	if status == "incomplete" {
		eventType = "response.incomplete"
	}
	return s.emit(eventType, map[string]any{"response": final})
}

func (s *responsesSSEStreamSink) emitGeminiToolSignatureCarrier() error {
	signatures := map[string]string{}
	for _, key := range s.toolOrder {
		tool := s.tools[key]
		if tool == nil {
			continue
		}
		callID := strings.TrimSpace(tool.callID)
		signature := strings.TrimSpace(tool.signature)
		if callID != "" && signature != "" {
			signatures[callID] = signature
		}
	}
	carrier := geminiToolSignatureReasoningItem(signatures)
	if carrier == nil {
		return nil
	}
	index := s.allocateIndex()
	s.order = append(s.order, index)
	s.items[index] = carrier
	if err := s.emit("response.output_item.added", map[string]any{
		"output_index": index,
		"item": map[string]any{
			"id":      carrier["id"],
			"type":    "reasoning",
			"status":  "in_progress",
			"summary": []any{},
		},
	}); err != nil {
		return err
	}
	return s.emit("response.output_item.done", map[string]any{
		"output_index": index,
		"item":         carrier,
	})
}

func (s *responsesSSEStreamSink) Abort() {
	s.aborted = true
}

func (s *responsesSSEStreamSink) Response() map[string]any {
	return s.finalResponse
}

func (s *responsesSSEStreamSink) closeText() error {
	if s.text == nil || !s.text.open || s.text.done {
		return nil
	}
	return s.TextDone()
}

func (s *responsesSSEStreamSink) closeRefusal() error {
	if s.refusal == nil || !s.refusal.open || s.refusal.done {
		return nil
	}
	return s.RefusalDone()
}

func (s *responsesSSEStreamSink) closeReasoning() error {
	if s.reasoning == nil || !s.reasoning.open || s.reasoning.done {
		return nil
	}
	return s.ReasoningDone(s.reasoning.sig)
}

func (s *responsesSSEStreamSink) allocateIndex() int {
	index := s.nextIndex
	s.nextIndex++
	return index
}

func (s *responsesSSEStreamSink) emit(eventType string, payload map[string]any) error {
	payload["type"] = eventType
	payload["sequence_number"] = s.sequence
	s.sequence++
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.writer, "event: %s\ndata: %s\n\n", eventType, encoded); err != nil {
		return err
	}
	if flusher, ok := s.writer.(streamFlusher); ok {
		flusher.Flush()
	}
	return nil
}
