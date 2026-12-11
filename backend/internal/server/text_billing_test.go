package server

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"testing"

	pluginmeta "tokenhub/backend/internal/plugin"
)

func TestSpeechBillsInputTextByCharacterQuantum(t *testing.T) {
	calls := 0
	server, store, key := newMediaGatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]json.RawMessage
		decodeFixtureRequest(t, r.Body, &body)
		var input string
		_ = json.Unmarshal(body["input"], &input)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("audio-bytes"))
	}, "audio")
	metadata := map[string]string{
		textPriceKey:        "3.5",
		textPriceQuantumKey: "10000",
		textPriceUnitKey:    "character",
		textPriceMetricKey:  textMetricCJKDouble,
	}
	store.AddModel(Model{Name: "public-media", Modality: "audio", Status: StatusActive, Metadata: metadata})
	store.AddProviderModel(ProviderModel{ProviderID: "media-provider", UpstreamModel: "vendor-media", Modality: "audio", Metadata: metadata})

	// "Hi你好" = 2 ASCII + 2 CJK x2 = 6 billable characters.
	response := doJSON(t, server.Handler(), http.MethodPost, "/v1/audio/speech", map[string]any{"model": "public-media", "input": "Hi你好"}, key)
	if response.Code != http.StatusOK || response.Body != "audio-bytes" || calls != 1 {
		t.Fatalf("speech delivery changed: status=%d calls=%d body=%s", response.Code, calls, response.Body)
	}
	rows := store.ListUsageRecords()
	if len(rows) != 1 {
		t.Fatalf("unexpected usage rows: %+v", rows)
	}
	// Legacy metadata has no currency; the rate is read as USD, matching
	// audio_price_usd_per_second. Rate cards carry the currency and FX instead.
	want := 6.0 / 10000 * 3.5
	if rows[0].TotalTokens != 0 || math.Abs(rows[0].CostUSD-want) > 1e-12 {
		t.Fatalf("text billing failed: %+v want=%v", rows[0], want)
	}
	var entry meteringEntry
	if err := store.db.First(&entry, "id = ?", rows[0].RequestID+":shadow").Error; err != nil {
		t.Fatal(err)
	}
	var settlement struct {
		Tenant meteringShadowCharge `json:"tenant"`
	}
	if err := json.Unmarshal([]byte(entry.Payload), &settlement); err != nil {
		t.Fatal(err)
	}
	evidence := settlement.Tenant.TextEvidence
	if evidence == nil || evidence.Quantity == nil || *evidence.Quantity != 6 || evidence.Metric != textMetricCJKDouble || evidence.Unit != "character" {
		t.Fatalf("lost text evidence: %+v", evidence)
	}
	if settlement.Tenant.Charge == nil || len(settlement.Tenant.Charge.Lines) != 1 || settlement.Tenant.Charge.Lines[0].Kind != "character" {
		t.Fatalf("text not natively priced: %+v", settlement.Tenant)
	}
}

func TestSpeechTextBillingKeepsTokenlessResponsesAndRejectsMissingInput(t *testing.T) {
	server, store, key := newMediaGatewayFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = io.WriteString(w, "audio-bytes")
	}, "audio")
	metadata := map[string]string{textPriceKey: "2", textPriceQuantumKey: "100", textPriceUnitKey: "character"}
	if _, err := store.UpdateModel("public-media", Model{Metadata: metadata}); err != nil {
		t.Fatal(err)
	}
	store.AddProviderModel(ProviderModel{ProviderID: "media-provider", UpstreamModel: "vendor-media", Modality: "audio", Metadata: metadata})

	// No input field: the count is unknown and must not be billed as zero.
	response := doJSON(t, server.Handler(), http.MethodPost, "/v1/audio/speech", map[string]any{"model": "public-media", "voice": "alloy"}, key)
	if response.Code != http.StatusOK {
		t.Fatalf("delivery failed: %d %s", response.Code, response.Body)
	}
	rows := store.ListUsageRecords()
	if len(rows) != 0 {
		t.Fatalf("unknown text billed: %+v", rows)
	}
	var shadow meteringEntry
	if err := store.db.Order("id desc").First(&shadow, "kind = ?", "shadow_settlement").Error; err != nil {
		t.Fatal(err)
	}
	var settlement struct {
		Tenant meteringShadowCharge `json:"tenant"`
	}
	if err := json.Unmarshal([]byte(shadow.Payload), &settlement); err != nil {
		t.Fatal(err)
	}
	if settlement.Tenant.Reason != "usage_presence_unknown" || settlement.Tenant.Charge != nil {
		t.Fatalf("unknown text not left pending: %+v", settlement.Tenant)
	}
}

