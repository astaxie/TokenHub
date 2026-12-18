package server

import (
	"log"
	"strings"
)

const inferredRerankKey = "inferred_rerank_from_chat"

// Reconcile only retrieval aliases and the historical inference that stored
// speech-synthesis or reranker upstreams as chat. Preserve routing, pricing,
// credentials and unrelated model configuration.
func reconcileLegacyRetrievalInventory(store Store) {
	providerModalities := map[string]string{}
	providerOverrides := map[string]bool{}
	for _, model := range store.ListProviderModels() {
		modality := strings.ToLower(strings.TrimSpace(model.Modality))
		next := modality
		inferred := normalizeModelModality(model.UpstreamModel)
		explicit := model.Metadata[providerModelModalityOverrideKey] == "true"
		if !explicit && (modality == "reranker" || modality == "reranking" || ((modality == "chat" || modality == "") && inferred == "rerank")) {
			next = "rerank"
		} else if !explicit && (modality == "chat" || modality == "") && isSpeechSynthesisModelName(strings.ToLower(strings.TrimSpace(model.UpstreamModel))) {
			next = "audio"
		}
		key := providerModelRouteKey(model.ProviderID, model.UpstreamModel, "")
		providerModalities[key] = next
		providerOverrides[key] = explicit
		if next != modality {
			model.Modality = next
			if _, err := store.UpdateProviderModel(model.ID, model); err != nil {
				log.Printf("[tokenhub] retrieval inventory reconciliation failed: %v", err)
			}
		}
	}
	// A public alias is safe to correct only when all of its configured upstreams
	// are recognizable rerankers. Mixed-purpose aliases remain administrator-owned.
	routes := store.ListRoutes()
	for _, model := range store.ListModels() {
		inferredRerank := model.Modality == "rerank" && model.Metadata[inferredRerankKey] == "true"
		if model.Modality != "chat" && model.Modality != "reranker" && !inferredRerank {
			continue
		}
		matched, onlyRerank, onlyExplicitChat := false, true, true
		for _, route := range routes {
			if route.ModelName != model.Name {
				continue
			}
			matched = true
			key := providerModelRouteKey(route.ProviderID, route.ProviderModel, "")
			effective := providerModalities[key]
			if effective == "" {
				effective = normalizeModelModality(route.ProviderModel)
			}
			if providerOverrides[key] || canonicalProviderModality(effective) != "rerank" || normalizeModelModality(route.ProviderModel) != "rerank" {
				onlyRerank = false
			}
			if !providerOverrides[key] || effective != "chat" {
				onlyExplicitChat = false
			}
		}
		if model.Modality == "reranker" {
			model.Modality = "rerank"
		} else if model.Modality == "chat" && matched && onlyRerank {
			// Only this migration may undo its own automatic promotion on a later startup.
			if model.Metadata == nil {
				model.Metadata = map[string]string{}
			}
			model.Metadata[inferredRerankKey] = "true"
			model.Modality = "rerank"
		} else if inferredRerank && matched && onlyExplicitChat {
			delete(model.Metadata, inferredRerankKey)
			model.Modality = "chat"
		} else {
			continue
		}
		if _, err := store.UpdateModel(model.Name, model); err != nil {
			log.Printf("[tokenhub] retrieval model reconciliation failed: %v", err)
		}
	}
}

func usesCompatibleRetrievalProtocol(kind string) bool {
	switch kind {
	case ProviderOpenAICompatible, "qwen", "local", "deepseek", ProviderOpenAI:
		return true
	}
	return false
}

func retrievalTokenQuantityUnknown(usage Usage) bool {
	evidence := usage.RetrievalEvidence
	return evidence != nil && (evidence.Unit != "token" || evidence.Quantity == nil || evidence.Source == "invalid") && meteredTokens(usage) == 0
}

func retrievalAttemptQuotaTokens(call CallContext, usage Usage) int64 {
	if retrievalTokenQuantityUnknown(usage) {
		return call.ReservedTokens
	}
	return meteredTokens(usage)
}

func canonicalProviderModality(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "reranker", "reranking":
		return "rerank"
	case "embeddings":
		return "embedding"
	default:
		return value
	}
}

func importedRetrievalModality(declared, id string) string {
	modality := canonicalProviderModality(declared)
	inferred := normalizeModelModality(id)
	if modality == "" || (modality == "chat" && inferred == "rerank") {
		return inferred
	}
	return modality
}
