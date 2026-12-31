package server

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Catalog annotations describe an upstream offer. They never change an existing
// route's status, an operator's configured costs, or another provider's offer.
func catalogModelMetadata(raw map[string]any) map[string]string {
	metadata := map[string]string{}
	for key, value := range catalogObjectField(raw, "metadata") {
		if text, ok := value.(string); ok && key != "source" && strings.TrimSpace(text) != "" {
			metadata[key] = text
		}
	}
	metadata["source"] = "local-provider-catalog"
	return metadata
}

func catalogModelWithProvenance(model ProviderCatalogModel, catalogID string) ProviderCatalogModel {
	model.Metadata = cloneStringMap(model.Metadata)
	if model.Metadata == nil {
		model.Metadata = map[string]string{}
	}
	if model.Metadata["provider_catalog_id"] == "" {
		model.Metadata["provider_catalog_id"] = catalogID
	}
	if model.Metadata["provider_model_id"] == "" {
		model.Metadata["provider_model_id"] = model.ID
	}
	return model
}

func unscopedCatalogInventory(model ProviderModel) bool {
	source := firstNonEmpty(model.Metadata["source"], model.Source)
	return source == providerCatalogLocalSource || source == providerCatalogUpstreamSource || source == "provider-catalog" || source == "tokenhub-standard-catalog" || source == "builtin" || strings.HasPrefix(source, "plugin:")
}

func catalogModelRetired(metadata map[string]string, now time.Time) bool {
	if metadata["lifecycle_status"] == "retired" {
		return true
	}
	if metadata["lifecycle_status"] != "deprecated" {
		return false
	}
	return catalogShutdownReached(metadata, now)
}

func catalogModelPublicationError(metadata map[string]string, now time.Time) error {
	if catalogModelRetired(metadata, now) {
		return NewHTTPError(http.StatusBadRequest, "provider_model_retired", "This upstream model has retired; choose a current model before publishing a new route")
	}
	if metadata["call_support"] == "unsupported" {
		return NewHTTPError(http.StatusBadRequest, "model_operation_unsupported", "This model is catalog-only; its endpoint or request contract is not supported by this gateway")
	}
	return nil
}

var catalogAdvisoryMetadataKeys = []string{
	"availability", "lifecycle_status", "shutdown_at", "replacement_model",
	"lifecycle_source", "verified_at", "call_support", "support_note",
	"shutdown_date", "redirect_date", "redirect_at", "new_user_restriction_date",
	"lifecycle_note", "regional_lifecycle_status", "regional_legacy_date", "regional_eol_date", "lifecycle_regions",
}

type catalogAdvisoryIndex map[string]map[string]map[string]string

func (s *Server) catalogAdvisories() (catalogAdvisoryIndex, error) {
	index := catalogAdvisoryIndex{}
	if s.providerCatalog == nil {
		applyBuiltinCatalogRetirements(index)
		return index, nil
	}
	entries, _, _, err := s.providerCatalog.loadStored(true)
	if err != nil {
		return nil, NewHTTPError(http.StatusServiceUnavailable, "provider_catalog_unavailable", "Provider catalog policy could not be loaded; retry before publishing a new route")
	}
	for _, entry := range entries {
		models := map[string]map[string]string{}
		for _, model := range entry.Models {
			models[model.ID] = model.Metadata
		}
		index[entry.ID] = models
	}
	applyBuiltinCatalogRetirements(index)
	return index, nil
}

// Manual providers may have no catalog ID. Infer the official offer only
// from a matching adapter and HTTPS origin, never from the model name.
func providerOfferCatalogID(provider Provider) string {
	id := strings.TrimSpace(provider.Options["catalog_id"])
	if id != "" || provider.Type != "deepseek" {
		return id
	}
	u, err := url.Parse(strings.TrimSpace(provider.BaseURL))
	if err == nil && u.Scheme == "https" && u.User == nil &&
		strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "api.deepseek.com") && (u.Port() == "" || u.Port() == "443") {
		return "deepseek"
	}
	return ""
}

