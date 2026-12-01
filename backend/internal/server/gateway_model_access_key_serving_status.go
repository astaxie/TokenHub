package server

import "gorm.io/gorm"

// Keep filtering and batch hydration aligned with the serving project and its
// live owner account, including locally managed accounts linked to a principal.
const gatewayModelAccessKeyServingProjectReadyExpression = `EXISTS (
	SELECT 1 FROM projects p
	JOIN gateway_projects gp ON gp.id = p.id
	WHERE p.id = api_keys.project_id AND p.status = 'active'
		AND (COALESCE(gp.owner_principal_id, '') = '' OR EXISTS (
			SELECT 1 FROM gateway_principals owner_principal
			JOIN gateway_managed_users owner_managed ON owner_managed.external_principal_id = owner_principal.external_principal_id
			JOIN admin_users owner_user ON owner_user.id = owner_managed.admin_user_id
			WHERE owner_principal.id = gp.owner_principal_id AND owner_principal.tenant_id = gp.tenant_id
				AND owner_principal.status = 'active' AND owner_principal.deleted_at IS NULL AND owner_user.status = 'active'
		))
)`

func gatewayModelAccessKeyServingReadiness(db *gorm.DB, keys []APIKey) (map[string]bool, error) {
	ids := make([]string, 0, len(keys))
	for _, key := range keys {
		ids = append(ids, key.ID)
	}
	var readyIDs []string
	if err := db.Model(&APIKey{}).Where("api_keys.id IN ?", ids).
		Where(gatewayModelAccessKeyServingProjectReadyExpression).Pluck("api_keys.id", &readyIDs).Error; err != nil {
		return nil, err
	}
	ready := make(map[string]bool, len(readyIDs))
	for _, id := range readyIDs {
		ready[id] = true
	}
	return ready, nil
}
