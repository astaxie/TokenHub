package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestQuotaLegacyAsyncRecoveryPreservesOtherUserTraffic(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		for _, kind := range []string{"response", "cancelled_response", "image"} {
			name := "sql/" + kind
			if redisEnabled {
				name = "redis/" + kind
			}
			t.Run(name, func(t *testing.T) {
				var store *GormStore
				if redisEnabled {
					store, _, _ = newRedisBillingTestStore(t)
				} else {
					store = NewMemoryStore()
				}
				project := store.CreateProject(Project{ID: "legacy-project", OwnerUserID: "legacy-user", Status: StatusActive})
				key, _, err := store.CreateAPIKey(project.ID, APIKey{ID: "legacy-key", TenantExternalID: "legacy-tenant", Status: StatusActive}, "legacy-secret")
				if err != nil {
					t.Fatal(err)
				}
				now := time.Now().UTC().Add(-2 * time.Minute)
				expired := now.Add(-time.Minute)
				var cancelRequestedAt *time.Time
				expectedRequests := int64(2)
				if kind == "cancelled_response" {
					cancelRequestedAt = &now
					expectedRequests = 3
				}
				legacyID := userQuotaBucketKey("legacy-user")
				scopedID := userQuotaBucketKey("legacy-user", "legacy-tenant")
				periods := []struct{ scope, bucket string }{{"minute", minuteBucket(now)}, {"day", dayBucket(now)}, {"month", monthBucket(now)}}
				for _, period := range periods {
					for _, row := range []QuotaBucket{
						{KeyID: legacyID, Scope: period.scope, Bucket: period.bucket, AttributedUserID: "legacy-user", QuotaCounter: QuotaCounter{Requests: 3, TotalTokens: 17}},
						{KeyID: scopedID, Scope: period.scope, Bucket: period.bucket, AttributedUserID: "legacy-user", TenantExternalID: "legacy-tenant", QuotaCounter: QuotaCounter{Requests: 2, TotalTokens: 20}},
						{KeyID: key.ID, Scope: period.scope, Bucket: period.bucket, AttributedUserID: unattributedQuotaUserID, QuotaCounter: QuotaCounter{Requests: 1, TotalTokens: 7}},
					} {
						if err := store.db.Create(&row).Error; err != nil {
							t.Fatal(err)
						}
					}
				}
				if redisEnabled {
					for _, id := range []string{key.ID, legacyID, scopedID} {
						requests, tokens := 1, 7
						if id == legacyID {
							requests, tokens = 3, 17
						}
						if id == scopedID {
							requests, tokens = 2, 20
						}
						if err := store.billingRedis.client.HSet(context.Background(), redisBillingMinuteKey(id, minuteBucket(now)), "requests", requests, "tokens", tokens).Err(); err != nil {
							t.Fatal(err)
						}
					}
					for _, id := range []string{legacyID, scopedID} {
						if err := store.billingRedis.client.ZAdd(context.Background(), redisBillingLeaseKey("user", id), redis.Z{Score: float64(now.Add(time.Minute).UnixMilli()), Member: userConcurrencyLeaseID("legacy-request")}).Err(); err != nil {
							t.Fatal(err)
						}
					}
				}
				if kind == "image" {
					err = store.db.Create(&ImageJob{ID: "legacy-image", ProjectID: project.ID, APIKeyID: key.ID, TenantExternalID: "legacy-tenant", AttributedUserID: "legacy-user", RequestID: "legacy-request", Status: imageJobStatusQueued, UserQuotaEnabled: true, UserMinuteRequestHeld: true, UserTokenLimitBucket: minuteBucket(now), MinuteRequestHeld: true, TokenLimitBucket: minuteBucket(now), ReservedTokens: 7, AdmittedAt: &now, RedisBillingAdmitted: redisEnabled, RedisUserLeaseHeld: redisEnabled}).Error
				} else {
					err = store.db.Create(&ResponseJob{ID: "legacy-response", ProjectID: project.ID, APIKeyID: key.ID, TenantExternalID: "legacy-tenant", AttributedUserID: "legacy-user", RequestID: "legacy-request", Status: responseJobStatusRunning, Phase: responseJobPhaseAdmitted, UserQuotaEnabled: true, UserMinuteRequestHeld: true, UserTokenLimitBucket: minuteBucket(now), MinuteRequestHeld: true, TokenLimitBucket: minuteBucket(now), ReservedTokens: 7, AdmittedAt: &now, LeaseExpiresAt: &expired, CancelRequestedAt: cancelRequestedAt, RedisBillingAdmitted: redisEnabled, RedisUserLeaseHeld: redisEnabled}).Error
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := backfillQuotaBucketTenant(store.db); err != nil {
					t.Fatal(err)
				}
				if err := backfillAsyncJobTenantAttribution(store.db); err != nil {
					t.Fatal(err)
				}
				if kind == "image" {
					_, err = store.FailUnfinishedImageJobs("restarted", "restart")
				} else {
					_, _, _, err = store.RecoverResponseJobs(time.Minute)
				}
				if err != nil {
					t.Fatal(err)
				}
				for _, period := range periods {
					if redisEnabled && period.scope == "minute" {
						continue
					}
					var legacy, scoped QuotaBucket
					if err := store.db.First(&legacy, "key_id = ? AND scope = ?", legacyID, period.scope).Error; err != nil {
						t.Fatal(err)
					}
					if err := store.db.First(&scoped, "key_id = ? AND scope = ?", scopedID, period.scope).Error; err != nil {
						t.Fatal(err)
					}
					if legacy.Requests != expectedRequests || legacy.TotalTokens != 10 || legacy.TenantExternalID != "" {
						t.Fatalf("legacy %s bucket changed unrelated local traffic: %+v", period.scope, legacy)
					}
					if scoped.Requests != 2 || scoped.TotalTokens != 20 {
						t.Fatalf("scoped %s bucket changed unrelated tenant traffic: %+v", period.scope, scoped)
					}
				}
				if redisEnabled {
					for _, expected := range []struct {
						id               string
						requests, tokens int64
					}{{legacyID, expectedRequests, 10}, {scopedID, 2, 20}} {
						actual, err := store.billingRedis.minuteCounter(context.Background(), expected.id, minuteBucket(now))
						if err != nil {
							t.Fatal(err)
						}
						if actual.Requests != expected.requests || actual.TotalTokens != expected.tokens {
							t.Fatalf("Redis user %s counter = %+v", expected.id, actual)
						}
					}
					if n := store.billingRedis.client.ZCard(context.Background(), redisBillingLeaseKey("user", legacyID)).Val(); n != 0 {
						t.Fatalf("legacy user lease remains: %d", n)
					}
					if n := store.billingRedis.client.ZCard(context.Background(), redisBillingLeaseKey("user", scopedID)).Val(); n != 1 {
						t.Fatalf("unrelated tenant user lease removed: %d", n)
					}
				}
			})
		}
	}
}

