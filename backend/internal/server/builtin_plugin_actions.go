package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	pluginmeta "tokenhub/backend/internal/plugin"
)

func registerBuiltinPluginActions(server *Server, actions builtinActionRegistrar) {
	registerBuiltinSubscriptionActions(server, actions)
	registerBuiltinSubscriptionWorkerActions(server, actions)
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.oauth.start",
		Kind:       pluginmeta.ActionKindExternalRedirect,
		Title:      "Start OpenAI Codex account OAuth",
		Capability: "oauth.start",
		Subject:    ProviderOpenAICodex,
		Metadata: map[string]string{
			"oauth_redirect_uri": openAIAccountOAuthRedirectURI,
			"notice_login_step":  "Sign in to OpenAI/Codex and complete authorization on the page that opens.",
			"callback_eyebrow":   "OpenAI/Codex authorization",
		},
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"redirect_uri": map[string]any{"type": "string"},
				"return_url":   map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"auth_url", "session_id", "state", "redirect_uri", "expires_at"}, map[string]string{
			"auth_url":     "string",
			"session_id":   "string",
			"state":        "string",
			"redirect_uri": "string",
			"expires_at":   "string",
		}),
	}, pluginmeta.ActionHandlerFunc(func(_ context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload providerAccountOAuthGenerateRequest
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		response, err := server.generateOpenAIAccountOAuth(payload, nil)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: response, RedirectURL: response.AuthURL}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.oauth.exchange",
		Kind:       pluginmeta.ActionKindMutate,
		Title:      "Exchange OpenAI Codex account OAuth code",
		Capability: "oauth.exchange",
		Subject:    ProviderOpenAICodex,
		Metadata: map[string]string{
			"oauth_redirect_uri":   openAIAccountOAuthRedirectURI,
			"result_secret_policy": "provider_account_credentials",
		},
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"session_id", "state", "code"},
			"properties": map[string]any{
				"session_id":   map[string]any{"type": "string"},
				"state":        map[string]any{"type": "string"},
				"code":         map[string]any{"type": "string"},
				"redirect_uri": map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema(nil, map[string]string{
			"access_token":    "string",
			"refresh_token":   "string",
			"id_token":        "string",
			"client_id":       "string",
			"scopes":          "string",
			"token_type":      "string",
			"expires_in":      "integer",
			"expires_at":      "string",
			"account_email":   "string",
			"account_id":      "string",
			"user_id":         "string",
			"organization_id": "string",
			"plan_type":       "string",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload providerAccountOAuthExchangeRequest
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		info, err := server.exchangeOpenAIAccountOAuth(ctx, payload)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: info}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.quota.read",
		Kind:       pluginmeta.ActionKindRead,
		Title:      "Read OpenAI Codex account quota",
		Capability: "quota.read",
		Subject:    ProviderOpenAICodex,
		Metadata: map[string]string{
			"provider_resource_type": ProviderResourceOpenAISubscription,
			"panel_title":            "OpenAI Codex subscription quota",
			"panel_description":      "Query live ChatGPT/Codex plan usage and reset times. Data refreshes every 10 minutes and can also be refreshed manually.",
		},
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"resource_id"},
			"properties": map[string]any{
				"resource_id": map[string]any{"type": "string"},
				"refresh":     map[string]any{"type": "boolean"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"fetched_at"}, map[string]string{
			"user_id":    "string",
			"account_id": "string",
			"email":      "string",
			"plan_type":  "string",
			"fetched_at": "integer",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload struct {
			ResourceID string `json:"resource_id"`
			Refresh    bool   `json:"refresh"`
		}
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		quota, err := server.queryOpenAIAccountQuotaCached(ctx, payload.ResourceID, payload.Refresh)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: quota}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.quota.reset_credits.read",
		Kind:       pluginmeta.ActionKindRead,
		Title:      "Read OpenAI Codex quota reset credits",
		Capability: "quota.reset_credits.read",
		Subject:    ProviderOpenAICodex,
		Metadata: map[string]string{
			"provider_resource_type": ProviderResourceOpenAISubscription,
		},
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"resource_id"},
			"properties": map[string]any{
				"resource_id": map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"available_count", "credits", "fetched_at"}, map[string]string{
			"available_count":   "integer",
			"credits":           "array",
			"fetched_at":        "integer",
			"pending_operation": "object",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload struct {
			ResourceID string `json:"resource_id"`
		}
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		credits, err := server.queryOpenAIAccountQuotaResetCredits(ctx, payload.ResourceID)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: credits}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.quota.reset",
		Kind:       pluginmeta.ActionKindMutate,
		Title:      "Reset OpenAI Codex quota",
		Capability: "quota.reset",
		Subject:    ProviderOpenAICodex,
		Metadata: map[string]string{
			"provider_resource_type":                  ProviderResourceOpenAISubscription,
			"danger_confirmation":                     openAIAccountQuotaResetDangerValue,
			"quota_reset.legacy_storage_key_prefixes": "tokenhub.codex-quota-reset.",
			"quota_reset.final_error_codes":           "openai_quota_reset_forbidden",
			"quota_reset.unknown_outcome_codes":       "openai_quota_reset_outcome_unknown",
		},
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"resource_id", "confirm", "idempotency_key", "expected_available_count", "credit_id", "danger_confirmation"},
			"properties": map[string]any{
				"resource_id":              map[string]any{"type": "string"},
				"confirm":                  map[string]any{"type": "boolean"},
				"idempotency_key":          map[string]any{"type": "string"},
				"expected_available_count": map[string]any{"type": "integer"},
				"credit_id":                map[string]any{"type": "string"},
				"danger_confirmation":      map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema(nil, map[string]string{
			"code":          "string",
			"status":        "string",
			"operation_id":  "string",
			"message":       "string",
			"windows_reset": "integer",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload struct {
			ResourceID             string `json:"resource_id"`
			Confirm                bool   `json:"confirm"`
			IdempotencyKey         string `json:"idempotency_key"`
			ExpectedAvailableCount int    `json:"expected_available_count"`
			CreditID               string `json:"credit_id"`
			DangerConfirmation     string `json:"danger_confirmation"`
		}
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		if strings.TrimSpace(payload.DangerConfirmation) != openAIAccountQuotaResetDangerValue {
			return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "quota_reset_danger_confirmation_required", "The dangerous operation confirmation header is required")
		}
		creditID := payload.CreditID
		req := openAIAccountQuotaResetRequest{
			Confirm:                payload.Confirm,
			IdempotencyKey:         payload.IdempotencyKey,
			ExpectedAvailableCount: &payload.ExpectedAvailableCount,
			CreditID:               &creditID,
		}
		if err := validateOpenAIAccountQuotaResetRequest(req, payload.IdempotencyKey); err != nil {
			return pluginmeta.ActionResult{}, err
		}
		result, err := server.resetOpenAIAccountQuota(ctx, payload.ResourceID, req)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: result}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.probe.run",
		Kind:       pluginmeta.ActionKindTest,
		Title:      "Test OpenAI Codex account resource",
		Capability: "probe.run",
		Subject:    ProviderOpenAICodex,
		Metadata: map[string]string{
			"provider_resource_type":  ProviderResourceOpenAISubscription,
			"default_payload_json":    `{"speed":"standard","prompt":"Please respond with one short sentence confirming the Codex connection works."}`,
			"probe_fields":            "model,reasoning_effort,speed,prompt",
			"probe_reasoning_efforts": strings.Join(codexProbeReasoningEfforts, ","),
			"ui_default_model":        openAICodexDefaultProbeModel,
		},
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"resource_id"},
			"properties": map[string]any{
				"resource_id":      map[string]any{"type": "string"},
				"model":            map[string]any{"type": "string"},
				"reasoning_effort": map[string]any{"type": "string"},
				"speed":            map[string]any{"type": "string"},
				"prompt":           map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"resource_id", "model", "output_text", "latency_ms"}, map[string]string{
			"resource_id":           "string",
			"model":                 "string",
			"reasoning_effort":      "string",
			"speed":                 "string",
			"upstream_service_tier": "string",
			"output_text":           "string",
			"usage":                 "object",
			"latency_ms":            "integer",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload struct {
			ResourceID      string `json:"resource_id"`
			Model           string `json:"model"`
			ReasoningEffort string `json:"reasoning_effort"`
			Speed           string `json:"speed"`
			Prompt          string `json:"prompt"`
		}
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		result, err := server.integrations.TestProviderResource(ctx, payload.ResourceID, &ProviderProbeRequest{
			Model:           payload.Model,
			ReasoningEffort: payload.ReasoningEffort,
			Speed:           payload.Speed,
			Prompt:          payload.Prompt,
		})
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: result}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.provider.probe.run",
		Kind:       pluginmeta.ActionKindTest,
		Title:      "Test OpenAI Codex provider",
		Capability: "provider.probe.run",
		Subject:    ProviderOpenAICodex,
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"provider_id"},
			"properties": map[string]any{
				"provider_id": map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"provider_id", "healthy", "succeeded", "failed"}, map[string]string{
			"provider_id": "string",
			"healthy":     "boolean",
			"succeeded":   "integer",
			"failed":      "integer",
			"results":     "array",
			"errors":      "array",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload struct {
			ProviderID string `json:"provider_id"`
		}
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		result, err := server.integrations.TestProvider(ctx, payload.ProviderID)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: result}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.models.read",
		Kind:       pluginmeta.ActionKindRead,
		Title:      "Read OpenAI Codex resource models",
		Capability: "models.read",
		Subject:    ProviderOpenAICodex,
		Metadata: map[string]string{
			"provider_resource_type": ProviderResourceOpenAISubscription,
		},
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"resource_id"},
			"properties": map[string]any{
				"resource_id": map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"id", "models_count", "models"}, map[string]string{
			"id":              "string",
			"name":            "string",
			"display_name":    "string",
			"type":            "string",
			"base_url":        "string",
			"doc_url":         "string",
			"categories":      "array",
			"category_counts": "object",
			"models_count":    "integer",
			"source":          "string",
			"etag":            "string",
			"models":          "array",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload struct {
			ResourceID string `json:"resource_id"`
		}
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		catalog, err := server.queryOpenAICodexModels(ctx, payload.ResourceID)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: catalog}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.models.preview",
		Kind:       pluginmeta.ActionKindRead,
		Title:      "Preview OpenAI Codex models with credentials",
		Capability: "models.preview",
		Subject:    ProviderOpenAICodex,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"access_token":    map[string]any{"type": "string"},
				"account_id":      map[string]any{"type": "string"},
				"organization_id": map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"id", "models_count", "models"}, map[string]string{
			"id":              "string",
			"name":            "string",
			"display_name":    "string",
			"type":            "string",
			"base_url":        "string",
			"doc_url":         "string",
			"categories":      "array",
			"category_counts": "object",
			"models_count":    "integer",
			"source":          "string",
			"etag":            "string",
			"models":          "array",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var credentials ProviderResourceCredentials
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &credentials); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		codexSubscription, err := server.codexSubscriptionAdapter()
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		catalog, err := codexSubscription.ModelsWithCredentials(ctx, credentials)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: catalog}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.kronk",
		ActionID:   "kronk.models.preview",
		Kind:       pluginmeta.ActionKindRead,
		Title:      "Preview Kronk models",
		Capability: "models.preview",
		Subject:    ProviderKronk,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"provider_id": map[string]any{"type": "string"},
				"id":          map[string]any{"type": "string"},
				"name":        map[string]any{"type": "string"},
				"base_url":    map[string]any{"type": "string"},
				"api_key":     map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"id", "models_count", "models"}, map[string]string{
			"id":              "string",
			"name":            "string",
			"display_name":    "string",
			"type":            "string",
			"base_url":        "string",
			"doc_url":         "string",
			"categories":      "array",
			"category_counts": "object",
			"models_count":    "integer",
			"source":          "string",
			"etag":            "string",
			"models":          "array",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var req ProviderCreateRequest
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &req); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		req.Type = ProviderKronk
		catalog, err := server.discoverKronkCatalog(ctx, req)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: catalog}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.dify",
		ActionID:   "dify.provider.probe.run",
		Kind:       pluginmeta.ActionKindTest,
		Title:      "Test Dify provider",
		Capability: "provider.probe.run",
		Subject:    ProviderDify,
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"provider_id"},
			"properties": map[string]any{
				"provider_id": map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"resource_id", "model", "latency_ms", "response"}, map[string]string{
			"resource_id": "string",
			"model":       "string",
			"latency_ms":  "integer",
			"response":    "object",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload struct {
			ProviderID string `json:"provider_id"`
		}
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		provider, ok := server.store.GetProvider(payload.ProviderID)
		if !ok {
			return pluginmeta.ActionResult{}, NewHTTPError(http.StatusNotFound, "provider_not_found", "Provider not found")
		}
		// Dify providers are created through the admin API without a Provider
		// Resource, so this probes the app key directly instead of going
		// through the resource batch. GetProvider, not a listing: list results
		// blank secrets, and this call needs the stored app key.
		adapter, supported := resolveTypedAdapter[DifyAdapter](server.adapterRegistry, ProviderDify)
		if !supported {
			return pluginmeta.ActionResult{}, NewHTTPError(http.StatusInternalServerError, "provider_adapter_missing", "Dify adapter is unavailable")
		}
		probe, err := adapter.Probe(ctx, provider, ProviderResource{}, adapter.DefaultProbeRequest())
		if err != nil {
			_, _ = server.store.SetProviderHealth(provider.ID, false)
			return pluginmeta.ActionResult{}, err
		}
		if _, err := server.store.SetProviderHealth(provider.ID, true); err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: probe}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.dify",
		ActionID:   "dify.models.preview",
		Kind:       pluginmeta.ActionKindRead,
		Title:      "Preview Dify app model",
		Capability: "models.preview",
		Subject:    ProviderDify,
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"base_url"},
			"properties": map[string]any{
				"provider_id": map[string]any{"type": "string"},
				"id":          map[string]any{"type": "string"},
				"name":        map[string]any{"type": "string"},
				"base_url":    map[string]any{"type": "string"},
				"api_key":     map[string]any{"type": "string"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"id", "models_count", "models"}, map[string]string{
			"id":              "string",
			"name":            "string",
			"display_name":    "string",
			"type":            "string",
			"base_url":        "string",
			"doc_url":         "string",
			"categories":      "array",
			"category_counts": "object",
			"models_count":    "integer",
			"source":          "string",
			"etag":            "string",
			"models":          "array",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var req ProviderCreateRequest
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &req); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		req.Type = ProviderDify
		// The editor reloads models on open in edit mode, where the stored API
		// key is never echoed back to the form: a provider_id lets the stored
		// credentials fill the gaps, exactly like the custom catalog flow.
		if providerID := firstNonEmpty(strings.TrimSpace(req.ProviderID), strings.TrimSpace(req.ID)); providerID != "" {
			stored, ok := server.store.GetProvider(providerID)
			if !ok {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusNotFound, "provider_not_found", "Provider not found")
			}
			if stored.Type != ProviderDify {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "provider_type_invalid", "Provider is not a Dify provider")
			}
			if strings.TrimSpace(req.BaseURL) != "" && strings.TrimSpace(req.BaseURL) != stored.BaseURL {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "provider_base_url_override_forbidden", "Save the provider Base URL before loading models from a different destination")
			}
			if req.Name == "" {
				req.Name = stored.Name
			}
			if strings.TrimSpace(req.BaseURL) == "" {
				req.BaseURL = stored.BaseURL
			}
			if strings.TrimSpace(req.APIKey) == "" {
				req.APIKey = stored.APIKey
			}
			if req.Headers == nil {
				req.Headers = stored.Headers
				req.SensitiveHeaders = stored.SensitiveHeaders
			}
			if req.Options == nil {
				req.Options = stored.Options
			}
		}
		if strings.TrimSpace(req.BaseURL) == "" {
			return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "provider_base_url_required", "Base URL is required to load the Dify app")
		}
		if strings.TrimSpace(req.APIKey) == "" {
			return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "provider_api_key_required", "API key is required to load the Dify app")
		}
		adapter, supported := resolveTypedAdapter[DifyAdapter](server.adapterRegistry, ProviderDify)
		if !supported {
			return pluginmeta.ActionResult{}, NewHTTPError(http.StatusInternalServerError, "provider_adapter_missing", "Dify adapter is unavailable")
		}
		// One provider maps to one Dify app, so the "discovered" inventory is a
		// single model named after the provider; the parameters probe is what
		// actually validates the entered credentials.
		provider := Provider{Name: req.Name, Type: ProviderDify, BaseURL: req.BaseURL, APIKey: req.APIKey, Headers: req.Headers, SensitiveHeaders: req.SensitiveHeaders, Options: req.Options}
		if _, err := adapter.Probe(ctx, provider, ProviderResource{}, adapter.DefaultProbeRequest()); err != nil {
			return pluginmeta.ActionResult{}, err
		}
		modelName := sanitizeIdentifier(strings.TrimSpace(req.Name))
		if modelName == "" || modelName == "custom" {
			modelName = "dify-app"
		}
		catalog := customProviderCatalogFromModelsWithType([]ProviderCatalogModel{{ID: modelName, Name: modelName}}, req.ModelCategory, ProviderDify)
		catalog.ID = "dify"
		catalog.Name = "Dify"
		catalog.DisplayName = "Dify"
		catalog.Type = ProviderDify
		catalog.DocURL = "https://docs.dify.ai"
		catalog.Source = "dify-upstream"
		return pluginmeta.ActionResult{Data: catalog}, nil
	}))
	imageCapabilityAction := openAICodexImageCapabilityActionDescriptor()
	mustRegisterPluginAction(actions, imageCapabilityAction, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload struct {
			ResourceID string `json:"resource_id"`
			Enabled    bool   `json:"enabled"`
		}
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		profile, _ := providerImageCapabilityRouteProfileFromAction(imageCapabilityAction)
		result, err := server.configureCodexImageCapability(ctx, payload.ResourceID, payload.Enabled, profile)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: result}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.credentials.refresh",
		Kind:       pluginmeta.ActionKindMutate,
		Title:      "Refresh OpenAI Codex account credentials",
		Capability: "credentials.refresh",
		Subject:    ProviderOpenAICodex,
		Metadata: map[string]string{
			"provider_resource_type": ProviderResourceOpenAISubscription,
		},
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"resource_id"},
			"properties": map[string]any{
				"resource_id": map[string]any{"type": "string"},
				"force":       map[string]any{"type": "boolean"},
			},
		},
		OutputSchema: map[string]any{
			"type":     "object",
			"required": []string{"credential_summary"},
			"properties": map[string]any{
				"credential_summary": map[string]any{"type": "object"},
			},
		},
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload struct {
			ResourceID string `json:"resource_id"`
			Force      bool   `json:"force"`
		}
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		credentials, err := providerCredentialLoaderForType(server.store, ProviderOpenAICodex)(ctx, payload.ResourceID, payload.Force)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: map[string]any{"credential_summary": providerAccountCredentialSummary(credentials)}}, nil
	}))
	mustRegisterPluginAction(actions, pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-compatible",
		ActionID:   "openai_compatible.quota.read",
		Kind:       pluginmeta.ActionKindRead,
		Title:      "Read OpenCode Go quota",
		Capability: "quota.read",
		Subject:    ProviderOpenAICompatible,
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"resource_id"},
			"properties": map[string]any{
				"resource_id": map[string]any{"type": "string"},
				"refresh":     map[string]any{"type": "boolean"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"fetched_at"}, map[string]string{
			"used_percent":      "number",
			"remaining_percent": "number",
			"limit_reached":     "boolean",
			"windows":           "array",
			"fetched_at":        "integer",
		}),
	}, pluginmeta.ActionHandlerFunc(func(ctx context.Context, invocation pluginmeta.ActionInvocation) (pluginmeta.ActionResult, error) {
		var payload struct {
			ResourceID string `json:"resource_id"`
			Refresh    bool   `json:"refresh"`
		}
		if len(invocation.Payload) > 0 {
			if err := json.Unmarshal(invocation.Payload, &payload); err != nil {
				return pluginmeta.ActionResult{}, NewHTTPError(http.StatusBadRequest, "invalid_plugin_action_payload", "Plugin action payload is invalid")
			}
		}
		quota, err := server.queryOpenCodeGoQuotaCached(ctx, payload.ResourceID, payload.Refresh)
		if err != nil {
			return pluginmeta.ActionResult{}, err
		}
		return pluginmeta.ActionResult{Data: quota}, nil
	}))
}
func openAICodexImageCapabilityActionDescriptor() pluginmeta.ActionDescriptor {
	return pluginmeta.ActionDescriptor{
		PluginID:   "tokenhub.provider.openai-codex",
		ActionID:   "openai_codex.image_capability.configure",
		Kind:       pluginmeta.ActionKindMutate,
		Title:      "Configure OpenAI Codex image capability",
		Capability: "image.capability.configure",
		Subject:    ProviderOpenAICodex,
		Metadata: map[string]string{
			"display_name":                                                   "Codex Subscription ImageGen",
			"provider_resource_type":                                         ProviderResourceOpenAISubscription,
			"public_model":                                                   codexImageModelName,
			"upstream_model":                                                 codexImageUpstreamModel,
			"capability_option":                                              codexImageCapabilityOption,
			"capability_checked_at_option":                                   codexImageCapabilityCheckedAtOption,
			"capability_supported_value":                                     codexImageCapabilitySupported,
			"capability_unsupported_value":                                   codexImageCapabilityUnsupported,
			"route_backfill_option":                                          codexImageRouteBackfillOption,
			"route_backfill_value":                                           codexImageRouteBackfillCompleted,
			"route_error.provider.code":                                      "codex_image_provider_required",
			"route_error.provider.message":                                   "The Codex subscription image model must use an OpenAI Codex Provider",
			"route_error.upstream_model.code":                                "codex_image_upstream_model_invalid",
			"route_error.upstream_model.message":                             "The Codex subscription image route must use gpt-image-2 as its upstream model",
			"route_error.capability.code":                                    "codex_image_capability_required",
			"route_error.capability.message":                                 "Test image generation with an eligible Codex subscription account before activating this route",
			"enabled_required_error_code":                                    "codex_image_enabled_required",
			"enabled_required_error_message":                                 "The enabled field is required",
			"audit_action":                                                   "configure_codex_image",
			"operation_key_prefix":                                           "codex-image-capability",
			"probe_request.prompt":                                           "A small solid blue square centered on a white background.",
			"probe_request.background":                                       "auto",
			"probe_request.quality":                                          "low",
			"probe_request.size":                                             "1024x1024",
			"probe_error.timeout.code":                                       "codex_upstream_timeout",
			"probe_error.timeout.message":                                    "Codex image capability test timed out",
			"runtime_error.unsupported.code":                                 "codex_image_forbidden",
			"request_alias.model":                                            openAIImageModelName,
			"request_alias.header":                                           "x-codex-image-turn-id",
			"request_alias.originator_prefix":                                "codex",
			"request_alias.response_format":                                  "b64_json",
			"request.default_model":                                          "true",
			"request.supports_mask":                                          "false",
			"request.size_policy":                                            imageRequestSizePolicyGPTImage2,
			"request.allowed_qualities":                                      strings.Join(defaultImageRequestQualities(), ","),
			"request.allowed_response_formats":                               strings.Join(defaultImageResponseFormats(), ","),
			"request.max_output_images":                                      strconv.Itoa(currentImageOutputLimit),
			"probe_error_message.codex_image_forbidden":                      "This Codex subscription account is not allowed to use image generation",
			"probe_error_message.codex_quota_exhausted":                      "Codex image capability test is temporarily unavailable",
			"probe_error_message.codex_rate_limited":                         "Codex image capability test is temporarily unavailable",
			"probe_error_message.codex_upstream_timeout":                     "Codex image capability test timed out",
			"probe_error_message.codex_upstream_unavailable":                 "Codex image capability test is temporarily unavailable",
			"probe_error_message.provider_resource_reauthorization_required": "OpenAI/Codex account session has ended. Reauthorize the account.",
			"error_message.codex_image_forbidden":                            "所选 Codex 账号不支持生图，无法创建图片。可更换账号后重试。",
			"error_message.codex_image_request_failed":                       "Codex 生图上游暂时不可用，请稍后重试；本次结果不会标记为不支持。",
			"error_message.codex_image_response_failed":                      "Codex 生图上游暂时不可用，请稍后重试；本次结果不会标记为不支持。",
			"error_message.codex_quota_exhausted":                            "Codex 生图测试被限流，请稍后重试；本次结果不会标记为不支持。",
			"error_message.codex_rate_limited":                               "Codex 生图测试被限流，请稍后重试；本次结果不会标记为不支持。",
			"error_message.codex_upstream_timeout":                           "Codex 生图上游暂时不可用，请稍后重试；本次结果不会标记为不支持。",
			"error_message.codex_upstream_unavailable":                       "Codex 生图上游暂时不可用，请稍后重试；本次结果不会标记为不支持。",
			"error_message.image_result_invalid":                             "Codex 生图上游暂时不可用，请稍后重试；本次结果不会标记为不支持。",
			"error_message.image_result_missing":                             "Codex 生图上游暂时不可用，请稍后重试；本次结果不会标记为不支持。",
			"error_message.provider_resource_reauthorization_required":       "账号会话已失效，请重新进行账号授权。",
		},
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"resource_id", "enabled"},
			"properties": map[string]any{
				"resource_id": map[string]any{"type": "string"},
				"enabled":     map[string]any{"type": "boolean"},
			},
		},
		OutputSchema: actionObjectSchema([]string{"enabled", "tested", "resource_id"}, map[string]string{
			"enabled":     "boolean",
			"tested":      "boolean",
			"capability":  "string",
			"resource_id": "string",
			"route_id":    "string",
		}),
	}
}

func mustRegisterPluginAction(actions builtinActionRegistrar, descriptor pluginmeta.ActionDescriptor, handler pluginmeta.ActionHandler) {
	if err := actions.Register(descriptor, handler); err != nil {
		panic(err)
	}
}

func actionObjectSchema(required []string, properties map[string]string) map[string]any {
	schemaProperties := map[string]any{}
	for name, valueType := range properties {
		schemaProperties[name] = map[string]any{"type": valueType}
	}
	schema := map[string]any{
		"type":       "object",
		"properties": schemaProperties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}