// Use the same resource URL and option overrides as loadRouteCandidates,
// including the catalog explicitly selected on a resource, group membership
// and the provider-level fallback when no eligible resource remains.
func (s *Server) routePublicationCatalogIDs(provider Provider, route ModelRoute) []string {
	if route.ProviderResourceID != "" {
		if r, ok := s.store.GetProviderResource(route.ProviderResourceID); ok && r.ProviderID == provider.ID {
			provider = effectiveProviderResourceConfig(provider, &r)
		}
		return []string{providerOfferCatalogID(provider)}
	}
	group := strings.TrimSpace(route.ResourceGroup)
	var ids []string
	seen := map[string]bool{}
	include := func(target Provider) {
		id := providerOfferCatalogID(target)
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	required, eligible := providerRouteRequiresResource(provider), false
	now := time.Now()
	for _, r := range s.store.ListProviderResources() {
		if r.ProviderID != provider.ID {
			continue
		}
		required = required || s.store.IsProviderAccountResourceType(provider.Type, r.ResourceType)
		if r.Status != StatusActive || (group != "" && r.Group != group) {
			continue
		}
		// Active resources can recover from cooldown. Check every catalog
		// the group can reach, regardless of the current order or health.
		include(effectiveProviderResourceConfig(provider, &r))
		eligible = eligible || halfOpenEligible(r, now)
	}
	// Preserve explicit provider policy when a pool may fall back to its
	// provider. A pinned independent resource never uses this fallback.
	if len(ids) == 0 || !required && (!eligible || strings.TrimSpace(provider.Options["catalog_id"]) != "") {
		include(provider)
	}
	return ids
}

// Inventory precedes resource selection. A single active resource must
// satisfy both its catalog policy and the requested operation. Combining
// permission from one resource with protocol support from another would
// advertise a model that cannot be published on either.
func (s *Server) inventoryOffer(index catalogAdvisoryIndex, provider Provider, model ProviderModel, resources []ProviderResource, now time.Time) (ProviderModel, bool) {
	var first ProviderModel
	active := false
	for i := range resources {
		resource := &resources[i]
		if resource.Status != StatusActive {
			continue
		}
		target := effectiveProviderResourceConfig(provider, resource)
		offer := index.apply(target, model)
		if !active {
			first, active = offer, true
		}
		if catalogModelPublicationError(offer.Metadata, now) != nil || !retrievalTextInputSupported(offer) {
			continue
		}
		modality := canonicalProviderModality(offer.Modality)
		if modality == "audio" {
			if s.providerAudioSupport(target, offer.Metadata["endpoints"]) {
				return offer, true
			}
		} else if s.providerRetrievalSupport(target, modality) {
			return offer, true
		}
	}
	if active {
		return first, false
	}
	offer := index.apply(provider, model)
	return offer, catalogModelPublicationError(offer.Metadata, now) == nil && s.providerInventoryRetrievalSupport(provider, offer, resources)
}

func (index catalogAdvisoryIndex) apply(provider Provider, model ProviderModel) ProviderModel {
	return index.applyCatalog(providerOfferCatalogID(provider), model)
}

func (index catalogAdvisoryIndex) applyCatalog(catalogID string, model ProviderModel) ProviderModel {
	// Standard templates retain the source offer's provenance. Its retirement
	// notice does not govern an independently hosted catalog or deployment ID.
	sourceCatalogID := strings.TrimSpace(model.Metadata["provider_catalog_id"])
	sourceModelID := strings.TrimSpace(model.Metadata["provider_model_id"])
	current, matched := index[catalogID][model.UpstreamModel]
	foreign := sourceCatalogID != "" && (sourceCatalogID != catalogID || sourceModelID != "" && sourceModelID != model.UpstreamModel)
	legacy := sourceCatalogID == "" && unscopedCatalogInventory(model)
	if !matched && (foreign || legacy) {
		model.Metadata = cloneStringMap(model.Metadata)
		for _, key := range []string{"availability", "lifecycle_status", "shutdown_at", "shutdown_date", "redirect_date", "redirect_at", "replacement_model", "lifecycle_source", "lifecycle_note", "new_user_restriction_date", "regional_lifecycle_status", "regional_legacy_date", "regional_eol_date", "lifecycle_regions"} {
			delete(model.Metadata, key)
		}
	}
	if !matched {
		return model
	}
	model.Metadata = cloneStringMap(model.Metadata)
	if model.Metadata == nil {
		model.Metadata = map[string]string{}
	}
	for _, key := range catalogAdvisoryMetadataKeys {
		delete(model.Metadata, key)
		if value := current[key]; value != "" {
			model.Metadata[key] = value
		}
	}
	// A legacy zero without an explicit confirmation is still unknown. Add the
	// advisory to the response, without persisting it or changing live billing.
	if current["pricing_status"] == "unverified" && model.Metadata["pricing_status"] == "" && model.InputPriceUSDPer1M == 0 && model.OutputPriceUSDPer1M == 0 && model.Metadata["retrieval_pricing_confirmed"] != "true" {
		model.Metadata["pricing_status"] = "unverified"
	}
	return model
}

func (s *Server) validateCatalogModelPublication(provider Provider, route ModelRoute) error {
	index, err := s.catalogAdvisories()
	if err != nil {
		return err
	}
	// Custom routes can name an upstream before importing its inventory.
	// Start from the same unmodified inventory for each possible target.
	model := ProviderModel{UpstreamModel: route.ProviderModel}
	for _, stored := range s.store.ListProviderModels() {
		if stored.ProviderID == provider.ID && stored.UpstreamModel == route.ProviderModel {
			model = stored
			break
		}
	}
	now := time.Now()
	for _, catalogID := range s.routePublicationCatalogIDs(provider, route) {
		offer := index.applyCatalog(catalogID, model)
		if err := catalogModelPublicationError(offer.Metadata, now); err != nil {
			return err
		}
		if err := catalogModelCostConfigurationError(offer); err != nil {
			return err
		}
	}
	return nil
}

func catalogModelCostConfigurationError(model ProviderModel) error {
	unconfirmed := model.InputPriceUSDPer1M <= 0 && model.OutputPriceUSDPer1M <= 0 || model.Metadata["catalog_price_reference"] == "true"
	if model.Metadata["pricing_status"] == "unverified" && unconfirmed && model.Metadata["retrieval_pricing_confirmed"] != "true" {
		return NewHTTPError(http.StatusBadRequest, "provider_model_price_required", "Confirm and save upstream model costs before publishing a new route; an unverified catalog price is not free usage")
	}
	return nil
}