func TestQuotaBackfillPreservesAdmittedUserAttribution(t *testing.T) {
	store := NewMemoryStore()
	project := store.CreateProject(Project{ID: "pinned-project", Status: StatusActive})
	key, _, err := store.CreateAPIKey(project.ID, APIKey{ID: "pinned-key", TenantExternalID: "pinned-tenant", OwnerUserID: "new-owner", ManagedBy: gatewayModelAccessKeyManagedBy, PrincipalType: "user", PrincipalExternalID: "pinned-principal", Status: StatusActive}, "pinned-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&GatewayManagedUser{ExternalPrincipalID: "pinned-principal", AdminUserID: "new-owner"}).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, fixture := range []struct {
		id, userID string
		admittedAt *time.Time
	}{{"queued", "original-owner", nil}, {"admitted", "original-owner", &now}, {"missing", "", &now}} {
		for _, model := range []any{
			&ResponseJob{ID: fixture.id, APIKeyID: key.ID, ProjectID: project.ID, AttributedUserID: fixture.userID, AdmittedAt: fixture.admittedAt},
			&ImageJob{ID: fixture.id, APIKeyID: key.ID, ProjectID: project.ID, AttributedUserID: fixture.userID, AdmittedAt: fixture.admittedAt},
		} {
			if err := store.db.Create(model).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := backfillAsyncJobTenantAttribution(store.db); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"response_jobs", "image_jobs"} {
		for _, expected := range []struct{ id, userID string }{{"admitted", "original-owner"}, {"queued", "new-owner"}, {"missing", "new-owner"}} {
			var userID string
			if err := store.db.Table(table).Select("attributed_user_id").Where("id = ?", expected.id).Scan(&userID).Error; err != nil {
				t.Fatal(err)
			}
			if userID != expected.userID {
				t.Fatalf("%s %s attribution = %q, want %q", table, expected.id, userID, expected.userID)
			}
		}
	}
}

func TestQuotaAsyncAdmissionsPersistUserBucket(t *testing.T) {
	testQuotaAsyncAdmissionUserBucket(t, false)
}

func TestQuotaTenantAdmissionsRecoverWithoutScopeSnapshot(t *testing.T) {
	testQuotaAsyncAdmissionUserBucket(t, true)
}

func testQuotaAsyncAdmissionUserBucket(t *testing.T, clearSnapshot bool) {
	t.Helper()
	for _, redisEnabled := range []bool{false, true} {
		for _, image := range []bool{false, true} {
			name := "sql/response"
			if redisEnabled {
				name = "redis/response"
			}
			if image {
				name += "/image"
			}
			t.Run(name, func(t *testing.T) {
				var store *GormStore
				var project Project
				var key APIKey
				if redisEnabled {
					store, project, key = newRedisBillingTestStore(t)
				} else {
					store, project, key, _ = setupUserQuotaTest(t, map[string]any{})
					store.AddModel(Model{Name: "redis-billing-model", Status: StatusActive})
				}
				const userID, tenantID = "snapshot-user", "snapshot-tenant"
				if clearSnapshot {
					if err := store.db.Table("schema_migrations").Where("version = ?", 14).Update("applied_at", time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)).Error; err != nil {
						t.Fatal(err)
					}
				}
				if err := store.db.Model(&APIKey{}).Where("id = ?", key.ID).Updates(map[string]any{"owner_user_id": userID, "tenant_external_id": tenantID}).Error; err != nil {
					t.Fatal(err)
				}
				key, _ = store.GetAPIKey(key.ID)
				store.CreateResource("quota-policies", AdminResource{ID: "snapshot-policy", Status: StatusActive, Fields: map[string]any{"scope": "user", "scope_id": userID, "tenant_external_id": tenantID, "daily_tokens": 100}})
				now := time.Now().UTC()
				if err := store.db.Create(&QuotaBucket{KeyID: userQuotaBucketKey(userID), Scope: "day", Bucket: dayBucket(now), AttributedUserID: userID, QuotaCounter: QuotaCounter{Requests: 2, TotalTokens: 10}}).Error; err != nil {
					t.Fatal(err)
				}
				expectedID := userQuotaBucketKey(userID, tenantID)
				if image {
					job, _, err := store.CreateImageJobWithAdmission(context.Background(), project, key, "redis-billing-model", 7, ImageJob{Status: imageJobStatusQueued}, "snapshot prompt")
					if err != nil {
						t.Fatal(err)
					}
					persisted, ok := store.GetImageJob(job.ID)
					if !ok || persisted.UserQuotaID != expectedID {
						t.Fatalf("persisted image admission bucket = %q, want %q", persisted.UserQuotaID, expectedID)
					}
					if clearSnapshot {
						if err := store.db.Model(&ImageJob{}).Where("id = ?", job.ID).Update("user_quota_id", nil).Error; err != nil {
							t.Fatal(err)
						}
					}
					if _, err := store.FailUnfinishedImageJobs("restarted", "restart"); err != nil {
						t.Fatal(err)
					}
				} else {
					job, err := store.CreateResponseJob(ResponseJob{ProjectID: project.ID, APIKeyID: key.ID, Model: "redis-billing-model"}, []byte(`{"model":"redis-billing-model","input":"snapshot"}`))
					if err != nil {
						t.Fatal(err)
					}
					claimed, ok, err := store.ClaimResponseJob("snapshot-worker", time.Second, time.Minute)
					if err != nil || !ok {
						t.Fatalf("claim response: ok=%v err=%v", ok, err)
					}
					if _, retained, err := store.AdmitResponseJob(context.Background(), job.ID, "snapshot-worker", claimed.LeaseEpoch, key, "redis-billing-model", 7); err != nil || !retained {
						t.Fatalf("admit response: retained=%v err=%v", retained, err)
					}
					var persisted ResponseJob
					if err := store.db.First(&persisted, "id = ?", job.ID).Error; err != nil {
						t.Fatal(err)
					}
					if persisted.UserQuotaID != expectedID {
						t.Fatalf("persisted response admission bucket = %q, want %q", persisted.UserQuotaID, expectedID)
					}
					if clearSnapshot {
						if err := store.db.Model(&ResponseJob{}).Where("id = ?", job.ID).Update("user_quota_id", nil).Error; err != nil {
							t.Fatal(err)
						}
					}
					if err := store.db.Model(&ResponseJob{}).Where("id = ?", job.ID).Update("lease_expires_at", now.Add(-time.Minute)).Error; err != nil {
						t.Fatal(err)
					}
					if _, _, _, err := store.RecoverResponseJobs(time.Minute); err != nil {
						t.Fatal(err)
					}
				}
				for _, expected := range []struct {
					id               string
					requests, tokens int64
					tenant           string
				}{{userQuotaBucketKey(userID), 2, 10, ""}, {expectedID, 0, 0, tenantID}} {
					var actual QuotaBucket
					if err := store.db.First(&actual, "key_id = ? AND scope = ?", expected.id, "day").Error; err != nil {
						t.Fatal(err)
					}
					if actual.Requests != expected.requests || actual.TotalTokens != expected.tokens || actual.TenantExternalID != expected.tenant {
						t.Fatalf("post-recovery user bucket = %+v, want %+v", actual, expected)
					}
				}
			})
		}
	}
}

