package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestAsyncQuotaScopeUsesRequestLeaseBeforeMigrationClock(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		name := "sql"
		if redisEnabled {
			name = "redis"
		}
		t.Run(name, func(t *testing.T) {
			var store *GormStore
			if redisEnabled {
				store, _, _ = newRedisBillingTestStore(t)
			} else {
				store = NewMemoryStore()
			}
			now := time.Now().UTC()
			job := asyncJobQuotaSnapshot{ID: "lease-job", RequestID: "lease-request", AttributedUserID: "lease-user", TenantExternalID: "lease-tenant", AdmittedAt: &now, UserQuotaEnabled: true, RedisBillingAdmitted: redisEnabled}
			if err := store.db.Table("schema_migrations").Where("version = ?", 14).Update("applied_at", now.Add(-time.Minute).Format(time.RFC3339)).Error; err != nil {
				t.Fatal(err)
			}
			legacyID := userQuotaBucketKey(job.AttributedUserID)
			if redisEnabled {
				if err := store.billingRedis.client.ZAdd(context.Background(), redisBillingLeaseKey("user", legacyID), redis.Z{Score: float64(now.Add(time.Minute).UnixMilli()), Member: userConcurrencyLeaseID(job.RequestID)}).Err(); err != nil {
					t.Fatal(err)
				}
			} else if err := store.db.Create(&InFlightLease{ID: userConcurrencyLeaseID(job.RequestID), ScopeType: "user", ScopeID: legacyID, ExpiresAt: now.Add(time.Minute)}).Error; err != nil {
				t.Fatal(err)
			}
			actual, err := inferAsyncJobUserQuotaID(store.db, store.billingRedis, job)
			if err != nil || actual != legacyID {
				t.Fatalf("request lease scope = %q err=%v, want %q", actual, err, legacyID)
			}
		})
	}
}

func TestAsyncQuotaScopeRequiresUniqueReservationWhenMigrationClockIsRounded(t *testing.T) {
	for _, buckets := range []string{"raw", "scoped", "both", "none"} {
		t.Run(buckets, func(t *testing.T) {
			store := NewMemoryStore()
			now := time.Now().UTC().Truncate(time.Second)
			job := asyncJobQuotaSnapshot{ID: "rounded-job", RequestID: "rounded-request", AttributedUserID: "rounded-user", TenantExternalID: "rounded-tenant", AdmittedAt: &now, ReservedTokens: 7, UserQuotaEnabled: true}
			if err := store.db.Table("schema_migrations").Where("version = ?", 14).Update("applied_at", now.Format(time.RFC3339)).Error; err != nil {
				t.Fatal(err)
			}
			legacyID := userQuotaBucketKey(job.AttributedUserID)
			scopedID := userQuotaBucketKey(job.AttributedUserID, job.TenantExternalID)
			for _, candidate := range []struct{ name, id string }{{"raw", legacyID}, {"scoped", scopedID}} {
				if buckets != candidate.name && buckets != "both" {
					continue
				}
				for _, period := range []struct{ scope, bucket string }{{"day", dayBucket(now)}, {"month", monthBucket(now)}} {
					if err := store.db.Create(&QuotaBucket{KeyID: candidate.id, Scope: period.scope, Bucket: period.bucket, AttributedUserID: job.AttributedUserID, QuotaCounter: QuotaCounter{Requests: 1, TotalTokens: 7}}).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			actual, err := inferAsyncJobUserQuotaID(store.db, nil, job)
			if buckets == "both" || buckets == "none" {
				if !errors.Is(err, errAsyncJobQuotaScopeAmbiguous) {
					t.Fatalf("ambiguous reservation scope = %q err=%v", actual, err)
				}
				return
			}
			expectedID := legacyID
			if buckets == "scoped" {
				expectedID = scopedID
			}
			if err != nil || actual != expectedID {
				t.Fatalf("unique reservation scope = %q err=%v, want %q", actual, err, expectedID)
			}
		})
	}
}

func TestAsyncQuotaScopeAmbiguityLeavesRecoveryCountersUnchanged(t *testing.T) {
	for _, evidence := range []string{"unknown", "post-migration-raw-only", "pre-migration-scoped-only"} {
		t.Run(evidence, func(t *testing.T) {
			for _, image := range []bool{false, true} {
				name := "response"
				if image {
					name = "image"
				}
				t.Run(name, func(t *testing.T) {
					store := NewMemoryStore()
					now := time.Now().UTC()
					expired := now.Add(-time.Minute)
					const userID, tenantID = "ambiguous-user", "ambiguous-tenant"
					appliedAt := ""
					bucketIDs := []string{userQuotaBucketKey(userID), userQuotaBucketKey(userID, tenantID)}
					switch evidence {
					case "post-migration-raw-only":
						appliedAt = now.Add(-time.Minute).Format(time.RFC3339)
						bucketIDs = bucketIDs[:1]
					case "pre-migration-scoped-only":
						appliedAt = now.Add(time.Minute).Format(time.RFC3339)
						bucketIDs = bucketIDs[1:]
					}
					if err := store.db.Table("schema_migrations").Where("version = ?", 14).Update("applied_at", appliedAt).Error; err != nil {
						t.Fatal(err)
					}
					for _, id := range bucketIDs {
						for _, period := range []struct{ scope, bucket string }{{"day", dayBucket(now)}, {"month", monthBucket(now)}} {
							if err := store.db.Create(&QuotaBucket{KeyID: id, Scope: period.scope, Bucket: period.bucket, AttributedUserID: userID, QuotaCounter: QuotaCounter{Requests: 2, TotalTokens: 17}}).Error; err != nil {
								t.Fatal(err)
							}
						}
					}
					var model any = &ResponseJob{ID: "ambiguous-job", APIKeyID: "ambiguous-key", RequestID: "ambiguous-request", TenantExternalID: tenantID, AttributedUserID: userID, Status: responseJobStatusRunning, Phase: responseJobPhaseAdmitted, UserQuotaEnabled: true, ReservedTokens: 7, AdmittedAt: &now, LeaseExpiresAt: &expired}
					if image {
						model = &ImageJob{ID: "ambiguous-job", APIKeyID: "ambiguous-key", RequestID: "ambiguous-request", TenantExternalID: tenantID, AttributedUserID: userID, Status: imageJobStatusQueued, UserQuotaEnabled: true, ReservedTokens: 7, AdmittedAt: &now}
					}
					if err := store.db.Create(model).Error; err != nil {
						t.Fatal(err)
					}
					var err error
					if image {
						_, err = store.FailUnfinishedImageJobs("restarted", "restart")
					} else {
						_, _, _, err = store.RecoverResponseJobs(time.Minute)
					}
					if !errors.Is(err, errAsyncJobQuotaScopeAmbiguous) {
						t.Fatalf("ambiguous recovery should fail without refunds, got %v", err)
					}
					var rows []QuotaBucket
					if err := store.db.Find(&rows).Error; err != nil {
						t.Fatal(err)
					}
					if len(rows) != len(bucketIDs)*2 {
						t.Fatalf("recovery created counters before resolving scope: %+v", rows)
					}
					for _, row := range rows {
						if row.Requests != 2 || row.TotalTokens != 17 || row.TenantExternalID != "" {
							t.Fatalf("ambiguous recovery modified a counter: %+v", row)
						}
					}
				})
			}
		})
	}
}
