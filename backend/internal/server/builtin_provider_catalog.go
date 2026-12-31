package server

import "strings"

func builtinProviderCatalog(includeModels bool) []ProviderCatalogEntry {
	entries := builtinProviderPluginCatalogSeedEntries()
	if !providerCatalogHasEntry(entries, "custom") {
		entries = append(entries, customProviderCatalogEntry())
	}
	sortCatalogEntries(entries)
	if includeModels {
		return entries
	}
	return cloneCatalogEntries(entries, false)
}

func builtinProviderCatalogRequiredProviderIDs() []string {
	return []string{"openai", "anthropic", "google"}
}

func builtinProviderCatalogNormalizeBaseURL(id string, raw string) string {
	if raw == "" {
		return raw
	}
	normalizedID := strings.ToLower(strings.TrimSpace(id))
	normalizedRaw := strings.ToLower(raw)
	if normalizedID == "dmxapi" || normalizedRaw == "https://www.dmxapi.cn" || normalizedRaw == "https://api.dmxapi.cn" {
		return raw + "/v1"
	}
	if normalizedID == "302ai" || strings.Contains(normalizedRaw, "api.highwayapi.ai/openai") {
		if strings.HasSuffix(normalizedRaw, "/openai") {
			return raw + "/v1"
		}
	}
	return raw
}

// The minimal built-in catalog omits discontinued offers. Keep their publication
// policy when the bundled catalog is absent, including for manually entered IDs.
func applyBuiltinCatalogRetirements(index catalogAdvisoryIndex) {
	models := index["deepseek"]
	if models == nil {
		models = map[string]map[string]string{}
		index["deepseek"] = models
	}
	for _, id := range []string{"deepseek-chat", "deepseek-reasoner"} {
		if models[id]["lifecycle_status"] == "" {
			models[id] = map[string]string{"lifecycle_status": "retired", "shutdown_date": "2026-07-24", "replacement_model": "deepseek-flash", "lifecycle_source": "https://api-docs.deepseek.com/updates/"}
		}
	}
}

// Only the current models and the two documented Flash redirects accept Responses.
func deepSeekNativeModelIDs() []string {
	return []string{"deepseek-flash", "deepseek-v4-flash", "deepseek-v4-flash-vision-exp", "deepseek-v4-pro"}
}

const deepSeekBuiltinSource = "https://api-docs.deepseek.com/quick_start/pricing/"

func deepSeekBuiltinCatalogEntry() ProviderCatalogEntry {
	entry := builtinCatalogEntry(
		"deepseek",
		"DeepSeek",
		"deepseek",
		"https://api.deepseek.com",
		"https://api-docs.deepseek.com",
		deepSeekNativeModelIDs(),
	)
	for index := range entry.Models {
		model := &entry.Models[index]
		model.ContextWindow = 1000000
		model.MaxOutputTokens = 393216
		model.InputModalities = []string{"text"}
		model.OutputModalities = []string{"text"}
		model.Capabilities = []string{"chat", "reasoning", "tools", "structured_outputs", "temperature"}
		model.SupportedParameters = []string{"tools", "tool_choice", "response_format", "reasoning", "reasoning_effort", "max_tokens", "max_output_tokens", "logprobs", "top_logprobs", "thinking", "text", "temperature", "top_p"}
		model.Metadata = map[string]string{
			"source": "builtin", "upstream_source": deepSeekBuiltinSource,
			"catalog_reviewed_at": "2026-12-20", "verified_at": "2026-12-20",
			"request_parameter_profile": jevDeepSeekProfile,
			"endpoints":                 "responses,chat/completions,anthropic",
			"reasoning_effort_options":  "none,low,high,max", "reasoning_default": "true",
			"reasoning_effort_aliases": `{"minimal":"low","medium":"high","xhigh":"high","ultra":"max"}`,
			"pricing_status":           "unverified", "pricing_note": "Configure current peak/off-peak prices and the holiday calendar before publishing.",
			"features":           "function-calling,structured-outputs,reasoning,apply-patch,web-search",
			"top_logprobs_range": "0,20", "responses_stateful": "false",
			"prompt_cache_mode": "automatic", "custom_tool_names": "apply_patch",
			"temperature_note": "temperature has no effect in thinking mode.",
			"top_p_note":       "Only effective in thinking mode (0.95-1.0); lower values clamp to 0.95. Non-thinking mode fixes it at 1.0.",
		}
		if model.ID == "deepseek-v4-pro" {
			model.DisplayName = "DeepSeek V4 Pro 0813"
			model.Metadata["model_version"] = "DeepSeek-V4-Pro-0813"
			model.Metadata["top_p_note"] = "In thinking mode top_p is fixed at 0.95 with tools enabled and 1.0 otherwise. In non-thinking mode it uses the supplied value (default 1.0)."
		} else {
			model.DisplayName = "DeepSeek V4.1 Flash"
			model.Metadata["model_version"] = "DeepSeek-V4.1-Flash-1214"
			if model.ID == "deepseek-v4-flash-vision-exp" {
				model.DisplayName = "DeepSeek V4.1 Flash (legacy vision alias)"
			}
			model.InputModalities = append(model.InputModalities, "image")
			model.Capabilities = append(model.Capabilities, "vision")
			model.SupportedParameters = append(model.SupportedParameters, "image_input")
			if model.ID != "deepseek-flash" {
				model.Metadata["lifecycle_status"] = "redirected"
				model.Metadata["replacement_model"] = "deepseek-flash"
			}
		}
		*model = catalogModelWithProvenance(*model, entry.ID)
	}
	return entry
}

func builtinCatalogEntry(id string, name string, providerType string, baseURL string, docURL string, modelIDs []string) ProviderCatalogEntry {
	models := make([]ProviderCatalogModel, 0, len(modelIDs))
	for _, modelID := range modelIDs {
		models = append(models, ProviderCatalogModel{
			ID:            modelID,
			Name:          modelID,
			DisplayName:   modelID,
			CanonicalName: modelID,
			Category:      inferModelCategory(modelID, modelID),
			Family:        inferModelFamily(modelID),
			Type:          "chat",
			Capabilities:  []string{"chat"},
			Metadata:      map[string]string{"source": "builtin"},
		})
	}
	categories, categoryCounts := catalogCategorySummary(models)
	return ProviderCatalogEntry{
		ID:             id,
		Name:           name,
		DisplayName:    name,
		Type:           providerType,
		BaseURL:        baseURL,
		DocURL:         docURL,
		Categories:     categories,
		CategoryCounts: categoryCounts,
		ModelsCount:    len(models),
		Source:         "builtin",
		Models:         models,
	}
}
