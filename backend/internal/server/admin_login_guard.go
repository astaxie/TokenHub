package server

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Failed admin sign-ins are limited per source address and per account. Only
// failures and in-flight attempts consume budget, and a successful sign-in
// clears the account budget, so ordinary use cannot lock a user out while a
// password guessing loop still stalls.
const (
	adminLoginWindow       = time.Minute
	adminLoginSourceLimit  = 20
	adminLoginAccountLimit = 5
	// Bounds memory if an attacker rotates source addresses faster than the
	// window expires. Existing buckets are never evicted to admit a new one.
	adminLoginMaxBuckets = 10000
)

type adminLoginBucket struct {
	failures       int
	failureExpires time.Time
	inflight       int
	expires        time.Time
	gen            uint64
}

func (b adminLoginBucket) used() int {
	return b.failures + b.inflight
}

// adminLoginLimiter keeps short-lived counters with no background goroutine:
// expired buckets are dropped opportunistically, at most once per window.
type adminLoginLimiter struct {
	mu        sync.Mutex
	buckets   map[string]adminLoginBucket
	nextSweep time.Time
	nextGen   uint64
	// now is overridden by tests so reservations can settle against a
	// controlled clock. Production leaves it nil.
	now func() time.Time
}

func (l *adminLoginLimiter) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func adminLoginKeys(source, identity string) [2]string {
	return [2]string{
		"source:" + HashSecret(source),
		"account:" + HashSecret(strings.ToLower(strings.TrimSpace(identity))),
	}
}

// live returns the bucket after dropping expired failures and empty buckets.
// Reservations extend the reservation window, which may outlive a failure
// recorded earlier. Keeping the two expiries separate prevents a successful
// sign-in behind a shared address from renewing old failures.
func (l *adminLoginLimiter) live(key string, now time.Time) (adminLoginBucket, bool) {
	bucket, ok := l.buckets[key]
	if !ok {
		return adminLoginBucket{}, false
	}
	if !now.Before(bucket.expires) {
		delete(l.buckets, key)
		return adminLoginBucket{}, false
	}
	if bucket.failures > 0 && !now.Before(bucket.failureExpires) {
		bucket.failures = 0
		bucket.failureExpires = time.Time{}
	}
	if bucket.failures == 0 && bucket.inflight == 0 {
		delete(l.buckets, key)
		return adminLoginBucket{}, false
	}
	l.buckets[key] = bucket
	return bucket, true
}

func (l *adminLoginLimiter) sweep(now time.Time) {
	if now.Before(l.nextSweep) {
		return
	}
	for key, bucket := range l.buckets {
		if !now.Before(bucket.expires) {
			delete(l.buckets, key)
		}
	}
	l.nextSweep = now.Add(adminLoginWindow)
}

type adminLoginReservation struct {
	limiter   *adminLoginLimiter
	keys      [2]string
	gens      [2]uint64
	accounted bool
}

// reserve admits the attempt and counts it as in flight before the password
// check, so parallel requests cannot all slip past the threshold at once. A
// non-zero wait means the attempt was rejected instead.
func (l *adminLoginLimiter) reserve(source, identity string, now time.Time) (adminLoginReservation, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = make(map[string]adminLoginBucket)
	}
	l.sweep(now)
	keys := adminLoginKeys(source, identity)
	var gens [2]uint64
	var buckets [2]adminLoginBucket
	var exists [2]bool
	missing := 0
	limits := [2]int{adminLoginSourceLimit, adminLoginAccountLimit}
	for index, key := range keys {
		bucket, ok := l.live(key, now)
		if bucket.used() >= limits[index] {
			return adminLoginReservation{}, bucket.expires.Sub(now)
		}
		buckets[index], exists[index] = bucket, ok
		if !ok {
			missing++
		}
	}
	if len(l.buckets)+missing > adminLoginMaxBuckets {
		return adminLoginReservation{}, adminLoginWindow
	}
	for index, key := range keys {
		bucket := buckets[index]
		if !exists[index] {
			l.nextGen++
			bucket = adminLoginBucket{gen: l.nextGen}
		}
		bucket.inflight++
		bucket.expires = now.Add(adminLoginWindow)
		l.buckets[key] = bucket
		gens[index] = bucket.gen
	}
	return adminLoginReservation{limiter: l, keys: keys, gens: gens, accounted: true}, 0
}

