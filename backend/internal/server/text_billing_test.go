package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"tokenhub/backend/internal/metering"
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
		textPriceMetricKey:  textMetricCodepoint,
	}
	store.AddModel(Model{Name: "public-media", Modality: "audio", Status: StatusActive, Metadata: metadata})
	store.AddProviderModel(ProviderModel{ProviderID: "media-provider", UpstreamModel: "vendor-media", Modality: "audio", Metadata: map[string]string{
		textPriceKey: "3.5", textPriceQuantumKey: "10000", textPriceUnitKey: "character", textPriceMetricKey: textMetricCJKDouble,
	}})

	// The tenant counts four code points and the provider counts six units.
	response := doJSON(t, server.Handler(), http.MethodPost, "/v1/audio/speech", map[string]any{"model": "public-media", "input": "Hi你好"}, key)
	if response.Code != http.StatusOK || response.Body != "audio-bytes" || calls != 1 {
		t.Fatalf("speech delivery changed: status=%d calls=%d body=%s", response.Code, calls, response.Body)
	}
	rows := store.ListUsageRecords()
	if len(rows) != 1 {
		t.Fatalf("unexpected usage rows: %+v", rows)
	}
	if rows[0].TotalTokens != 0 || math.Abs(rows[0].CostUSD-0.0014) > 1e-12 || math.Abs(rows[0].ProviderCostUSD-0.0021) > 1e-12 {
		t.Fatalf("tenant and provider text costs did not use separate metrics: %+v", rows[0])
	}
	var entry meteringEntry
	if err := store.db.First(&entry, "id = ?", rows[0].RequestID+":shadow").Error; err != nil {
		t.Fatal(err)
	}
	var settlement struct {
		Tenant   meteringShadowCharge    `json:"tenant"`
		Attempts []meteringAttemptCharge `json:"attempts"`
	}
	if err := json.Unmarshal([]byte(entry.Payload), &settlement); err != nil {
		t.Fatal(err)
	}
	evidence := settlement.Tenant.TextEvidence
	if evidence == nil || evidence.Quantity == nil || *evidence.Quantity != 4 || evidence.Metric != textMetricCodepoint || evidence.Unit != "character" {
		t.Fatalf("lost text evidence: %+v", evidence)
	}
	if settlement.Tenant.Charge == nil || len(settlement.Tenant.Charge.Lines) != 1 || settlement.Tenant.Charge.Lines[0].Kind != "character" {
		t.Fatalf("text not natively priced: %+v", settlement.Tenant)
	}
	if len(settlement.Attempts) != 1 {
		t.Fatalf("expected one provider attempt: %+v", settlement.Attempts)
	}
	provider := settlement.Attempts[0].Charge
	if e := provider.TextEvidence; e == nil || e.Quantity == nil || *e.Quantity != 6 || e.Metric != textMetricCJKDouble {
		t.Fatalf("lost provider text evidence: %+v", e)
	}
}

func TestSpeechProviderTextEvidenceSkipsRequestsThatNeverLeftTheGateway(t *testing.T) {
	server, store, key := newMediaGatewayFixture(t, func(http.ResponseWriter, *http.Request) {
		t.Error("failed transport reached the fixture upstream")
	}, "audio")
	textPrice := map[string]string{textPriceKey: "3.5", textPriceQuantumKey: "10000", textPriceUnitKey: "character"}
	model := store.ListModels()[0]
	model.Metadata = textPrice
	if _, err := store.UpdateModel(model.Name, model); err != nil {
		t.Fatal(err)
	}
	providerModels := store.ListProviderModels()
	if len(providerModels) == 0 {
		store.AddProviderModel(ProviderModel{ProviderID: "media-provider", UpstreamModel: "vendor-media", Modality: "audio", Metadata: cloneStringMap(textPrice)})
	}
	for _, providerModel := range providerModels {
		providerModel.Metadata = cloneStringMap(textPrice)
		if _, err := store.UpdateProviderModel(providerModel.ID, providerModel); err != nil {
			t.Fatal(err)
		}
	}
	failure := newProviderProxyTransportError("connect", errors.New("fixture proxy failure"))
	adapter := OpenAICompatibleAdapter{Client: &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return nil, failure
	})}}
	server.adapterRegistry.Register(ProviderOpenAICompatible, adapter, AdapterCapabilityMedia)
	response := doJSON(t, server.Handler(), http.MethodPost, "/v1/audio/speech", map[string]any{
		"model": "public-media", "input": strings.Repeat("a", 10000),
	}, key)
	if response.Code != http.StatusBadGateway {
		t.Fatalf("proxy failure status=%d body=%s", response.Code, response.Body)
	}
	rows := store.ListUsageRecords()
	for _, row := range rows {
		if row.ProviderCostUSD != 0 || row.CostUSD != 0 || row.TotalTokens != 0 {
			t.Fatalf("pre-send failure was billed: %+v", rows)
		}
	}
}