func TestQuotaSQLMinuteUsageWithDailyOnlyPolicy(t *testing.T) {
	store, project, key, _ := setupUserQuotaTest(t, map[string]any{"daily_tokens": 100})
	call, err := store.StartCall(context.Background(), project, key, "user-quota-model", 4)
	if err != nil {
		t.Fatal(err)
	}
	store.FinishCall(call, RouteSelection{}, Usage{TotalTokens: 7}, http.StatusOK, "", "127.0.0.1", "quota-regression-repro")
	usage, _, err := store.GetQuotaPolicyUsage("user", "usr_user_quota")
	if err != nil {
		t.Fatal(err)
	}
	if usage.Minute.TotalTokens != 7 || usage.Minute.Requests != 1 {
		t.Fatalf("completed call should appear in current minute: minute=%+v daily=%+v", usage.Minute, usage.Daily)
	}
}

func TestQuotaRedisUserMinuteUsageWithoutPolicy(t *testing.T) {
	store, project, key := newRedisBillingTestStore(t)
	key, err := store.UpdateAPIKey(key.ID, APIKey{OwnerUserID: "quota-regression-redis-user"})
	if err != nil {
		t.Fatal(err)
	}
	call, err := store.StartCall(context.Background(), project, key, "redis-billing-model", 4)
	if err != nil {
		t.Fatal(err)
	}
	store.FinishCall(call, RouteSelection{}, Usage{TotalTokens: 7}, http.StatusOK, "", "127.0.0.1", "quota-regression-repro")
	usage, _, err := store.GetQuotaPolicyUsage("user", "quota-regression-redis-user")
	if err != nil {
		t.Fatal(err)
	}
	if usage.Minute.TotalTokens != 7 {
		t.Fatalf("minute=%+v daily=%+v", usage.Minute, usage.Daily)
	}
}

