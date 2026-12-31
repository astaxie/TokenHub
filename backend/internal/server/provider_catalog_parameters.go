package server

import (
	"encoding/json"
	"slices"
	"strings"
)

// A declared effort control is also accepted by the gateway's Chat contract.
// Preserve explicit capability checks when no effort control is declared.
func catalogReasoningParameters(parameters []string, modality string, metadata map[string]string) []string {
	if len(parameters) > 0 && modality == "chat" && strings.TrimSpace(metadata["reasoning_effort_options"]) != "" && !slices.Contains(parameters, "reasoning_effort") {
		parameters = append(append([]string(nil), parameters...), "reasoning_effort")
	}
	return parameters
}

func catalogReasoningEffortFits(model ProviderModel, effort *string) bool {
	value := normalizedReasoningEffort(effort)
	options := strings.TrimSpace(model.Metadata["reasoning_effort_options"])
	if value == nil || options == "" {
		return true
	}
	canonical := *value
	var aliases map[string]string
	if json.Unmarshal([]byte(model.Metadata["reasoning_effort_aliases"]), &aliases) == nil {
		if alias := aliases[canonical]; alias != "" {
			canonical = alias
		}
	}
	return slices.ContainsFunc(strings.Split(options, ","), func(option string) bool { return strings.TrimSpace(option) == canonical })
}

// Advertised endpoints declare their baseline budget fields independently of
// other explicit budget parameters. Keep wire names unchanged when forwarding.
func catalogBudgetParameters(parameters []string, endpoints string) []string {
	for _, endpoint := range strings.Split(endpoints, ",") {
		var budget string
		switch strings.TrimPrefix(strings.TrimSpace(endpoint), "/v1/") {
		case "chat/completions":
			budget = "max_tokens"
		case "responses":
			budget = "max_output_tokens"
		}
		if budget != "" && !slices.Contains(parameters, budget) {
			parameters = append(parameters, budget)
		}
	}
	return parameters
}

// Imported inventory can outlive a provider catalog switch. Keep provenance
// for display and retirement checks without imposing the old host's request
// and continuation contracts on the new host.
func scopedRequestMetadata(metadata map[string]string, targetCatalog string) map[string]string {
	source := strings.TrimSpace(metadata["provider_catalog_id"])
	// Old built-in snapshots predate catalog IDs. Recognize their explicit
	// source marker, never the model name alone.
	if source == "" && metadata["source"] == "builtin" {
		switch metadata["upstream_source"] {
		case "deepseek-api", deepSeekBuiltinSource:
			source = "deepseek"
		}
	}
	if source == "" || source == strings.TrimSpace(targetCatalog) || !unscopedCatalogInventory(ProviderModel{Metadata: metadata}) {
		return metadata
	}
	scoped := cloneStringMap(metadata)
	if scoped["request_parameter_profile"] == jevDeepSeekProfile {
		delete(scoped, "request_parameter_profile")
	}
	// Legacy templates already declared statelessness before they had a profile.
	delete(scoped, "responses_stateful")
	delete(scoped, "tool_choice_allowed")
	return scoped
}

func requestCatalogID(provider Provider) string {
	if provider.Type == "deepseek" && strings.TrimSpace(provider.BaseURL) != "" {
		// Routing has already applied the resource's URL override. Sharing
		// the adapter alone does not imply an official DeepSeek deployment.
		return providerOfferCatalogID(provider)
	}
	return firstNonEmpty(provider.Options["catalog_id"], provider.Type)
}

func scopedJevModel(model ProviderModel, provider Provider) ProviderModel {
	model.Metadata = scopedRequestMetadata(model.Metadata, requestCatalogID(provider))
	return model
}