func TestSpeechProviderTextEvidenceUsesOnlyTheAcceptedFailoverAttempt(t *testing.T) {
	calls := 0
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = io.WriteString(w, "audio-bytes")
	}))
	defer backup.Close()
	server, store, key := newMediaGatewayFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"rejected"}}`)
	}, "audio")
	textPrice := map[string]string{textPriceKey: "3.5", textPriceQuantumKey: "10000", textPriceUnitKey: "character"}
	model := store.ListModels()[0]
	model.Metadata = textPrice
	if _, err := store.UpdateModel(model.Name, model); err != nil {
		t.Fatal(err)
	}
	providerModels := store.ListProviderModels()
	if len(providerModels) == 0 {
		store.AddProviderModel(ProviderModel{ProviderID: "media-provider", UpstreamModel: "vendor-media", Modality: "audio",
			Metadata: map[string]string{textPriceKey: "7", textPriceQuantumKey: "10000", textPriceUnitKey: "character"}})
	}
	for _, providerModel := range providerModels {
		providerModel.Metadata = map[string]string{textPriceKey: "7", textPriceQuantumKey: "10000", textPriceUnitKey: "character"}
		if _, err := store.UpdateProviderModel(providerModel.ID, providerModel); err != nil {
			t.Fatal(err)
		}
	}
	backupProvider := store.AddProvider(Provider{ID: "backup-media-provider", Type: ProviderOpenAICompatible, BaseURL: backup.URL + "/v1", Status: StatusActive, Healthy: true})
	store.AddProviderModel(ProviderModel{ProviderID: backupProvider.ID, UpstreamModel: "backup-media", Modality: "audio",
		Metadata: map[string]string{textPriceKey: "3.5", textPriceQuantumKey: "10000", textPriceUnitKey: "character"}})
	store.AddRoute(ModelRoute{ID: "backup-media-route", ModelName: "public-media", ProviderID: backupProvider.ID, ProviderModel: "backup-media", Status: StatusActive, Priority: 2, Weight: 100})

	response := doJSON(t, server.Handler(), http.MethodPost, "/v1/audio/speech", map[string]any{
		"model": "public-media", "input": strings.Repeat("a", 10000),
	}, key)
	if response.Code != http.StatusOK || calls != 1 {
		t.Fatalf("failover did not accept the backup: status=%d calls=%d body=%s", response.Code, calls, response.Body)
	}
	rows := store.ListUsageRecords()
	if len(rows) != 1 || math.Abs(rows[0].ProviderCostUSD-3.5) > 1e-12 || math.Abs(rows[0].CostUSD-3.5) > 1e-12 {
		t.Fatalf("rejected attempt contributed provider cost: %+v", rows)
	}
}

func TestMediaProviderTextEvidenceOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"success", nil, true},
		{"ambiguous timeout", &ProviderInvocationError{Err: context.DeadlineExceeded, Disposition: ProviderErrorOutcomeUnknown}, true},
		{"committed stream", &ProviderInvocationError{Err: io.ErrUnexpectedEOF, Disposition: ProviderErrorStreamCommitted}, true},
		{"known egress failure", &ProviderInvocationError{Err: errors.New("connect failed"), Disposition: ProviderErrorEgress}, false},
		{"policy rejection", &ProviderInvocationError{Err: errors.New("rejected"), Disposition: ProviderErrorPolicy}, false},
		{"provider rejection", NewHTTPError(http.StatusUnauthorized, "provider_auth_error", "rejected"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mediaProviderTextEvidence(&TextUsageEvidence{}, tc.err)
			if (got != nil) != tc.want || got != nil && got.Unconfirmed != (tc.err != nil) {
				t.Fatalf("unexpected evidence for %v: %+v", tc.err, got)
			}
		})
	}
}

func TestSpeechUnconfirmedAttemptsKeepCountsWithoutProviderCharges(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{name: "connection refused", err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}},
		{name: "timeout", err: context.DeadlineExceeded},
		{name: "request timeout", status: http.StatusRequestTimeout},
		{name: "unavailable", status: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, store, key := newMediaGatewayFixture(t, func(w http.ResponseWriter, _ *http.Request) {
				if tc.err != nil {
					t.Error("transport failure reached the upstream")
					return
				}
				w.WriteHeader(tc.status)
			}, "audio")
			store.AddProviderModel(ProviderModel{ProviderID: "media-provider", UpstreamModel: "vendor-media", Modality: "audio",
				Metadata: map[string]string{textPriceKey: "3.5", textPriceQuantumKey: "10000", textPriceUnitKey: "character"}})
			if tc.err != nil {
				adapter := OpenAICompatibleAdapter{Client: &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
					return nil, tc.err
				})}}
				server.adapterRegistry.Register(ProviderOpenAICompatible, adapter, AdapterCapabilityMedia)
			}
			response := doJSON(t, server.Handler(), http.MethodPost, "/v1/audio/speech", map[string]any{
				"model": "public-media", "input": strings.Repeat("a", 10000),
			}, key)
			if response.Code < 400 {
				t.Fatalf("expected failed speech response, got %d", response.Code)
			}
			rows := store.ListUsageRecords()
			if len(rows) != 1 || rows[0].ProviderCostUSD != 0 || rows[0].CostUSD != 0 {
				t.Fatalf("expected a usage record without charges: %+v", rows)
			}
			var entry meteringEntry
			if err := store.db.First(&entry, "id = ?", rows[0].RequestID+":shadow").Error; err != nil {
				t.Fatal(err)
			}
			var settlement struct{ Attempts []meteringAttemptCharge }
			if err := json.Unmarshal([]byte(entry.Payload), &settlement); err != nil || len(settlement.Attempts) != 1 {
				t.Fatalf("expected one settled attempt: %v, %+v", err, settlement)
			}
			charge := settlement.Attempts[0].Charge
			if e := charge.TextEvidence; e == nil || e.Quantity == nil || *e.Quantity != 10000 || charge.LegacyUSD != "" || charge.Charge != nil {
				t.Fatalf("expected measured characters without a provider charge: %+v", charge)
			}
			at := rows[0].CreatedAt.UTC()
			statement, err := store.BillingStatement(context.Background(), statementQuery{
				Side: "provider", Timezone: "UTC", ProviderID: "media-provider",
				From: at.AddDate(0, 0, -1).Format(time.DateOnly), To: at.AddDate(0, 0, 1).Format(time.DateOnly),
			})
			if err != nil || len(statement.Rows) != 1 {
				t.Fatalf("expected one provider statement row: %v, %+v", err, statement.Rows)
			}
			if row := statement.Rows[0]; row.Status != "pending" || row.Reason != "possibly_sent" || row.Amount != nil || row.USD != nil || len(row.Lines) != 0 {
				t.Fatalf("expected pending statement without an estimate: %+v", row)
			}
		})
	}
}

func TestProviderOnlySpeechTextPriceUsesUSDWithNonUSDCard(t *testing.T) {
	server, store, key := newMediaGatewayFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = io.WriteString(w, "audio")
	}, "audio")
	store.AddProviderModel(ProviderModel{ProviderID: "media-provider", UpstreamModel: "vendor-media", Modality: "audio",
		Metadata: map[string]string{textPriceKey: "3.5", textPriceQuantumKey: "10000", textPriceUnitKey: "character"}})
	if _, err := store.PublishMeteringCard(meteringRateCard{Kind: "provider", Target: "media-provider:vendor-media", Currency: "CNY", Source: "test", Rates: metering.Rates{Input: "1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishMeteringExchangeRate(meteringExchangeRate{Currency: "CNY", Rate: "0.14", Source: "test"}); err != nil {
		t.Fatal(err)
	}
	response := doJSON(t, server.Handler(), http.MethodPost, "/v1/audio/speech", map[string]any{"model": "public-media", "input": strings.Repeat("a", 10000)}, key)
	if response.Code != http.StatusOK {
		t.Fatalf("delivery failed: %d %s", response.Code, response.Body)
	}
	rows := store.ListUsageRecords()
	if len(rows) != 1 || rows[0].ProviderCostUSD != 3.5 || rows[0].CostUSD != 0 {
		t.Fatalf("provider-only pricing should record USD 3.50 and no tenant cost: %+v", rows)
	}
	at := rows[0].CreatedAt.UTC()
	statement, err := store.BillingStatement(context.Background(), statementQuery{
		Side: "provider", Timezone: "UTC", ProviderID: "media-provider",
		From: at.AddDate(0, 0, -1).Format(time.DateOnly), To: at.AddDate(0, 0, 1).Format(time.DateOnly),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(statement.Rows) != 1 {
		t.Fatalf("expected one provider statement row: %+v", statement.Rows)
	}
	row := statement.Rows[0]
	if row.Price == nil || row.Price.Currency != "CNY" || row.Price.ExchangeRate != "0.14" || row.Price.TextPriceQuantum != "10000" ||
		row.Currency != "USD" || row.Amount == nil || !equalStatementMoney(*row.Amount, "3.5") || row.USD == nil || *row.USD != *row.Amount ||
		len(row.Lines) != 1 || row.Lines[0].Quantity != "10000" || row.Lines[0].Rate != "3.5" {
		t.Fatalf("statement did not reconcile with USD provider cost: %+v", row)
	}
}

func TestCaptureTextEvidenceDistinguishesAbsentAndEmptyInput(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"missing", ""}, {"null", "null"}, {"empty", `""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fields := map[string]json.RawMessage{}
			if tc.raw != "" {
				fields["input"] = json.RawMessage(tc.raw)
			}
			e := captureTextEvidence(fields, textMetricCodepoint)
			if tc.name == "empty" {
				if e.Quantity == nil || *e.Quantity != 0 || e.Source != "request" {
					t.Fatalf("expected a measured zero: %+v", e)
				}
			} else if e.Quantity != nil || e.Source != "unreported" {
				t.Fatalf("expected unreported usage: %+v", e)
			}
		})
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
	if len(rows) != 1 || math.Abs(rows[0].CostUSD-6) > 1e-12 || math.Abs(rows[0].ProviderCostUSD-6) > 1e-12 {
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