func TestSpeechWithoutTextPriceMetadataKeepsTokenPath(t *testing.T) {
	server, store, key := newMediaGatewayFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = io.WriteString(w, "audio-bytes")
	}, "audio")
	store.AddProviderModel(ProviderModel{ProviderID: "media-provider", UpstreamModel: "vendor-media", Modality: "audio"})
	response := doJSON(t, server.Handler(), http.MethodPost, "/v1/audio/speech", map[string]any{"model": "public-media", "input": "Hello"}, key)
	if response.Code != http.StatusOK {
		t.Fatalf("delivery failed: %d %s", response.Code, response.Body)
	}
	rows := store.ListUsageRecords()
	if len(rows) != 0 {
		t.Fatalf("unconfigured text pricing charged: %+v", rows)
	}
}

func TestSpeechTextBillingMeasuresTheTextSentUpstream(t *testing.T) {
	server, store, key := newMediaGatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		decodeFixtureRequest(t, r.Body, &body)
		var input string
		_ = json.Unmarshal(body["input"], &input)
		if input != "masked" {
			t.Errorf("privacy patch missing: %q", input)
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("audio"))
	}, "audio")
	metadata := map[string]string{textPriceKey: "1", textPriceQuantumKey: "1", textPriceUnitKey: "character"}
	if _, err := store.UpdateModel("public-media", Model{Metadata: metadata}); err != nil {
		t.Fatal(err)
	}
	store.AddProviderModel(ProviderModel{ProviderID: "media-provider", UpstreamModel: "vendor-media", Modality: "audio", Metadata: metadata})
	hook := pluginmeta.GatewayHookDescriptor{PluginID: "tokenhub.test-text", HookID: "mask", Stage: pluginmeta.StageRequestTransform, Priority: 1000, Reads: []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest}, Writes: []pluginmeta.GatewayDataClass{pluginmeta.DataProviderRequest}, FailurePolicy: pluginmeta.FailurePolicyFailClosed}
	if err := server.gatewayChain.RegisterHook(hook); err != nil {
		t.Fatal(err)
	}
	if err := server.gatewayHooks.RegisterHandler(hook, pluginmeta.GatewayHookHandlerFunc(func(_ context.Context, input pluginmeta.GatewayHookInput) (pluginmeta.GatewayHookResult, error) {
		var body map[string]any
		if err := json.Unmarshal(input.Data[pluginmeta.DataProviderRequest], &body); err != nil {
			t.Fatal(err)
		}
		body["input"] = "masked"
		return rawProviderRequestPatch(t, body), nil
	})); err != nil {
		t.Fatal(err)
	}
	// The original prompt is longer than the masked text that reaches upstream.
	response := doJSON(t, server.Handler(), http.MethodPost, "/v1/audio/speech", map[string]any{"model": "public-media", "input": "a much longer private prompt"}, key)
	if response.Code != http.StatusOK {
		t.Fatalf("delivery failed: %d %s", response.Code, response.Body)
	}
	rows := store.ListUsageRecords()
	if len(rows) != 1 || math.Abs(rows[0].CostUSD-6) > 1e-12 {
		t.Fatalf("billed the pre-hook prompt instead of the upstream text: %+v", rows)
	}
}

func TestTextPriceMetadataValidationAndCountingModes(t *testing.T) {
	valid := map[string]string{textPriceKey: "3.5", textPriceQuantumKey: "10000", textPriceUnitKey: "character", textPriceMetricKey: textMetricCJKDouble}
	if err := validateTextPriceMetadata(valid); err != nil {
		t.Fatalf("valid metadata rejected: %v", err)
	}
	if err := validateTextPriceMetadata(map[string]string{textPriceKey: "0", textPriceUnitKey: "character"}); err != nil {
		t.Fatalf("explicit free price rejected: %v", err)
	}
	if got := textPriceQuantum(map[string]string{textPriceQuantumKey: "10000"}); got != 10000 {
		t.Fatalf("quantum lost: %d", got)
	}
	for name, metadata := range map[string]map[string]string{
		"unit":    {textPriceKey: "1", textPriceUnitKey: "token"},
		"rate":    {textPriceKey: "-1", textPriceUnitKey: "character"},
		"quantum": {textPriceKey: "1", textPriceQuantumKey: "0", textPriceUnitKey: "character"},
		"metric":  {textPriceKey: "1", textPriceUnitKey: "character", textPriceMetricKey: "utf16"},
	} {
		if err := validateTextPriceMetadata(metadata); err == nil {
			t.Errorf("%s: invalid metadata accepted: %+v", name, metadata)
		}
	}
	for _, tc := range []struct {
		metric, text string
		want         int64
	}{
		{textMetricCodepoint, "Hi你好", 4},
		{textMetricCJKDouble, "Hi你好", 6},
		{textMetricCJKDouble, "你好，世界", 9},
		{textMetricUTF8Bytes, "Hi你好", 8},
	} {
		if got := countBillableText(tc.text, tc.metric); got != tc.want {
			t.Errorf("%s: got %d want %d", tc.metric, got, tc.want)
		}
	}
}
