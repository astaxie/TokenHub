package server

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestAsyncQuotaScopeBatchAmbiguityPreservesRedisReservations(t *testing.T) {
	for _, kind := range []string{"response", "cancelled-response", "image"} {
		t.Run(kind, func(t *testing.T) {
			store, _, key := newRedisBillingTestStore(t)
			now := time.Now().UTC()
			expired := now.Add(-time.Minute)
			const userID, tenantID = "batch-user", "batch-tenant"
			legacyID := userQuotaBucketKey(userID)
			scopedID := userQuotaBucketKey(userID, tenantID)
			if err := store.db.Table("schema_migrations").Where("version = ?", 14).Update("applied_at", "").Error; err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{key.ID, legacyID, scopedID} {
				for _, period := range []struct{ scope, bucket string }{{"day", dayBucket(now)}, {"month", monthBucket(now)}} {
					if err := store.db.Create(&QuotaBucket{KeyID: id, Scope: period.scope, Bucket: period.bucket, AttributedUserID: userID, QuotaCounter: QuotaCounter{Requests: 2, TotalTokens: 14}}).Error; err != nil {
						t.Fatal(err)
					}
				}
				if err := store.billingRedis.client.HSet(context.Background(), redisBillingMinuteKey(id, minuteBucket(now)), "requests", 2, "tokens", 14).Err(); err != nil {
					t.Fatal(err)
				}
			}
			for _, suffix := range []string{"a", "b"} {
				requestID := "batch-request-" + suffix
				var cancelRequestedAt *time.Time
				if kind == "cancelled-response" {
					cancelRequestedAt = &now
				}
				var job any = &ResponseJob{ID: "batch-job-" + suffix, APIKeyID: key.ID, RequestID: requestID, TenantExternalID: tenantID, AttributedUserID: userID, Status: responseJobStatusRunning, Phase: responseJobPhaseAdmitted, UserQuotaEnabled: true, ReservedTokens: 7, AdmittedAt: &now, LeaseExpiresAt: &expired, CancelRequestedAt: cancelRequestedAt, RedisBillingAdmitted: true, RedisKeyLeaseHeld: true, RedisUserLeaseHeld: true, MinuteRequestHeld: true, UserMinuteRequestHeld: true, TokenLimitBucket: minuteBucket(now), UserTokenLimitBucket: minuteBucket(now)}
				if kind == "image" {
					job = &ImageJob{ID: "batch-job-" + suffix, APIKeyID: key.ID, RequestID: requestID, TenantExternalID: tenantID, AttributedUserID: userID, Status: imageJobStatusQueued, UserQuotaEnabled: true, ReservedTokens: 7, AdmittedAt: &now, RedisBillingAdmitted: true, RedisKeyLeaseHeld: true, RedisUserLeaseHeld: true, MinuteRequestHeld: true, UserMinuteRequestHeld: true, TokenLimitBucket: minuteBucket(now), UserTokenLimitBucket: minuteBucket(now)}
				}
				if err := store.db.Create(job).Error; err != nil {
					t.Fatal(err)
				}
				if err := store.billingRedis.client.ZAdd(context.Background(), redisBillingLeaseKey("api_key", key.ID), redis.Z{Score: float64(now.Add(time.Minute).UnixMilli()), Member: requestID}).Err(); err != nil {
					t.Fatal(err)
				}
			}
			// Only A has request-specific evidence. B retains two SQL candidates.
			for _, lease := range []struct{ id, request string }{{legacyID, "batch-request-a"}, {scopedID, "unrelated-request"}} {
				if err := store.billingRedis.client.ZAdd(context.Background(), redisBillingLeaseKey("user", lease.id), redis.Z{Score: float64(now.Add(time.Minute).UnixMilli()), Member: userConcurrencyLeaseID(lease.request)}).Err(); err != nil {
					t.Fatal(err)
				}
			}
			before := asyncQuotaScopeRedisSnapshot(t, store.billingRedis.client)
			for attempt := 0; attempt < 2; attempt++ {
				var err error
				if kind == "image" {
					_, err = store.FailUnfinishedImageJobs("restarted", "restart")
				} else {
					_, _, _, err = store.RecoverResponseJobs(time.Minute)
				}
				if !errors.Is(err, errAsyncJobQuotaScopeAmbiguous) {
					t.Fatalf("recovery attempt %d should stop on B's scope, got %v", attempt, err)
				}
				if after := asyncQuotaScopeRedisSnapshot(t, store.billingRedis.client); !reflect.DeepEqual(before, after) {
					t.Fatalf("ambiguous batch changed Redis reservations on attempt %d: before=%v after=%v", attempt, before, after)
				}
			}
		})
	}
}

func asyncQuotaScopeRedisSnapshot(t *testing.T, client *redis.Client) map[string]any {
	t.Helper()
	ctx := context.Background()
	keys, err := client.Keys(ctx, redisBillingKeyPrefix+"*").Result()
	if err != nil {
		t.Fatal(err)
	}
	snapshot := make(map[string]any, len(keys))
	for _, key := range keys {
		kind, err := client.Type(ctx, key).Result()
		if err != nil {
			t.Fatal(err)
		}
		var value any
		switch kind {
		case "hash":
			value, err = client.HGetAll(ctx, key).Result()
		case "zset":
			value, err = client.ZRangeWithScores(ctx, key, 0, -1).Result()
		case "string":
			value, err = client.Get(ctx, key).Result()
		default:
			t.Fatalf("unexpected Redis fixture type %q for %q", kind, key)
		}
		if err != nil {
			t.Fatal(err)
		}
		snapshot[key] = value
	}
	return snapshot
}

func TestAsyncQuotaScopeRecoverySkipsNonRefundableResponse(t *testing.T) {
	store := NewMemoryStore()
	now := time.Now().UTC()
	expired := now.Add(-time.Minute)
	const userID, tenantID = "dispatched-user", "dispatched-tenant"
	if err := store.db.Table("schema_migrations").Where("version = ?", 14).Update("applied_at", "").Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{userQuotaBucketKey(userID), userQuotaBucketKey(userID, tenantID)} {
		for _, period := range []struct{ scope, bucket string }{{"day", dayBucket(now)}, {"month", monthBucket(now)}} {
			if err := store.db.Create(&QuotaBucket{KeyID: id, Scope: period.scope, Bucket: period.bucket, AttributedUserID: userID, QuotaCounter: QuotaCounter{Requests: 1, TotalTokens: 7}}).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	job := ResponseJob{ID: "dispatched-job", RequestID: "dispatched-request", TenantExternalID: tenantID, AttributedUserID: userID, Status: responseJobStatusRunning, Phase: responseJobPhaseDispatched, UserQuotaEnabled: true, ReservedTokens: 7, AdmittedAt: &now, LeaseExpiresAt: &expired}
	if err := store.db.Create(&job).Error; err != nil {
		t.Fatal(err)
	}
	requeued, failed, cancelled, err := store.RecoverResponseJobs(time.Minute)
	if err != nil || requeued != 0 || failed != 1 || cancelled != 0 {
		t.Fatalf("non-refundable response recovery = (%d, %d, %d, %v)", requeued, failed, cancelled, err)
	}
}
