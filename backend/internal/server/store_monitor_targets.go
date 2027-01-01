package server

import (
	"errors"
	"net/http"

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
// row still matches the observed snapshot: same updated_at, still managed by
// TokenHub and still pointing at the same target. A monitor an administrator
// saved after the snapshot is left alone. It reports whether a row was deleted.
func (s *GormStore) DeleteAutoMonitorIfUnchanged(observed AdminResource) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	deleted := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		current, err := lockAdminResourceForMutation(tx, "monitors", observed.ID)
		if err != nil {
			return err
		}
		if !current.UpdatedAt.Equal(observed.UpdatedAt) ||
			stringField(current.Fields, "managed_by") != "tokenhub_auto" ||
			stringField(current.Fields, "auto_key") != stringField(observed.Fields, "auto_key") {
			return nil
		}
		if err := tx.Delete(&current).Error; err != nil {
			return err
		}
		deleted = true
		return nil
	})
	var httpErr *HTTPError
	if errors.As(err, &httpErr) && httpErr.Status == http.StatusNotFound {
		return false, nil
	}
	return deleted, err
}
