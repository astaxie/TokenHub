package server

import (
	"maps"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
)

func globalQuotaTarget(resource AdminResource) bool {
	scope := strings.ToLower(strings.TrimSpace(firstStringField(resource.Fields, "scope", "scope_type")))
	id := strings.TrimSpace(stringField(resource.Fields, "scope_id"))
	return (scope == "global" || scope == "organization" || scope == "") && quotaPolicyApplies(scope, id, Project{}, APIKey{})
}

func (s *Server) validateQuotaKeySync(user AdminUser, kind string, resource AdminResource) error {
	projectID := strings.TrimSpace(stringField(resource.Fields, "scope_id"))
	global := globalQuotaTarget(resource) && firstStringField(resource.Fields, "scope", "scope_type") != ""
	if kind != "quota-policies" || resource.Status != StatusActive || (!global && (projectID == "" || projectScopedResourceProjectID(resource) != projectID)) {
		return NewHTTPError(http.StatusBadRequest, "invalid_quota_sync", "Key synchronization requires an active global or project quota policy")
	}
	if global {
		if !isPlatformAdminRole(user.Role) {
			return NewHTTPError(403, "quota_forbidden", "Only platform administrators can synchronize global quotas")
		}
		return nil
	}
	project, ok := s.store.GetProject(projectID)
	if !ok {
		return NewHTTPError(http.StatusNotFound, "project_not_found", "Project not found")
	}
	if !canAdmin(user.Role, "api_key", http.MethodPatch) || !s.canManageProject(user, project) {
		return NewHTTPError(http.StatusForbidden, "quota_forbidden", "Project key management permission required")
	}
	return nil
}

// Clear only the overrides corresponding to edited policy dimensions. Future
// changes are resolved by admission against the live policy, including removals.
func keyQuotaUpdates(before, after AdminResource) map[string]any {
	updates := map[string]any{}
	previous := before.Fields
	if before.Status != StatusActive {
		previous = nil
	}
	for _, field := range quotaIntegerFields {
		if _, specified := after.Fields[field]; !specified || int64Field(previous, field) == int64Field(after.Fields, field) {
			continue
		}
		updates["limit_"+field] = 0
		if field == "rate_limit_rpm" || field == "token_limit_tpm" {
			updates[field] = nil
		}
	}
	for _, field := range quotaCostFields {
		if _, specified := after.Fields[field]; specified && !quotaCostEqual(previous[field], after.Fields[field]) {
			updates["limit_"+field] = 0
		}
	}
	return updates
}

func (s *GormStore) saveQuotaPolicyLocked(id string, patch AdminResource) (AdminResource, error) {
	global := globalQuotaTarget(patch) && firstStringField(patch.Fields, "scope", "scope_type") != ""
	projectID := projectScopedResourceProjectID(patch)
	if (patch.SyncExistingKeys || patch.ProjectQuotaEdit) && !global && projectID == "" {
		return AdminResource{}, NewHTTPError(400, "invalid_quota_sync", "Missing quota target")
	}
	var saved AdminResource
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var before AdminResource
		var err error
		if id != "" {
			before, err = lockAdminResourceForMutation(tx, "quota-policies", id)
			if err != nil {
				return err
			}
			// SQLite can store equal instants with different offsets. Compare
			// the loaded revision while holding the same lock as synchronized edits.
			if !patch.UpdatedAt.IsZero() && !before.UpdatedAt.Equal(patch.UpdatedAt) {
				return quotaPolicyChanged()
			}
			if !patch.SyncExistingKeys && !patch.ProjectQuotaEdit {
				saved = mergedAdminResource(before, patch)
				return tx.Save(&saved).Error
			}
			// Older project defaults can have no scope. Only the linked project
			// may adopt one through an opt-out edit, checked under its lock below.
			legacyDefault := patch.ProjectQuotaEdit && !patch.SyncExistingKeys && firstStringField(before.Fields, "scope", "scope_type", "scope_id") == ""
			if !legacyDefault && (globalQuotaTarget(before) != global || projectScopedResourceProjectID(before) != projectID) {
				return NewHTTPError(409, "quota_scope_changed", "Quota policy belongs to another scope")
			}
		}
		// Admission locks the key before the project. Acquire the same locks in
		// sorted order, matching the bulk quota reset path across gateway instances.
		keys := tx.Model(&APIKey{}).Where("status <> ?", StatusRevoked)
		if !global {
			keys = keys.Where("project_id = ?", projectID)
		}
		if patch.SyncExistingKeys && s.dbDriver == "postgres" {
			ids := keys.Session(&gorm.Session{}).Select("id")
			if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('tokenhub:api_key:' || id, 0)) FROM (?) AS targets ORDER BY id COLLATE "C"`, ids).Error; err != nil {
				return err
			}
		}
		var project Project
		if !global {
			if err := s.lockScopeForUpdate(tx, "project", projectID); err != nil {
				return err
			}
			project, err = lockProjectForTeamMutation(tx, projectID)
			if err != nil {
				return err
			}
		}
		// The policy revision alone cannot detect a project relink. Repeat the
		// workspace selection under the project lock, including first-time saves.
		if patch.ProjectQuotaEdit && (id == "" || project.DefaultQuotaRef != id) {
			var policies []AdminResource
			if err := tx.Where("kind = ?", "quota-policies").Order("created_at asc").Find(&policies).Error; err != nil {
				return err
			}
			if selectProjectQuota(project, policies).ID != id {
				return quotaPolicyChanged()
			}
		}
		if id == "" {
			saved, err = createResourceInDB(tx, "quota-policies", patch, false)
			if err != nil {
				return err
			}
		} else {
			patch.Fields = mergeQuotaFields(before.Fields, patch.Fields)
			saved = mergedAdminResource(before, patch)
			saved.SyncExistingKeys = patch.SyncExistingKeys
			saved.UpdatedAt = time.Now().UTC()
			if err := tx.Save(&saved).Error; err != nil {
				return err
			}
		}
		if !global && project.DefaultQuotaRef != saved.ID {
			if err := tx.Model(&Project{}).Where("id = ?", projectID).Update("default_quota_ref", saved.ID).Error; err != nil {
				return err
			}
		}
		if !patch.SyncExistingKeys {
			return nil
		}
		updates := keyQuotaUpdates(before, saved)
		if len(updates) == 0 {
			return nil
		}
		return keys.Updates(updates).Error
	})
	return saved, err
}

func mergeQuotaFields(current, patch map[string]any) map[string]any {
	fields := cloneAdminResourceFields(current)
	maps.Copy(fields, patch)
	return fields
}
