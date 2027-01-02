package server

import (
	"errors"
	"net/http"
	"strings"

	"gorm.io/gorm"
)

// MonitorTargets holds the providers, resources, models and routes that auto
// monitors are generated for.
type MonitorTargets struct {
	Providers []Provider
	Resources []ProviderResource
	Models    []Model
	Routes    []ModelRoute
}

// ListMonitorTargets reads every auto-monitor target in one snapshot and
// returns the first read error, so callers never mistake a failed read for a
// deleted target.
func (s *GormStore) ListMonitorTargets() (MonitorTargets, error) {
	var targets MonitorTargets
	err := s.withReadSnapshot(func(db *gorm.DB) error {
		if err := db.Select("id", "name").Order("priority asc").Find(&targets.Providers).Error; err != nil {
			return err
		}
		if err := db.Select("id", "provider_id", "name").Order("provider_id asc, priority asc, weight desc, created_at asc").Find(&targets.Resources).Error; err != nil {
			return err
		}
		if err := db.Select("name", "metadata").Order("name asc").Find(&targets.Models).Error; err != nil {
			return err
		}
		return db.Select("model_name", "status").Order("model_name asc, priority asc").Find(&targets.Routes).Error
	})
	if err != nil {
		return MonitorTargets{}, err
	}
	return targets, nil
}

// DeleteAutoMonitorIfUnchanged deletes an auto-managed monitor only while the
// row still matches the observed snapshot and its target is still gone. The
// DELETE statement itself checks the target, so a target that another instance
// committed after the snapshot keeps its monitor. It reports whether a row was
// deleted.
func (s *GormStore) DeleteAutoMonitorIfUnchanged(observed AdminResource) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	deleted := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		current, err := lockAdminResourceForMutation(tx, "monitors", observed.ID)
		if err != nil {
			return err
		}
		// Without live targets this only checks that the monitor is auto-managed
		// and that its key matches the target it runs against.
		if !current.UpdatedAt.Equal(observed.UpdatedAt) || !staleAutoMonitor(current, nil) {
			return nil
		}
		query, ok := s.whereMonitorTargetAbsent(tx, stringField(current.Fields, "auto_key"))
		if !ok {
			return nil
		}
		result := query.Where("kind = ? AND id = ?", "monitors", current.ID).Delete(&AdminResource{})
		deleted = result.Error == nil && result.RowsAffected > 0
		return result.Error
	})
	var httpErr *HTTPError
	if errors.As(err, &httpErr) && httpErr.Status == http.StatusNotFound {
		return false, nil
	}
	return deleted, err
}

// whereMonitorTargetAbsent adds indexed checks that the target of autoKey does
// not exist, with the same rules as autoMonitorLiveTargets. ok is false for an
// unknown kind of target.
func (s *GormStore) whereMonitorTargetAbsent(tx *gorm.DB, autoKey string) (query *gorm.DB, ok bool) {
	lookup := tx.Session(&gorm.Session{NewDB: true})
	kind, target, _ := strings.Cut(autoKey, ":")
	switch kind {
	case "provider":
		return tx.Where("NOT EXISTS (?)", lookup.Model(&Provider{}).Select("1").Where("id = ?", target)), true
	case "resource":
		return tx.Where("NOT EXISTS (?)", lookup.Model(&ProviderResource{}).Select("1").Where("id = ?", target)), true
	case "model":
		published := lookup.Model(&Model{}).Select("1").Where("name = ?", target).
			Where(s.modelMetadataSQL(modelDirectoryRoleKey)+" = ? OR "+s.modelMetadataSQL("source")+" NOT IN ?", modelDirectoryRoleExternal, referenceCatalogSources)
		return tx.Where("NOT EXISTS (?)", lookup.Model(&ModelRoute{}).Select("1").Where("model_name = ?", target)).
			Where("NOT EXISTS (?)", published), true
	}
	return tx, false
}

// modelMetadataSQL returns an expression for a key of models.metadata, or an
// empty string if it is missing. key must be a constant.
func (s *GormStore) modelMetadataSQL(key string) string {
	if s.dbDriver == "postgres" {
		return "COALESCE(CAST(NULLIF(BTRIM(CAST(metadata AS text)), '') AS jsonb) ->> '" + key + "', '')"
	}
	return "CASE WHEN json_valid(metadata) THEN COALESCE(json_extract(metadata, '$." + key + "'), '') ELSE '' END"
}
