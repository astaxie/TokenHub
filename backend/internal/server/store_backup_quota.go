package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const unattributedQuotaUserID = "__tokenhub_unattributed__"

func quotaAttributionKey(userID string) string {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return unattributedQuotaUserID
	}
	return userID
}

func (s *GormStore) CreateSQLiteBackup(createdBy string, expireDays int) (SQLiteBackupRecord, error) {
	if s.IsPostgreSQL() {
		return s.CreatePostgreSQLBackup(createdBy, expireDays)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	backupID := NewID("bak")
	fileName := backupID + ".sqlite3"
	filePath := filepath.Join(defaultString(s.backupDir, "data/backups"), fileName)
	record := SQLiteBackupRecord{
		ID:        backupID,
		Name:      "SQLite Backup " + now.Format("2006-01-02 15:04:05"),
		FileName:  fileName,
		FilePath:  filePath,
		Status:    "creating",
		Trigger:   "manual",
		CreatedBy: createdBy,
		CreatedAt: now,
	}
	if expireDays > 0 {
		expiresAt := now.AddDate(0, 0, expireDays)
		record.ExpiresAt = &expiresAt
	}
	if err := s.db.Create(&record).Error; err != nil {
		return SQLiteBackupRecord{}, err
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		record.Status = "failed"
		record.Error = err.Error()
		_ = s.db.Save(&record).Error
		return record, err
	}
	if err := s.copySQLiteDatabase(filePath, false); err != nil {
		record.Status = "failed"
		record.Error = err.Error()
		_ = s.db.Save(&record).Error
		return record, err
	}
	info, err := os.Stat(filePath)
	if err != nil {
		record.Status = "failed"
		record.Error = err.Error()
		_ = s.db.Save(&record).Error
		return record, err
	}
	checksum, err := fileSHA256(filePath)
	if err != nil {
		record.Status = "failed"
		record.Error = err.Error()
		_ = s.db.Save(&record).Error
		return record, err
	}
	record.Status = "ready"
	record.SizeBytes = info.Size()
	record.ChecksumSHA256 = checksum
	record.Error = ""
	if err := s.db.Save(&record).Error; err != nil {
		return SQLiteBackupRecord{}, err
	}
	return record, nil
}

func (s *GormStore) ListSQLiteBackups() []SQLiteBackupRecord {
	s.mu.Lock()
	defer s.mu.Unlock()

	var records []SQLiteBackupRecord
	_ = s.db.Order("created_at desc").Find(&records).Error
	return records
}

func (s *GormStore) GetSQLiteBackup(id string) (SQLiteBackupRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getSQLiteBackupLocked(id)
}

func (s *GormStore) RestoreSQLiteBackup(id string, restoredBy string) (SQLiteBackupRecord, error) {
	if s.IsPostgreSQL() {
		return s.RestorePostgreSQLBackup(id, restoredBy)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	record, err := s.getSQLiteBackupLocked(id)
	if err != nil {
		return SQLiteBackupRecord{}, err
	}
	if record.Status != "ready" && record.Status != "restored" {
		return SQLiteBackupRecord{}, NewHTTPError(409, "backup_not_ready", "Backup is not ready to restore")
	}
	if _, err := os.Stat(record.FilePath); err != nil {
		return SQLiteBackupRecord{}, NewHTTPError(404, "backup_file_missing", "Backup file is missing")
	}
	if record.ChecksumSHA256 != "" {
		checksum, err := fileSHA256(record.FilePath)
		if err != nil {
			return SQLiteBackupRecord{}, err
		}
		if !strings.EqualFold(checksum, record.ChecksumSHA256) {
			return SQLiteBackupRecord{}, NewHTTPError(409, "backup_checksum_mismatch", "Backup checksum does not match")
		}
	}
	if err := s.copySQLiteDatabase(record.FilePath, true); err != nil {
		record.Status = "failed"
		record.Error = err.Error()
		_ = s.db.Save(&record).Error
		return record, err
	}
	now := time.Now().UTC()
	record.Status = "restored"
	record.RestoredBy = restoredBy
	record.RestoredAt = &now
	record.Error = ""
	if err := s.db.Save(&record).Error; err != nil {
		return SQLiteBackupRecord{}, err
	}
	return record, nil
}

func (s *GormStore) DeleteSQLiteBackup(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	record, err := s.getSQLiteBackupLocked(id)
	if err != nil {
		return err
	}
	if record.FilePath != "" {
		if err := os.Remove(record.FilePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := s.db.Delete(&SQLiteBackupRecord{}, "id = ?", id).Error; err != nil {
		return err
	}
	return nil
}

func (s *GormStore) getSQLiteBackupLocked(id string) (SQLiteBackupRecord, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return SQLiteBackupRecord{}, NewHTTPError(404, "backup_not_found", "Backup not found")
	}
	var record SQLiteBackupRecord
	if err := s.db.First(&record, "id = ?", id).Error; err != nil {
		return SQLiteBackupRecord{}, notFound(err, "backup_not_found", "Backup not found")
	}
	return record, nil
}

func (s *GormStore) copySQLiteDatabase(path string, restore bool) error {
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	srcDB := sqlDB
	destDB := sqlDB
	var external *sql.DB
	if restore {
		external, err = sql.Open("sqlite3", path)
		srcDB = external
	} else {
		_ = os.Remove(path)
		external, err = sql.Open("sqlite3", path)
		destDB = external
	}
	if err != nil {
		return err
	}
	defer external.Close()
	destConn, err := destDB.Conn(context.Background())
	if err != nil {
		return err
	}
	defer destConn.Close()
	srcConn, err := srcDB.Conn(context.Background())
	if err != nil {
		return err
	}
	defer srcConn.Close()
	return withSQLiteConn(destConn, func(dest *sqlite3.SQLiteConn) error {
		return withSQLiteConn(srcConn, func(src *sqlite3.SQLiteConn) error {
			backup, err := dest.Backup("main", src, "main")
			if err != nil {
				return err
			}
			// Finish only releases the backup handle; the copy's success is decided
			// by Step above, and this runs in a defer where nothing could act on a
			// failure anyway.
			defer backup.Finish() //nolint:errcheck // release-only, result not actionable
			for {
				done, err := backup.Step(64)
				if err != nil {
					return err
				}
				if done {
					return nil
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	})
}

func withSQLiteConn(conn *sql.Conn, fn func(*sqlite3.SQLiteConn) error) error {
	var err error
	rawErr := conn.Raw(func(driverConn any) error {
		sqliteConn, ok := driverConn.(*sqlite3.SQLiteConn)
		if !ok {
			return fmt.Errorf("sqlite connection expected, got %T", driverConn)
		}
		err = fn(sqliteConn)
		return err
	})
	if rawErr != nil {
		return rawErr
	}
	return err
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (s *GormStore) AccessibleModelMembership(key APIKey) []Model {
	s.mu.Lock()
	defer s.mu.Unlock()

	var privateKey APIKey
	if err := s.db.First(&privateKey, "id = ?", key.ID).Error; err != nil {
		return nil
	}
	hydrateAPIKey(&privateKey)
	var project Project
	if err := s.db.First(&project, "id = ?", privateKey.ProjectID).Error; err != nil {
		return nil
	}
	hydrateProject(&project)
	var policyResources []AdminResource
	if err := s.db.Where("kind = ?", routingPolicyResourceKind).Order("created_at asc").Find(&policyResources).Error; err != nil {
		return nil
	}
	policy, err := effectiveScopedRoutingPolicy(policyResources, project.ID, privateKey.ID)
	if err != nil {
		return nil
	}
	var routes []ModelRoute
	if err := s.db.Where("status = ?", StatusActive).Find(&routes).Error; err != nil {
		return nil
	}
	var providerResources []ProviderResource
	if err := s.db.Where("status = ?", StatusActive).Find(&providerResources).Error; err != nil {
		return nil
	}
	resourcesByID := make(map[string]*ProviderResource, len(providerResources))
	resourcesByProvider := make(map[string][]*ProviderResource)
	for index := range providerResources {
		resource := &providerResources[index]
		resourcesByID[resource.ID] = resource
		resourcesByProvider[resource.ProviderID] = append(resourcesByProvider[resource.ProviderID], resource)
	}
	imageCapabilityProfiles := s.providerImageCapabilityRouteProfiles()
	imageCapabilityModelNames := providerImageCapabilityModelNameSet(imageCapabilityProfiles)
	publishedModelNames := make([]string, 0, len(routes)+len(imageCapabilityProfiles))
	seenModelNames := map[string]bool{}
	for _, route := range routes {
		if imageCapabilityModelNames[route.ModelName] || seenModelNames[route.ModelName] || !modelAllowedByScopes(project, privateKey, route.ModelName) {
			continue
		}
		selections := []RouteSelection{{Provider: Provider{ID: route.ProviderID}, ProviderModel: route.ProviderModel, Route: route}}
		if route.ProviderResourceID != "" {
			selections[0].Resource = resourcesByID[route.ProviderResourceID]
		} else if resources := resourcesByProvider[route.ProviderID]; len(resources) > 0 {
			selections = make([]RouteSelection, 0, len(resources))
			for _, resource := range resources {
				resourceRoute := route
				resourceRoute.ProviderResourceID = resource.ID
				selections = append(selections, RouteSelection{Provider: Provider{ID: route.ProviderID}, Resource: resource, ProviderModel: route.ProviderModel, Route: resourceRoute})
			}
		}
		call := CallContext{Project: project, Key: privateKey, Model: Model{Name: route.ModelName}}
		for _, selection := range selections {
			if len(routingPolicyCandidateReasons(call, selection, policy)) != 0 {
				continue
			}
			seenModelNames[route.ModelName] = true
			publishedModelNames = append(publishedModelNames, route.ModelName)
			break
		}
	}
	for _, profile := range imageCapabilityProfiles {
		if seenModelNames[profile.PublicModel] || !modelAllowedByScopes(project, privateKey, profile.PublicModel) {
			continue
		}
		if s.providerImageCapabilityAllowedByPolicyLocked(project, privateKey, policy, profile) {
			seenModelNames[profile.PublicModel] = true
			publishedModelNames = append(publishedModelNames, profile.PublicModel)
		}
	}
	var models []Model
	if err := s.db.Where("status = ?", StatusActive).
		Where("name IN ?", publishedModelNames).
		Order("name asc").
		Find(&models).Error; err != nil {
		return nil
	}
	return models
}

func (s *GormStore) quotaBucketForUpdate(tx *gorm.DB, keyID, scope, bucket string, attributedUserIDs ...string) (QuotaBucket, error) {
	attributedUserID := ""
	if len(attributedUserIDs) > 0 {
		attributedUserID = strings.TrimSpace(attributedUserIDs[0])
	}
	attributedUserID = quotaAttributionKey(attributedUserID)
	if attributedUserID == unattributedQuotaUserID {
		var canonicalCount int64
		if err := tx.Model(&QuotaBucket{}).
			Where("key_id = ? AND scope = ? AND bucket = ? AND attributed_user_id = ?", keyID, scope, bucket, unattributedQuotaUserID).
			Count(&canonicalCount).Error; err != nil {
			return QuotaBucket{}, err
		}
		if canonicalCount == 0 {
			if err := tx.Model(&QuotaBucket{}).
				Where("key_id = ? AND scope = ? AND bucket = ? AND (attributed_user_id IS NULL OR attributed_user_id = '')", keyID, scope, bucket).
				Update("attributed_user_id", unattributedQuotaUserID).Error; err != nil {
				return QuotaBucket{}, err
			}
		}
	}
	seed := QuotaBucket{
		KeyID:            keyID,
		Scope:            scope,
		Bucket:           bucket,
		AttributedUserID: attributedUserID,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
		return QuotaBucket{}, err
	}
	query := tx
	if s.dbDriver == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var item QuotaBucket
	if err := query.First(&item, "key_id = ? AND scope = ? AND bucket = ? AND attributed_user_id = ?", keyID, scope, bucket, attributedUserID).Error; err != nil {
		return QuotaBucket{}, err
	}
	if item.AttributedUserID == "" {
		item.AttributedUserID = unattributedQuotaUserID
		if err := tx.Model(&QuotaBucket{}).Where("key_id = ? AND scope = ? AND bucket = ? AND (attributed_user_id IS NULL OR attributed_user_id = '')", keyID, scope, bucket).Update("attributed_user_id", unattributedQuotaUserID).Error; err != nil {
			return QuotaBucket{}, err
		}
	}
	return item, nil
}

func userQuotaBucketKey(userID string) string {
	return "user:" + strings.TrimSpace(userID)
}

func (s *GormStore) GetQuotaPolicyUsage(scope string, scopeID string) (QuotaPolicyUsage, bool, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	scopeID = strings.TrimSpace(scopeID)
	bucketID := ""
	switch scope {
	case "user":
		bucketID = userQuotaBucketKey(scopeID)
	case "api_key", "key":
		bucketID = scopeID
	default:
		return QuotaPolicyUsage{}, false, nil
	}
	if scopeID == "" || scope == "user" && scopeID == allUsersQuotaScopeID {
		return QuotaPolicyUsage{}, false, nil
	}
	now, err := s.databaseNow(s.db)
	if err != nil {
		return QuotaPolicyUsage{}, false, err
	}
	periods, err := currentQuotaPeriods(s.db, now)
	if err != nil {
		return QuotaPolicyUsage{}, false, err
	}
	usage := QuotaPolicyUsage{}
	lookupAttribution := unattributedQuotaUserID
	if scope == "user" {
		lookupAttribution = scopeID
	}
	for _, period := range []struct {
		scope   string
		bucket  string
		counter *QuotaCounter
	}{
		{scope: "day", bucket: periods.Day, counter: &usage.Daily},
		{scope: "month", bucket: periods.Month, counter: &usage.Monthly},
	} {
		var item QuotaBucket
		attributionQuery := "attributed_user_id = ?"
		attributionArgs := []any{lookupAttribution}
		if scope == "user" {
			attributionQuery = "attributed_user_id IN (?, '')"
			attributionArgs = append(attributionArgs, lookupAttribution)
		}
		queryArgs := append([]any{bucketID, period.scope, period.bucket}, attributionArgs...)
		err := s.db.Where("key_id = ? AND scope = ? AND bucket = ? AND "+attributionQuery, queryArgs...).First(&item).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return QuotaPolicyUsage{}, false, err
		}
		if err == nil {
			*period.counter = item.QuotaCounter
		}
		if scope == "user" {
			aggregated, err := s.aggregateUserQuotaCounter(s.db, scopeID, period.scope, period.bucket)
			if err != nil {
				return QuotaPolicyUsage{}, false, err
			}
			mergeQuotaCounterMax(period.counter, aggregated)
		}
	}
	return usage, true, nil
}

func (s *GormStore) aggregateUserQuotaCounter(tx *gorm.DB, userID string, scope string, bucket string) (QuotaCounter, error) {
	var aggregate QuotaCounter
	err := tx.Table("quota_buckets AS qb").
		Select("COALESCE(SUM(qb.requests), 0) AS requests, COALESCE(SUM(qb.prompt_tokens), 0) AS prompt_tokens, COALESCE(SUM(qb.completion_tokens), 0) AS completion_tokens, COALESCE(SUM(qb.total_tokens), 0) AS total_tokens, COALESCE(SUM(qb.cost_usd), 0) AS cost_usd").
		Where("qb.scope = ? AND qb.bucket = ?", scope, bucket).
		Where("qb.key_id NOT LIKE ?", "user:%").
		Where("qb.attributed_user_id = ?", strings.TrimSpace(userID)).
		Scan(&aggregate).Error
	return aggregate, err
}

func mergeQuotaCounterMax(target *QuotaCounter, source QuotaCounter) {
	if source.Requests > target.Requests {
		target.Requests = source.Requests
	}
	if source.PromptTokens > target.PromptTokens {
		target.PromptTokens = source.PromptTokens
	}
	if source.CompletionTokens > target.CompletionTokens {
		target.CompletionTokens = source.CompletionTokens
	}
	if source.TotalTokens > target.TotalTokens {
		target.TotalTokens = source.TotalTokens
	}
	if source.CostUSD > target.CostUSD {
		target.CostUSD = source.CostUSD
	}
}

func quotaExceededError(scope string) *HTTPError {
	return scopedHTTPError(ErrQuotaExceeded, scope)
}

func scopedHTTPError(base *HTTPError, scope string) *HTTPError {
	return &HTTPError{
		Status:  base.Status,
		Code:    base.Code,
		Message: base.Message,
		Details: map[string]string{"scope": normalizedQuotaPolicyScope(scope)},
	}
}

func priceUsage(model Model, usage Usage) Usage {
	return priceUsageAt(model, usage, time.Now().UTC())
}

func priceUsageAt(model Model, usage Usage, requestStartedAt time.Time) Usage {
	cacheEvidence, hasCacheEvidence := independentCacheEvidence(usage)
	if usage.MeteringRaw == nil && !usage.MeteringInvalid {
		units, err := meteringUnits(usage)
		usage.MeteringInvalid = err != nil
		if err == nil {
			usage.MeteringRaw = &units
		}
	}
	// Upstream-reported usage is untrusted: the provider parsers preserve the
	// sign of whatever the upstream sent, and a negative count would flow into
	// addUsage and shrink the day/month quota counters, letting a key keep
	// spending past its configured limits. Clamping PromptTokens first also
	// keeps the CachedInputTokens clamp below from going negative again.
	usage.PromptTokens = maxInt64(usage.PromptTokens, 0)
	usage.CompletionTokens = maxInt64(usage.CompletionTokens, 0)
	usage.TotalTokens = maxInt64(usage.TotalTokens, 0)
	if usage.TotalTokens == 0 {
		usage.TotalTokens = saturatingAddNonNegative(usage.PromptTokens, usage.CompletionTokens)
	}
	usage = clampBillableInputTokens(usage)
	if priced, handled := priceAudioUsage(model, usage); handled {
		return restoreIndependentCacheEvidence(priced, cacheEvidence, hasCacheEvidence)
	}
	if model.pricingReference != nil || model.Modality == "embedding" || model.Modality == "rerank" {
		// Linked pricing and retrieval use the host's captured tenant rates.
		// Adapter fees cannot override either paid or explicitly free policies.
		usage.CostUSD, usage.InputCostUSD, usage.OutputCostUSD = 0, 0, 0
		usage.CacheReadCostUSD, usage.CacheWriteCostUSD = 0, 0
	}
	if evidence := retrievalPricingEvidence(model.Modality, usage); evidence != nil && (evidence.Quantity == nil || evidence.Source == "invalid" || (evidence.Unit == "token" && usage.MeteringInvalid)) {
		usage.CostUSD = 0
		usage.InputCostUSD = 0
		usage.OutputCostUSD = 0
		usage.CacheReadCostUSD = 0
		usage.CacheWriteCostUSD = 0
		return restoreIndependentCacheEvidence(usage, cacheEvidence, hasCacheEvidence)
	}
	if model.Modality == "embedding" && model.EmbeddingPriceUSDPer1M == 0 && model.Metadata["retrieval_pricing_confirmed"] == "true" {
		// Explicitly free tenant embeddings never inherit a legacy chat rate or
		// an adapter-supplied tenant charge. Procurement evidence stays intact.
		usage.CostUSD, usage.InputCostUSD, usage.OutputCostUSD = 0, 0, 0
		usage.CacheReadCostUSD, usage.CacheWriteCostUSD = 0, 0
		return restoreIndependentCacheEvidence(usage, cacheEvidence, hasCacheEvidence)
	}
	if cost, known := nativeRetrievalCost(model, usage); known {
		usage.InputCostUSD = cost
		usage.CostUSD = cost
		return restoreIndependentCacheEvidence(usage, cacheEvidence, hasCacheEvidence)
	}
	if usage.CostUSD == 0 {
		model = modelPriceAt(model, requestStartedAt)
		if model.Modality == "embedding" && model.EmbeddingPriceUSDPer1M > 0 {
			usage.InputCostUSD = float64(usage.TotalTokens) * model.EmbeddingPriceUSDPer1M / 1_000_000
			usage.CostUSD = usage.InputCostUSD
		} else {
			cacheWrite5mTokens, cacheWrite1hTokens, cacheWriteOtherTokens := cacheWriteTokenParts(usage)
			uncachedInputTokens := maxInt64(usage.PromptTokens-usage.CachedInputTokens-usage.CacheWriteInputTokens, 0)
			cacheReadPrice := effectiveCacheReadPriceUSDPer1M(model)
			cacheWritePrice := effectiveCacheWritePriceUSDPer1M(model)
			usage.InputCostUSD = float64(uncachedInputTokens) * model.InputPriceUSDPer1M / 1_000_000
			usage.CacheReadCostUSD = float64(usage.CachedInputTokens) * cacheReadPrice / 1_000_000
			usage.CacheWriteCostUSD = float64(cacheWriteOtherTokens)*cacheWritePrice/1_000_000 +
				float64(cacheWrite5mTokens)*effectiveCacheWrite5mPriceUSDPer1M(model)/1_000_000 +
				float64(cacheWrite1hTokens)*effectiveCacheWrite1hPriceUSDPer1M(model)/1_000_000
			usage.OutputCostUSD = float64(usage.CompletionTokens) * model.OutputPriceUSDPer1M / 1_000_000
			usage.CostUSD = usage.InputCostUSD + usage.CacheReadCostUSD + usage.CacheWriteCostUSD + usage.OutputCostUSD
		}
	}
	return restoreIndependentCacheEvidence(usage, cacheEvidence, hasCacheEvidence)
}

const (
	defaultCacheReadEstimateRatio = 0.10
	cacheReadEstimateRatioKey     = "cache_read_estimate_ratio"
)

func effectiveCacheReadPriceUSDPer1M(model Model) float64 {
	if model.Modality == "embedding" {
		return 0
	}
	if model.CacheReadPriceUSDPer1M > 0 || model.CacheReadPriceUSDPer1M == 0 && model.Metadata[cacheReadConfiguredKey] == "true" {
		return model.CacheReadPriceUSDPer1M
	}
	for _, key := range []string{"cached_input_price_usd_per_1m", "cache_read_price_usd_per_1m", "cached_read_price_usd_per_1m"} {
		if value, err := strconv.ParseFloat(strings.TrimSpace(model.Metadata[key]), 64); err == nil && value > 0 {
			return value
		}
	}
	if model.InputPriceUSDPer1M <= 0 {
		return 0
	}
	ratio := cacheReadEstimateRatioFromMetadata(model.Metadata)
	if ratio <= 0 {
		ratio = defaultCacheReadEstimateRatio
	}
	return model.InputPriceUSDPer1M * ratio
}

func cacheReadEstimateRatioFromMetadata(metadata map[string]string) float64 {
	if len(metadata) == 0 {
		return 0
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(metadata[cacheReadEstimateRatioKey]), 64)
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

func minInt64(left int64, right int64) int64 {
	if left < right {
		return left
	}
	return right
}

func maxInt64(left int64, right int64) int64 {
	if left > right {
		return left
	}
	return right
}

func raiseQuotaAlerts(tx *gorm.DB, key APIKey, dayCounter, monthCounter *QuotaCounter) error {
	checks := []struct {
		limit     float64
		current   float64
		code      string
		message   string
		scopeType string
	}{
		{float64(key.Limits.DailyTokens), float64(dayCounter.TotalTokens), "daily_tokens_near_limit", "Daily token quota is near or above limit", "api_key"},
		{float64(key.Limits.MonthlyTokens), float64(monthCounter.TotalTokens), "monthly_tokens_near_limit", "Monthly token quota is near or above limit", "api_key"},
		{key.Limits.DailyCostUSD, dayCounter.CostUSD, "daily_cost_near_limit", "Daily cost quota is near or above limit", "api_key"},
		{key.Limits.MonthlyCostUSD, monthCounter.CostUSD, "monthly_cost_near_limit", "Monthly cost quota is near or above limit", "api_key"},
	}
	for _, check := range checks {
		if check.limit <= 0 || check.current < check.limit {
			continue
		}
		if err := tx.Create(&AlertEvent{
			ID:         NewID("alt"),
			ScopeType:  check.scopeType,
			ScopeID:    key.ID,
			Severity:   "warning",
			Code:       check.code,
			Message:    check.message,
			ResourceID: key.ProjectID,
			CreatedAt:  time.Now().UTC(),
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

func raiseUserQuotaAlerts(tx *gorm.DB, resourceID string, dayCounter, monthCounter *QuotaCounter, limits QuotaLimits) error {
	checks := []struct {
		limit   float64
		current float64
		code    string
		message string
	}{
		{float64(limits.DailyTokens), float64(dayCounter.TotalTokens), "daily_tokens_near_limit", "Daily token quota is near or above limit"},
		{float64(limits.MonthlyTokens), float64(monthCounter.TotalTokens), "monthly_tokens_near_limit", "Monthly token quota is near or above limit"},
		{limits.DailyCostUSD, dayCounter.CostUSD, "daily_cost_near_limit", "Daily cost quota is near or above limit"},
		{limits.MonthlyCostUSD, monthCounter.CostUSD, "monthly_cost_near_limit", "Monthly cost quota is near or above limit"},
	}
	for _, check := range checks {
		if check.limit <= 0 || check.current < check.limit {
			continue
		}
		if err := tx.Create(&AlertEvent{
			ID:         NewID("alt"),
			ScopeType:  "user",
			ScopeID:    "aggregate",
			Severity:   "warning",
			Code:       check.code,
			Message:    check.message,
			ResourceID: resourceID,
			CreatedAt:  time.Now().UTC(),
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

type MinuteLimitScopes struct {
	RPM             string
	TPM             string
	DailyRequests   string
	MonthlyRequests string
	DailyTokens     string
	MonthlyTokens   string
	DailyCostUSD    string
	MonthlyCostUSD  string
}

type UserQuotaPolicy struct {
	UserID string
	Limits QuotaLimits
}

func (p UserQuotaPolicy) Enabled() bool {
	return strings.TrimSpace(p.UserID) != "" && p.Limits != (QuotaLimits{})
}

func quotaPolicyLimits(tx *gorm.DB, project Project, key APIKey) (QuotaLimits, MinuteLimitScopes, UserQuotaPolicy, error) {
	var resources []AdminResource
	if err := tx.Where("kind = ? AND status = ?", "quota-policies", StatusActive).
		Order("created_at asc, id asc").Find(&resources).Error; err != nil {
		return QuotaLimits{}, MinuteLimitScopes{}, UserQuotaPolicy{}, err
	}
	var limits QuotaLimits
	var scopes MinuteLimitScopes
	var userPolicy UserQuotaPolicy
	attributedUserID := usageAttributionUserID(key, project)
	for _, resource := range resources {
		scope := strings.ToLower(strings.TrimSpace(stringField(resource.Fields, "scope")))
		if scope == "" {
			scope = strings.ToLower(strings.TrimSpace(stringField(resource.Fields, "scope_type")))
		}
		scopeID := strings.TrimSpace(stringField(resource.Fields, "scope_id"))
		if !quotaPolicyApplies(scope, scopeID, project, key) {
			continue
		}
		candidate := QuotaLimits{
			RateLimitRPM:    int64Field(resource.Fields, "rate_limit_rpm"),
			TokenLimitTPM:   int64Field(resource.Fields, "token_limit_tpm"),
			DailyRequests:   int64Field(resource.Fields, "daily_requests"),
			MonthlyRequests: int64Field(resource.Fields, "monthly_requests"),
			DailyTokens:     int64Field(resource.Fields, "daily_tokens"),
			MonthlyTokens:   int64Field(resource.Fields, "monthly_tokens"),
			DailyCostUSD:    float64Field(resource.Fields, "daily_cost_usd"),
			MonthlyCostUSD:  float64Field(resource.Fields, "monthly_cost_usd"),
			MaxConcurrency:  int64Field(resource.Fields, "max_concurrency"),
		}
		if scope == "user" {
			userPolicy.UserID = attributedUserID
			userPolicy.Limits = mergeQuotaLimits(userPolicy.Limits, candidate)
			// User-scoped limits are enforced against the aggregate user buckets
			// below. They must not also become per-key limits.
			continue
		}
		updateQuotaLimitScopes(&scopes, limits, candidate, scope)
		limits = mergeQuotaLimits(limits, candidate)
	}
	return limits, scopes, userPolicy, nil
}

func updateQuotaLimitScopes(scopes *MinuteLimitScopes, current QuotaLimits, candidate QuotaLimits, scope string) {
	normalizedScope := normalizedQuotaPolicyScope(scope)
	if strictLimitChanged(current.RateLimitRPM, candidate.RateLimitRPM) {
		scopes.RPM = normalizedScope
	}
	if strictLimitChanged(current.TokenLimitTPM, candidate.TokenLimitTPM) {
		scopes.TPM = normalizedScope
	}
	if strictLimitChanged(current.DailyRequests, candidate.DailyRequests) {
		scopes.DailyRequests = normalizedScope
	}
	if strictLimitChanged(current.MonthlyRequests, candidate.MonthlyRequests) {
		scopes.MonthlyRequests = normalizedScope
	}
	if strictLimitChanged(current.DailyTokens, candidate.DailyTokens) {
		scopes.DailyTokens = normalizedScope
	}
	if strictLimitChanged(current.MonthlyTokens, candidate.MonthlyTokens) {
		scopes.MonthlyTokens = normalizedScope
	}
	if current.DailyCostUSD <= 0 && candidate.DailyCostUSD > 0 || candidate.DailyCostUSD > 0 && candidate.DailyCostUSD < current.DailyCostUSD {
		scopes.DailyCostUSD = normalizedScope
	}
	if current.MonthlyCostUSD <= 0 && candidate.MonthlyCostUSD > 0 || candidate.MonthlyCostUSD > 0 && candidate.MonthlyCostUSD < current.MonthlyCostUSD {
		scopes.MonthlyCostUSD = normalizedScope
	}
}

func fillMissingKeyQuotaLimitScopes(scopes *MinuteLimitScopes, limits QuotaLimits) {
	if limits.RateLimitRPM > 0 && scopes.RPM == "" {
		scopes.RPM = "api_key"
	}
	if limits.TokenLimitTPM > 0 && scopes.TPM == "" {
		scopes.TPM = "api_key"
	}
	if limits.DailyRequests > 0 && scopes.DailyRequests == "" {
		scopes.DailyRequests = "api_key"
	}
	if limits.MonthlyRequests > 0 && scopes.MonthlyRequests == "" {
		scopes.MonthlyRequests = "api_key"
	}
	if limits.DailyTokens > 0 && scopes.DailyTokens == "" {
		scopes.DailyTokens = "api_key"
	}
	if limits.MonthlyTokens > 0 && scopes.MonthlyTokens == "" {
		scopes.MonthlyTokens = "api_key"
	}
	if limits.DailyCostUSD > 0 && scopes.DailyCostUSD == "" {
		scopes.DailyCostUSD = "api_key"
	}
	if limits.MonthlyCostUSD > 0 && scopes.MonthlyCostUSD == "" {
		scopes.MonthlyCostUSD = "api_key"
	}
}

var quotaIntegerFields = []string{"rate_limit_rpm", "token_limit_tpm", "daily_requests", "monthly_requests", "daily_tokens", "monthly_tokens", "max_concurrency"}
var quotaCostFields = []string{"daily_cost_usd", "monthly_cost_usd"}

func validateQuotaPolicyLimits(fields map[string]any) error {
	for _, key := range quotaIntegerFields {
		value, ok := fields[key]
		if !ok || validNonNegativeInt64(value) {
			continue
		}
		if key == "rate_limit_rpm" || key == "token_limit_tpm" {
			return NewHTTPError(http.StatusBadRequest, "invalid_quota_policy_rate_limit", "Quota policy RPM and TPM limits must be non-negative 64-bit integers")
		}
		return NewHTTPError(http.StatusBadRequest, "invalid_quota_policy_limit", key+" must be a non-negative 64-bit integer")
	}
	for _, key := range quotaCostFields {
		if value, ok := fields[key]; ok && !validQuotaCost(value) {
			return NewHTTPError(http.StatusBadRequest, "invalid_quota_policy_cost", key+" must be a non-negative decimal")
		}
	}
	return nil
}

func validQuotaCost(value any) bool {
	switch v := value.(type) {
	case string:
		// String costs are read as plain decimals by float64Field.
		raw := strings.TrimSpace(v)
		if strings.IndexFunc(raw, func(r rune) bool { return r != '.' && (r < '0' || r > '9') }) >= 0 {
			return false
		}
		n, err := strconv.ParseFloat(raw, 64)
		return err == nil && !math.IsInf(n, 0)
	case json.Number:
		n, err := v.Float64()
		return err == nil && n >= 0 && !math.IsInf(n, 0)
	case float64:
		return v >= 0 && !math.IsInf(v, 0)
	default:
		return validNonNegativeInt64(value)
	}
}

func validNonNegativeInt64(value any) bool {
	switch typed := value.(type) {
	case int:
		return typed >= 0
	case int64:
		return typed >= 0
	case float64:
		return !math.IsNaN(typed) && !math.IsInf(typed, 0) && typed >= 0 && typed < math.Exp2(63) && math.Trunc(typed) == typed
	case json.Number:
		parsed, err := strconv.ParseInt(string(typed), 10, 64)
		return err == nil && parsed >= 0
	case string:
		raw := strings.TrimSpace(typed)
		_, err := strconv.ParseUint(raw, 10, 63)
		return err == nil
	default:
		return false
	}
}

func strictLimitChanged(current int64, candidate int64) bool {
	return candidate > 0 && (current <= 0 || candidate < current)
}

func normalizedQuotaPolicyScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "project":
		return "project"
	case "team":
		return "team"
	case "api_key", "key":
		return "api_key"
	case "user":
		return "user"
	default:
		return "global"
	}
}

func quotaPolicyApplies(scope string, scopeID string, project Project, key APIKey) bool {
	if scope == "" || scope == "global" || scope == "organization" {
		return scopeID == "" || scopeID == "default" || scopeID == "global"
	}
	switch scope {
	case "project":
		return scopeID == "" || scopeID == project.ID
	case "api_key", "key":
		return scopeID == "" || scopeID == key.ID
	case "team":
		return scopeID == "" || scopeID == project.TeamID
	case "user":
		return userQuotaPolicyApplies(scopeID, usageAttributionUserID(key, project))
	default:
		return false
	}
}

// runtimeBudgetCandidate is an active budget that can still block the current
// call: enforced, covering the current period, and carrying a positive amount.
type runtimeBudgetCandidate struct {
	scope   string
	scopeID string
	amount  float64
}

// runtimeBudgetScopes records which scope totals the applicable budgets read, so
// the aggregation only loads the data those budgets actually need.
type runtimeBudgetScopes struct {
	global     bool
	team       bool
	costCenter bool
}

// runtimeBudgetTotals holds the current period's spend per budget scope. Every
// value is derived from one aggregate query, so admission issues a constant
// number of statements no matter how many budgets or usage records exist.
type runtimeBudgetTotals struct {
	global     float64
	project    float64
	team       float64
	costCenter float64
}

func (t runtimeBudgetTotals) forScope(scope string) float64 {
	switch scope {
	case "project":
		return t.project
	case "team":
		return t.team
	case "cost_center", "cost-center":
		return t.costCenter
	case "global", "organization":
		return t.global
	default:
		return 0
	}
}

// projectPeriodCost is one row of the per-project spend aggregate.
type projectPeriodCost struct {
	ProjectID string
	Total     float64
}

// checkRuntimeBudget rejects the call when an enforced budget covering this
// project is already spent. It filters budgets in two phases so a deployment
// without matching budgets never reads the usage tables: the candidate pass
// needs the budget rows alone, and the cost center, project, and usage lookups
// only happen once a candidate is known to apply.
//
// The caller supplies now so budget enforcement resolves its period from the
// same database clock reading that admission uses for the quota buckets. A
// local reading would place the two on different months whenever the database
// and this host disagree across a period boundary.
func (s *GormStore) checkRuntimeBudget(tx *gorm.DB, project Project, now time.Time) error {
	now = now.UTC()
	period := now.Format("2006-01")
	var budgets []AdminResource
	if err := tx.Where("kind = ? AND status = ?", "budgets", StatusActive).Find(&budgets).Error; err != nil {
		return err
	}
	candidates, hasCostCenterScope := runtimeBudgetCandidates(budgets, now, period)
	if len(candidates) == 0 {
		return nil
	}
	// The cost center only decides whether cost center scoped budgets apply, so
	// deployments without one never read teams or quota policies here.
	costCenter := ""
	var teamsByID, quotasByID map[string]AdminResource
	if hasCostCenterScope {
		var err error
		teamsByID, quotasByID, err = loadCostCenterResources(tx)
		if err != nil {
			return err
		}
		costCenter = costCenterForProject(project, teamsByID, quotasByID)
	}
	applicable := make([]runtimeBudgetCandidate, 0, len(candidates))
	var scopes runtimeBudgetScopes
	for _, candidate := range candidates {
		if !budgetScopeAppliesToProject(candidate.scope, candidate.scopeID, project, costCenter) {
			continue
		}
		applicable = append(applicable, candidate)
		switch candidate.scope {
		case "team":
			scopes.team = true
		case "cost_center", "cost-center":
			scopes.costCenter = true
		case "global", "organization":
			scopes.global = true
		}
	}
	if len(applicable) == 0 {
		return nil
	}
	totals, err := s.aggregateRuntimeBudgetTotals(tx, period, project, scopes, costCenter, teamsByID, quotasByID)
	if err != nil {
		return err
	}
	for _, candidate := range applicable {
		if totals.forScope(candidate.scope) >= candidate.amount {
			return ErrBudgetExceeded
		}
	}
	return nil
}

// runtimeBudgetCandidates keeps the budgets that can block a call and reports
// whether any of them is cost center scoped.
func runtimeBudgetCandidates(budgets []AdminResource, now time.Time, period string) ([]runtimeBudgetCandidate, bool) {
	candidates := make([]runtimeBudgetCandidate, 0, len(budgets))
	hasCostCenterScope := false
	for _, budget := range budgets {
		if !budgetEnforced(budget) {
			continue
		}
		if budgetPeriod := strings.TrimSpace(stringField(budget.Fields, "period_ref")); budgetPeriod != "" && normalizeBillingPeriod(budgetPeriod, now) != period {
			continue
		}
		amount := float64Field(budget.Fields, "amount_usd")
		if amount <= 0 {
			continue
		}
		scope := strings.ToLower(strings.TrimSpace(stringField(budget.Fields, "scope")))
		candidates = append(candidates, runtimeBudgetCandidate{
			scope:   scope,
			scopeID: budgetScopeID(budget, scope),
			amount:  amount,
		})
		if scope == "cost_center" || scope == "cost-center" {
			hasCostCenterScope = true
		}
	}
	return candidates, hasCostCenterScope
}

// loadCostCenterResources reads the resources costCenterForProject resolves
// against. Like the per-project lookups it replaces, it ignores resource status.
// It does report read errors instead of falling through the cost center chain,
// because a budget resolved against a half-read table would silently admit
// spend the budget was meant to stop.
func loadCostCenterResources(tx *gorm.DB) (map[string]AdminResource, map[string]AdminResource, error) {
	var resources []AdminResource
	if err := tx.Where("kind IN ?", []string{"teams", "quota-policies"}).Find(&resources).Error; err != nil {
		return nil, nil, err
	}
	teamsByID := map[string]AdminResource{}
	quotasByID := map[string]AdminResource{}
	for _, resource := range resources {
		switch resource.Kind {
		case "teams":
			teamsByID[resource.ID] = resource
		case "quota-policies":
			quotasByID[resource.ID] = resource
		}
	}
	return teamsByID, quotasByID, nil
}

// aggregateRuntimeBudgetTotals sums the period once, grouped by project, and
// folds those subtotals into every scope the applicable budgets consult.
func (s *GormStore) aggregateRuntimeBudgetTotals(tx *gorm.DB, period string, project Project, scopes runtimeBudgetScopes, costCenter string, teamsByID, quotasByID map[string]AdminResource) (runtimeBudgetTotals, error) {
	query := tx.Model(&UsageRecord{}).Where("created_at >= ? AND created_at < ?", periodStart(period), periodEnd(period))
	if !scopes.global && !scopes.team && !scopes.costCenter {
		// Only this project's own budgets are in play, so stay on the
		// (project_id, created_at) index instead of scanning the whole period.
		query = query.Where("project_id = ?", project.ID)
	}
	var rows []projectPeriodCost
	if err := query.Select("project_id, COALESCE(SUM(cost_usd), 0) AS total").Group("project_id").Scan(&rows).Error; err != nil {
		return runtimeBudgetTotals{}, err
	}
	var projectsByID map[string]Project
	if scopes.team || scopes.costCenter {
		var projects []Project
		// These are the columns costCenterForProject and the team match read.
		if err := tx.Select("id", "team_id", "cost_center", "default_quota_ref").Find(&projects).Error; err != nil {
			return runtimeBudgetTotals{}, err
		}
		projectsByID = make(map[string]Project, len(projects))
		for _, item := range projects {
			projectsByID[item.ID] = item
		}
	}
	var totals runtimeBudgetTotals
	for _, row := range rows {
		totals.global += row.Total
		if row.ProjectID == project.ID {
			totals.project += row.Total
		}
		if !scopes.team && !scopes.costCenter {
			continue
		}
		// Usage left behind by a deleted project belongs to no team and no cost
		// center, which is what the per-record project lookup used to decide.
		rowProject, ok := projectsByID[row.ProjectID]
		if !ok {
			continue
		}
		if scopes.team && rowProject.TeamID == project.TeamID {
			totals.team += row.Total
		}
		if scopes.costCenter && costCenterForProject(rowProject, teamsByID, quotasByID) == costCenter {
			totals.costCenter += row.Total
		}
	}
	return totals, nil
}

func budgetScopeID(budget AdminResource, scope string) string {
	scopeID := strings.TrimSpace(stringField(budget.Fields, "scope_id"))
	switch scope {
	case "project":
		if scopeID == "" {
			scopeID = strings.TrimSpace(stringField(budget.Fields, "project_id"))
		}
	case "team":
		if scopeID == "" {
			scopeID = strings.TrimSpace(stringField(budget.Fields, "team_id"))
		}
	case "cost_center", "cost-center":
		if scopeID == "" {
			scopeID = strings.TrimSpace(stringField(budget.Fields, "cost_center"))
		}
	}
	return scopeID
}

func budgetEnforced(budget AdminResource) bool {
	mode := strings.ToLower(strings.TrimSpace(stringField(budget.Fields, "enforcement")))
	if mode == "warn" || mode == "monitor" || mode == "off" || mode == "disabled" {
		return false
	}
	return true
}

func budgetScopeAppliesToProject(scope string, scopeID string, project Project, costCenter string) bool {
	switch scope {
	case "project":
		return scopeID != "" && scopeID == project.ID
	case "team":
		return scopeID != "" && scopeID == project.TeamID
	case "cost_center", "cost-center":
		return scopeID != "" && scopeID == costCenter
	case "global", "organization":
		return true
	default:
		return false
	}
}

func mergeQuotaLimits(base QuotaLimits, override QuotaLimits) QuotaLimits {
	return QuotaLimits{
		RateLimitRPM:    strictInt64(base.RateLimitRPM, override.RateLimitRPM),
		TokenLimitTPM:   strictInt64(base.TokenLimitTPM, override.TokenLimitTPM),
		DailyRequests:   strictInt64(base.DailyRequests, override.DailyRequests),
		MonthlyRequests: strictInt64(base.MonthlyRequests, override.MonthlyRequests),
		DailyTokens:     strictInt64(base.DailyTokens, override.DailyTokens),
		MonthlyTokens:   strictInt64(base.MonthlyTokens, override.MonthlyTokens),
		DailyCostUSD:    strictFloat64(base.DailyCostUSD, override.DailyCostUSD),
		MonthlyCostUSD:  strictFloat64(base.MonthlyCostUSD, override.MonthlyCostUSD),
		MaxConcurrency:  strictInt64(base.MaxConcurrency, override.MaxConcurrency),
	}
}

func strictInt64(a int64, b int64) int64 {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func strictFloat64(a float64, b float64) float64 {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func stringField(fields map[string]any, key string) string {
	if fields == nil {
		return ""
	}
	value, ok := fields[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	default:
		return fmt.Sprint(typed)
	}
}

func int64Field(fields map[string]any, key string) int64 {
	if fields == nil {
		return 0
	}
	value, ok := fields[key]
	if !ok || value == nil {
		return 0
	}
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	case float64:
		return int64(typed)
	case json.Number:
		parsed, _ := typed.Int64()
		return parsed
	case string:
		var parsed int64
		for _, ch := range strings.TrimSpace(typed) {
			if ch < '0' || ch > '9' {
				return 0
			}
			parsed = parsed*10 + int64(ch-'0')
		}
		return parsed
	default:
		return 0
	}
}

func float64Field(fields map[string]any, key string) float64 {
	if fields == nil {
		return 0
	}
	value, ok := fields[key]
	if !ok || value == nil {
		return 0
	}
	switch typed := value.(type) {
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case float64:
		return typed
	case json.Number:
		parsed, _ := typed.Float64()
		return parsed
	case string:
		var parsed float64
		var scale float64
		for _, ch := range strings.TrimSpace(typed) {
			if ch == '.' && scale == 0 {
				scale = 1
				continue
			}
			if ch < '0' || ch > '9' {
				return 0
			}
			if scale > 0 {
				scale *= 10
				parsed += float64(ch-'0') / scale
			} else {
				parsed = parsed*10 + float64(ch-'0')
			}
		}
		return parsed
	default:
		return 0
	}
}

func (s *GormStore) costCenterForProject(project Project) string {
	return s.costCenterForProjectWithDB(s.db, project)
}

func (s *GormStore) costCenterForProjectWithDB(db *gorm.DB, project Project) string {
	if costCenter := strings.TrimSpace(project.CostCenter); costCenter != "" {
		return costCenter
	}
	if strings.TrimSpace(project.TeamID) != "" {
		var team AdminResource
		if err := db.First(&team, "kind = ? AND id = ?", "teams", project.TeamID).Error; err == nil {
			if costCenter := strings.TrimSpace(stringField(team.Fields, "cost_center")); costCenter != "" {
				return costCenter
			}
		}
	}
	if strings.TrimSpace(project.DefaultQuotaRef) != "" {
		var quota AdminResource
		if err := db.First(&quota, "kind = ? AND id = ?", "quota-policies", project.DefaultQuotaRef).Error; err == nil {
			if costCenter := strings.TrimSpace(stringField(quota.Fields, "cost_center")); costCenter != "" {
				return costCenter
			}
		}
	}
	if strings.TrimSpace(project.TeamID) != "" {
		return project.TeamID
	}
	if strings.TrimSpace(project.ID) != "" {
		return "project:" + project.ID
	}
	return "unknown"
}

func normalizeBillingPeriod(period string, now time.Time) string {
	period = strings.TrimSpace(period)
	if period == "" {
		return now.UTC().Format("2006-01")
	}
	if len(period) >= 7 {
		return period[:7]
	}
	return now.UTC().Format("2006-01")
}

func periodStart(period string) time.Time {
	t, err := time.Parse("2006-01", period)
	if err != nil {
		t, _ = time.Parse("2006-01", time.Now().UTC().Format("2006-01"))
	}
	return t.UTC()
}

func periodEnd(period string) time.Time {
	return periodStart(period).AddDate(0, 1, 0)
}

func defaultInvoiceNote(period string, costCenter string, amount float64) string {
	return fmt.Sprintf("TokenHub %s AI 用量内部结算，成本中心 %s，金额 USD %.4f。", period, costCenter, roundMoney(amount))
}

func roundMoney(value float64) float64 {
	return math.Round(value*10000) / 10000
}

func sumFloatMap(items map[string]float64) float64 {
	var total float64
	for _, value := range items {
		total += value
	}
	return total
}

func deleteGeneratedResourcesByPeriod(tx *gorm.DB, kind string, period string) error {
	var items []AdminResource
	if err := tx.Where("kind = ?", kind).Find(&items).Error; err != nil {
		return err
	}
	for _, item := range items {
		if stringField(item.Fields, "period") != period {
			continue
		}
		if generated := strings.TrimSpace(stringField(item.Fields, "generated_by")); generated != "tokenhub" {
			continue
		}
		if err := tx.Delete(&item).Error; err != nil {
			return err
		}
	}
	return nil
}

func updateBudgetsFromUsage(tx *gorm.DB, period string, costCenterTotals map[string]float64, projectTotals map[string]float64, teamTotals map[string]float64) error {
	var budgets []AdminResource
	if err := tx.Where("kind = ? AND status = ?", "budgets", StatusActive).Find(&budgets).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, budget := range budgets {
		scope := strings.ToLower(strings.TrimSpace(stringField(budget.Fields, "scope")))
		scopeID := strings.TrimSpace(stringField(budget.Fields, "scope_id"))
		switch scope {
		case "cost_center", "cost-center":
			if scopeID == "" {
				scopeID = strings.TrimSpace(stringField(budget.Fields, "cost_center"))
			}
		case "project":
			if scopeID == "" {
				scopeID = strings.TrimSpace(stringField(budget.Fields, "project_id"))
			}
		case "team":
			if scopeID == "" {
				scopeID = strings.TrimSpace(stringField(budget.Fields, "team_id"))
			}
		default:
			continue
		}
		if scopeID == "" {
			continue
		}
		budgetPeriod := normalizeBillingPeriod(stringField(budget.Fields, "period_ref"), now)
		if budgetPeriod != period && strings.TrimSpace(stringField(budget.Fields, "period_ref")) != "" {
			continue
		}
		amount := float64Field(budget.Fields, "amount_usd")
		used := budgetUsedByScope(scope, scopeID, costCenterTotals, projectTotals, teamTotals)
		budget.Fields["used_usd"] = roundMoney(used)
		budget.Fields["remaining_usd"] = roundMoney(amount - used)
		budget.Fields["usage_percent"] = float64(0)
		if amount > 0 {
			budget.Fields["usage_percent"] = roundMoney(used / amount * 100)
		}
		budget.Fields["last_calculated_period"] = period
		budget.UpdatedAt = now
		if err := tx.Save(&budget).Error; err != nil {
			return err
		}
		warnPercent := float64Field(budget.Fields, "warn_percent")
		if warnPercent <= 0 {
			warnPercent = 80
		}
		if amount > 0 && used/amount*100 >= warnPercent {
			if err := tx.Create(&AlertEvent{
				ID:         NewID("alt"),
				ScopeType:  "budget",
				ScopeID:    budget.ID,
				Severity:   "warning",
				Code:       "budget_warn_threshold",
				Message:    fmt.Sprintf("Budget %s reached %.2f%% for %s", budget.Name, used/amount*100, period),
				ResourceID: scopeID,
				CreatedAt:  now,
			}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func budgetUsedByScope(scope string, scopeID string, costCenterTotals map[string]float64, projectTotals map[string]float64, teamTotals map[string]float64) float64 {
	switch scope {
	case "cost_center", "cost-center":
		return costCenterTotals[scopeID]
	case "project":
		return projectTotals[scopeID]
	case "team":
		return teamTotals[scopeID]
	default:
		return 0
	}
}

func createAdminUser(db *gorm.DB, user AdminUser, password string) (AdminUser, error) {
	now := time.Now().UTC()
	if user.ID == "" {
		user.ID = NewID("usr")
	}
	if user.Username == "" {
		user.Username = user.Email
	}
	if user.Email == "" {
		return AdminUser{}, NewHTTPError(400, "invalid_admin_user", "email is required")
	}
	if user.Name == "" {
		user.Name = user.Username
	}
	if user.Role == "" {
		user.Role = "user"
	}
	if user.Status == "" {
		user.Status = StatusActive
	}
	user.TeamIDs = normalizedTeamIDs(user.TeamID, user.TeamIDs)
	if password == "" && user.PasswordHash == "" {
		return AdminUser{}, NewHTTPError(400, "invalid_admin_user", "password is required")
	}
	var count int64
	if err := db.Model(&AdminUser{}).
		Where("username = ? OR email = ?", user.Username, user.Email).
		Count(&count).Error; err != nil {
		return AdminUser{}, err
	}
	if count > 0 {
		return AdminUser{}, NewHTTPError(409, "admin_user_conflict", "Username or email already exists")
	}
	if user.PasswordHash == "" {
		passwordHash, err := hashPassword(password)
		if err != nil {
			return AdminUser{}, err
		}
		user.PasswordHash = passwordHash
	}
	if user.CreatedAt.IsZero() {
		user.CreatedAt = now
	}
	user.UpdatedAt = now
	if err := db.Create(&user).Error; err != nil {
		return AdminUser{}, writeConflict(err, "admin_user_conflict", "Username or email already exists")
	}
	return publicAdminUser(user), nil
}
