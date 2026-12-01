package server

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

var errAsyncJobQuotaScopeAmbiguous = errors.New("async job user quota admission scope is ambiguous")

type asyncJobQuotaSnapshot struct {
	ID, RequestID, UserQuotaID, AttributedUserID, TenantExternalID string
	AdmittedAt                                                     *time.Time
	ReservedTokens                                                 int64
	UserQuotaEnabled, RedisBillingAdmitted                         bool
}

// backfillAsyncJobUserQuotaScopes runs before reporting attribution changes.
// Old raw reservations and admissions from the tenant-scoped lineage can both
// lack a snapshot; infer only from preserved admission evidence.
func backfillAsyncJobUserQuotaScopes(db *gorm.DB, table string) error {
	var jobs []asyncJobQuotaSnapshot
	if err := db.Table(table).
		Where("admitted_at IS NOT NULL AND user_quota_enabled = ? AND COALESCE(user_quota_id, '') = ''", true).
		Where("status IN ?", []string{responseJobStatusQueued, responseJobStatusRunning}).Find(&jobs).Error; err != nil {
		return err
	}
	for _, job := range jobs {
		bucketID, err := inferAsyncJobUserQuotaID(db, nil, job)
		if errors.Is(err, errAsyncJobQuotaScopeAmbiguous) && job.RedisBillingAdmitted {
			// Redis is connected after schema startup. Recovery can still prove
			// the scope from its request lease before changing any counters.
			continue
		}
		if err != nil {
			return err
		}
		if err := persistAsyncJobUserQuotaID(db, table, job.ID, bucketID); err != nil {
			return err
		}
	}
	return nil
}

func persistAsyncJobUserQuotaID(db *gorm.DB, table, id, bucketID string) error {
	return db.Table(table).Where("id = ? AND COALESCE(user_quota_id, '') = ''", id).
		Update("user_quota_id", bucketID).Error
}

func (s *GormStore) ensureAsyncJobUserQuotaScope(tx *gorm.DB, model any) error {
	var snapshot asyncJobQuotaSnapshot
	var table string
	var assign func(string)
	switch job := model.(type) {
	case *ResponseJob:
		snapshot = asyncJobQuotaSnapshot{
			ID: job.ID, RequestID: job.RequestID, UserQuotaID: job.UserQuotaID,
			AttributedUserID: job.AttributedUserID, TenantExternalID: job.TenantExternalID,
			AdmittedAt: job.AdmittedAt, ReservedTokens: job.ReservedTokens,
			UserQuotaEnabled: job.UserQuotaEnabled, RedisBillingAdmitted: job.RedisBillingAdmitted,
		}
		table, assign = "response_jobs", func(id string) { job.UserQuotaID = id }
	case *ImageJob:
		snapshot = asyncJobQuotaSnapshot{
			ID: job.ID, RequestID: job.RequestID, UserQuotaID: job.UserQuotaID,
			AttributedUserID: job.AttributedUserID, TenantExternalID: job.TenantExternalID,
			AdmittedAt: job.AdmittedAt, ReservedTokens: job.ReservedTokens,
			UserQuotaEnabled: job.UserQuotaEnabled, RedisBillingAdmitted: job.RedisBillingAdmitted,
		}
		table, assign = "image_jobs", func(id string) { job.UserQuotaID = id }
	default:
		return fmt.Errorf("unsupported async quota admission model %T", model)
	}
	if !snapshot.UserQuotaEnabled || snapshot.AdmittedAt == nil || strings.TrimSpace(snapshot.UserQuotaID) != "" {
		return nil
	}
	bucketID, err := inferAsyncJobUserQuotaID(tx, s.billingRedis, snapshot)
	if err != nil {
		return err
	}
	if err := persistAsyncJobUserQuotaID(tx, table, snapshot.ID, bucketID); err != nil {
		return err
	}
	assign(bucketID)
	return nil
}

func inferAsyncJobUserQuotaID(db *gorm.DB, billing *redisBillingCoordinator, job asyncJobQuotaSnapshot) (string, error) {
	ambiguous := fmt.Errorf("%w: job %s request %s", errAsyncJobQuotaScopeAmbiguous, job.ID, job.RequestID)
	userID := strings.TrimSpace(job.AttributedUserID)
	if userID == "" || job.AdmittedAt == nil {
		return "", ambiguous
	}
	legacyID := userQuotaBucketKey(userID)
	tenantID := strings.TrimSpace(job.TenantExternalID)
	scopedID := userQuotaBucketKey(userID, tenantID)
	var lease InFlightLease
	err := db.Where("id = ? AND scope_type = ?", userConcurrencyLeaseID(job.RequestID), "user").Take(&lease).Error
	if err == nil {
		if lease.ScopeID == legacyID || lease.ScopeID == scopedID {
			return lease.ScopeID, nil
		}
		return "", ambiguous
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	if billing != nil && job.RedisBillingAdmitted {
		matchedID := ""
		for _, bucketID := range []string{legacyID, scopedID} {
			if bucketID == matchedID {
				continue
			}
			_, err := billing.client.ZScore(db.Statement.Context, redisBillingLeaseKey("user", bucketID), userConcurrencyLeaseID(job.RequestID)).Result()
			if errors.Is(err, redis.Nil) {
				continue
			}
			if err != nil {
				return "", err
			}
			if matchedID != "" {
				return "", ambiguous
			}
			matchedID = bucketID
		}
		if matchedID != "" {
			return matchedID, nil
		}
	}
	if tenantID == "" || tenantID == unattributedTenantExternalID {
		return legacyID, nil
	}
	ledgerID := ""
	var migration struct {
		Name, Phase, Checksum, AppliedAt string
		Dirty                            bool
	}
	err = db.Table("schema_migrations").Where("version = ?", 14).Take(&migration).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	if err == nil && !migration.Dirty && migration.Phase == "expand" && migration.Name == "add-quota-bucket-tenant-scope" && migration.Checksum == "tokenhub-schema-quota-bucket-tenant-scope-v1" {
		if cutoff, err := time.Parse(time.RFC3339Nano, migration.AppliedAt); err == nil {
			if job.AdmittedAt.Before(cutoff) {
				ledgerID = legacyID
			}
			// The historical ledger recorded whole seconds. Admissions during
			// that second need stronger evidence than its rounded timestamp.
			if !job.AdmittedAt.Before(cutoff.Add(time.Second)) {
				ledgerID = scopedID
			}
		}
	}
	var candidates []string
	for _, bucketID := range []string{legacyID, scopedID} {
		var count int64
		if err := db.Model(&QuotaBucket{}).
			Where("key_id = ? AND attributed_user_id = ? AND requests > 0 AND total_tokens >= ?", bucketID, userID, maxInt64(job.ReservedTokens, 0)).
			Where("((scope = ? AND bucket = ?) OR (scope = ? AND bucket = ?))", "day", dayBucket(*job.AdmittedAt), "month", monthBucket(*job.AdmittedAt)).Count(&count).Error; err != nil {
			return "", err
		}
		if count != 2 {
			continue
		}
		candidates = append(candidates, bucketID)
	}
	if ledgerID != "" {
		// The migration clock distinguishes the supported stopped-upgrade
		// histories only when its selected reservation is still present.
		for _, bucketID := range candidates {
			if bucketID == ledgerID {
				return bucketID, nil
			}
		}
	}
	if ledgerID == "" && len(candidates) == 1 {
		return candidates[0], nil
	}
	return "", ambiguous
}
