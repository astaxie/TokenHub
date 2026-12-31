package server

import "gorm.io/gorm"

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
		if err := db.Select("name").Order("name asc").Find(&targets.Models).Error; err != nil {
			return err
		}
		return db.Select("model_name", "status").Order("model_name asc, priority asc").Find(&targets.Routes).Error
	})
	if err != nil {
		return MonitorTargets{}, err
	}
	return targets, nil
}