func TestQuotaTenantLegacyAdmissionRefund(t *testing.T) {
	store := NewMemoryStore()
	project := store.CreateProject(Project{ID: "quota-regression-legacy-project", OwnerUserID: "quota-regression-user", Status: StatusActive})
	key, _, err := store.CreateAPIKey(project.ID, APIKey{ID: "quota-regression-legacy-key", TenantExternalID: "quota-regression-tenant", Status: StatusActive}, "quota-regression-secret")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	expired := now.Add(-time.Minute)
	for _, period := range []struct{ scope, bucket string }{{"day", dayBucket(now)}, {"month", monthBucket(now)}} {
		if err := store.db.Create(&QuotaBucket{KeyID: "user:quota-regression-user", Scope: period.scope, Bucket: period.bucket, AttributedUserID: "quota-regression-user", QuotaCounter: QuotaCounter{Requests: 1, TotalTokens: 7}}).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.db.Create(&QuotaBucket{KeyID: key.ID, Scope: period.scope, Bucket: period.bucket, AttributedUserID: unattributedQuotaUserID, QuotaCounter: QuotaCounter{Requests: 1}}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := store.db.Create(&ResponseJob{ID: "quota-regression-legacy-response", ProjectID: project.ID, APIKeyID: key.ID, AttributedUserID: "quota-regression-user", RequestID: "quota-regression-legacy-request", Status: responseJobStatusRunning, Phase: responseJobPhaseAdmitted, UserQuotaEnabled: true, ReservedTokens: 7, AdmittedAt: &now, LeaseExpiresAt: &expired}).Error; err != nil {
		t.Fatal(err)
	}
	if err := backfillQuotaBucketTenant(store.db); err != nil {
		t.Fatal(err)
	}
	if err := backfillAsyncJobTenantAttribution(store.db); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.RecoverResponseJobs(time.Minute); err != nil {
		t.Fatal(err)
	}
	var oldBucket QuotaBucket
	if err := store.db.First(&oldBucket, "key_id = ? AND scope = ?", "user:quota-regression-user", "day").Error; err != nil {
		t.Fatal(err)
	}
	if oldBucket.Requests != 0 || oldBucket.TotalTokens != 0 {
		t.Fatalf("legacy reservation not refunded: %+v", oldBucket)
	}
}
