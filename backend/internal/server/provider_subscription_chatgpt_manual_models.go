package server

import (
	"regexp"
	"slices"
	"strings"
)

const chatGPTAccountManualModelsOption = "chatgpt_manual_model_ids"

var chatGPTManualModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

func chatGPTAccountManualModels(resource *ProviderResource) []string {
	if resource == nil || resource.ResourceType != ProviderResourceChatGPTSubscription {
		return nil
	}
	configured := resource.Options[chatGPTAccountManualModelsOption]
	if configured == "" {
		return nil
	}
	models := uniqueStrings(strings.Split(configured, ","))
	return slices.DeleteFunc(models, func(id string) bool { return !chatGPTManualModelID.MatchString(id) })
}

func chatGPTAccountHasManualModel(resource *ProviderResource, modelID string) bool {
	return slices.Contains(chatGPTAccountManualModels(resource), modelID)
}

func (s *Server) withChatGPTAccountManualModels(resourceID string, catalog ProviderCatalogEntry) ProviderCatalogEntry {
	if catalog.Type != ProviderChatGPTSubscription {
		return catalog
	}
	resource, ok := s.providerResourceByID(resourceID)
	if !ok {
		return catalog
	}
	configured := chatGPTAccountManualModels(&resource)
	if len(configured) == 0 {
		return catalog
	}
	seen := make(map[string]bool, len(catalog.Models))
	for _, model := range catalog.Models {
		seen[model.ID] = true
	}
	for _, id := range configured {
		if seen[id] {
			continue
		}
		catalog.Models = append(catalog.Models, ProviderCatalogModel{
			ID: id, Name: id, Type: "chat", Category: "openai",
			// Match the ChatGPT adapter baseline without inferring model-specific limits.
			OutputModalities:    []string{"text"},
			Capabilities:        []string{"chat", "streaming", "tools"},
			SupportedParameters: []string{"reasoning_effort", "reasoning", "tools", "tool_choice", "parallel_tool_calls", "response_format", "text", "include"},
			Metadata:            map[string]string{"source": "chatgpt-api-manual", "supported_endpoints": "/responses"},
		})
	}
	catalog.ModelsCount = len(catalog.Models)
	catalog.Categories, catalog.CategoryCounts = catalogCategorySummary(catalog.Models)
	return catalog
}
