package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Keep the revision in memory only. Use the stored credential values so a
// replacement is detectable even when the new plaintext key is identical.
type openCodeGoQuotaRevision struct {
	providerID, targetID, baseURL, catalog, providerKey, resourceKey, credentialBlob string
	providerCreated, resourceCreated                                                 time.Time
}

type openCodeGoQuotaTarget struct {
	revision    openCodeGoQuotaRevision
	resourceID  string
	credentials ProviderResourceCredentials
	observation ProviderResourceObservation
}

// Read the endpoint and credential from the same locked configuration. On
// completion, compare it again before reading a fallback or saving a result.
func (s *GormStore) withOpenCodeGoQuotaTarget(ctx context.Context, id string, expected *openCodeGoQuotaRevision, quota *OpenCodeGoQuota) (openCodeGoQuotaTarget, error) {
	var target openCodeGoQuotaTarget
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var resource ProviderResource
		err := tx.First(&resource, "id = ?", id).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		providerID := id
		if err == nil {
			providerID = resource.ProviderID
		}
		lock := clause.Locking{Strength: "UPDATE"}
		var provider Provider
		if err := tx.Clauses(lock).First(&provider, "id = ?", providerID).Error; err != nil {
			return notFound(err, "provider_not_found", "Provider not found")
		}
		revision := openCodeGoQuotaRevision{providerID: provider.ID, targetID: id, providerCreated: provider.CreatedAt}
		effective := provider
		if resource.ID != "" {
			if err := tx.Clauses(lock).First(&resource, "id = ? AND provider_id = ?", id, provider.ID).Error; err != nil {
				return notFound(err, "provider_resource_not_found", "Provider resource not found")
			}
			if !isOpenCodeGoQuotaResource(provider, resource) {
				return openCodeGoQuotaUnsupported()
			}
			effective = effectiveProviderResourceConfig(provider, &resource)
			target.resourceID = resource.ID
			target.credentials = s.providerResourceCredentialsForRuntimeForProvider(provider.Type, resource)
			revision.resourceCreated, revision.resourceKey, revision.credentialBlob = resource.CreatedAt, resource.APIKey, resource.CredentialBlob
		} else if !isOpenCodeGoProvider(provider) {
			return openCodeGoQuotaUnsupported()
		}
		if strings.TrimSpace(target.credentials.AccessToken) == "" {
			revision.providerKey = provider.APIKey
			target.credentials.AccessToken = s.decryptSecret(provider.APIKey)
		}
		revision.baseURL, revision.catalog = effective.BaseURL, effective.Options["catalog_id"]
		target.revision = revision
		if expected != nil && revision != *expected {
			return NewHTTPError(http.StatusConflict, "provider_resource_changed", "OpenCode Go quota credentials changed during the request")
		}
		if quota != nil {
			return saveOpenCodeGoQuota(tx, id, *quota)
		}
		if err := tx.First(&target.observation, "resource_id = ?", id).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		return nil
	})
	return target, err
}

func saveOpenCodeGoQuota(tx *gorm.DB, id string, quota OpenCodeGoQuota) error {
	encoded, err := json.Marshal(quota)
	if err != nil {
		return err
	}
	return saveProviderResourceQuota(tx, id, ProviderOpenAICompatible, string(encoded), time.Unix(quota.FetchedAt, 0).UTC())
}

func (s *GormStore) saveProviderWithQuotaInvalidation(before, provider Provider) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		// Other instances can update the provider between reading and saving it.
		// Compare with the row being replaced, not the caller's earlier read.
		var current Provider
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "id = ?", provider.ID).Error; err != nil {
			return notFound(err, "provider_not_found", "Provider not found")
		}
		if (before.Type == ProviderOpenAICompatible || current.Type == ProviderOpenAICompatible || provider.Type == ProviderOpenAICompatible) &&
			openCodeGoProviderConfigChanged(before, current) {
			return NewHTTPError(http.StatusConflict, "provider_resource_changed", "Provider configuration changed during the update")
		}
		if err := tx.Save(&provider).Error; err != nil {
			return err
		}
		if (current.Type == ProviderOpenAICompatible || provider.Type == ProviderOpenAICompatible) && openCodeGoProviderConfigChanged(current, provider) {
			ids := tx.Model(&ProviderResource{}).Select("id").Where("provider_id = ?", provider.ID)
			return tx.Model(&ProviderResourceObservation{}).Where("resource_id = ? OR resource_id IN (?)", provider.ID, ids).
				Updates(map[string]any{"quota_snapshot": "", "quota_fetched_at": nil}).Error
		}
		return nil
	})
}

func openCodeGoProviderConfigChanged(before, after Provider) bool {
	return before.APIKey != after.APIKey || before.Type != after.Type || before.BaseURL != after.BaseURL || before.Options["catalog_id"] != after.Options["catalog_id"] || !before.CreatedAt.Equal(after.CreatedAt)
}

func clearProviderQuotaSnapshots(tx *gorm.DB, ids []string) error {
	return tx.Model(&ProviderResourceObservation{}).Where("resource_id IN ?", ids).
		Updates(map[string]any{"quota_snapshot": "", "quota_fetched_at": nil}).Error
}