func (r *adminLoginReservation) release() {
	if r.limiter == nil || !r.accounted {
		return
	}
	r.accounted = false
	r.limiter.mu.Lock()
	defer r.limiter.mu.Unlock()
	now := r.limiter.clock()
	for index, key := range r.keys {
		// A reservation settles against the clock, not its start time: a slow
		// attempt must not rewind a bucket that a newer attempt has already
		// extended. Only the generation that admitted the attempt owns a slot,
		// so a replaced bucket keeps its own in-flight count.
		if bucket, ok := r.limiter.live(key, now); ok && bucket.gen == r.gens[index] && bucket.inflight > 0 {
			bucket.inflight--
			r.limiter.buckets[key] = bucket
		}
	}
}

// fail converts the in-flight slot into a failure and restarts both windows
// from now, so pacing attempts just under the limit cannot outlast a counter.
func (r *adminLoginReservation) fail() {
	if r.limiter == nil {
		return
	}
	r.limiter.mu.Lock()
	defer r.limiter.mu.Unlock()
	r.accounted = false
	now := r.limiter.clock()
	for index, key := range r.keys {
		bucket, ok := r.limiter.live(key, now)
		if !ok {
			if len(r.limiter.buckets) >= adminLoginMaxBuckets {
				continue
			}
			r.limiter.nextGen++
			bucket = adminLoginBucket{gen: r.limiter.nextGen}
		} else if bucket.gen == r.gens[index] && bucket.inflight > 0 {
			// Release our own slot before recording the failure. A newer
			// generation keeps its slot; the failure still counts against the
			// live window, otherwise a slow attempt would buy free guesses.
			bucket.inflight--
		}
		bucket.failures++
		bucket.failureExpires = now.Add(adminLoginWindow)
		bucket.expires = now.Add(adminLoginWindow)
		r.limiter.buckets[key] = bucket
	}
}

// succeed clears the account budget while it keeps any other attempt still in
// flight: those reservations stay accounted and will refund or fail normally.
// The source budget keeps its failures, so one working account must not buy
// unlimited attempts against the others.
func (r *adminLoginReservation) succeed() {
	if r.limiter == nil {
		return
	}
	r.limiter.mu.Lock()
	defer r.limiter.mu.Unlock()
	r.accounted = false
	now := r.limiter.clock()
	if bucket, ok := r.limiter.live(r.keys[1], now); ok && bucket.gen == r.gens[1] {
		if bucket.inflight > 0 {
			bucket.inflight--
		}
		bucket.failures = 0
		bucket.failureExpires = time.Time{}
		if bucket.inflight == 0 {
			delete(r.limiter.buckets, r.keys[1])
		} else {
			r.limiter.buckets[r.keys[1]] = bucket
		}
	}
	if bucket, ok := r.limiter.live(r.keys[0], now); ok && bucket.gen == r.gens[0] && bucket.inflight > 0 {
		bucket.inflight--
		r.limiter.buckets[r.keys[0]] = bucket
	}
}

func (s *Server) beginAdminLogin(w http.ResponseWriter, r *http.Request, identity string) (adminLoginReservation, bool) {
	reservation, retryAfter := s.adminLoginLimits.reserve(s.clientIP(r), identity, time.Now())
	if reservation.limiter != nil {
		return reservation, true
	}
	seconds := int((retryAfter + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	err := NewHTTPError(http.StatusTooManyRequests, "login_rate_limited", "Too many failed sign-in attempts; retry later")
	err.Headers = map[string]string{"Retry-After": strconv.Itoa(seconds)}
	writeError(w, r, err)
	return adminLoginReservation{}, false
}
