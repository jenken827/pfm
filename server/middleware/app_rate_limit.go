package middleware

import (
	"sync"
	"time"
)

// 应用接口的默认限频：突发 600，持续 20ms/个（约 50 rps）。
//
// 为什么按凭据而不是按 IP：应用是服务端到服务端，一个业务应用的几百个用户共用同一个出口 IP，
// 按 IP 限频会把「正常量」当成攻击；按凭据限频既不影响别人，也能挡住业务侧的死循环重试。
const (
	defaultAppBurst      = 600
	defaultAppRefill     = 20 * time.Millisecond
	appLimiterSweepAfter = 10 * time.Minute
	appLimiterMaxEntries = 256
)

// appBucket 一个凭据的令牌桶 + 最近使用时间（供惰性清理）
type appBucket struct {
	bucket   *TokenBucket
	lastUsed time.Time
}

// AppRateLimiter 按应用凭据 id 分桶限频（并发安全）
type AppRateLimiter struct {
	mu        sync.Mutex
	buckets   map[uint32]*appBucket
	burst     int
	refill    time.Duration
	lastSweep time.Time
}

// NewAppRateLimiter 创建限频器；参数 <= 0 时用默认值
func NewAppRateLimiter(burst int, refill time.Duration) *AppRateLimiter {
	if burst <= 0 {
		burst = defaultAppBurst
	}
	if refill <= 0 {
		refill = defaultAppRefill
	}
	return &AppRateLimiter{
		buckets:   make(map[uint32]*appBucket),
		burst:     burst,
		refill:    refill,
		lastSweep: time.Now(),
	}
}

// Allow 该凭据当前是否还能发请求（消耗一个令牌）
func (l *AppRateLimiter) Allow(credentialID uint32) bool {
	now := time.Now()
	l.mu.Lock()
	entry, ok := l.buckets[credentialID]
	if !ok {
		entry = &appBucket{bucket: NewTokenBucket(l.burst, l.refill)}
		l.buckets[credentialID] = entry
	}
	entry.lastUsed = now
	l.sweepLocked(now)
	l.mu.Unlock()
	return entry.bucket.Allow()
}

// sweepLocked 桶数超过阈值时清掉长时间不用的凭据，避免撤销的凭据把 map 撑大
func (l *AppRateLimiter) sweepLocked(now time.Time) {
	if len(l.buckets) <= appLimiterMaxEntries || now.Sub(l.lastSweep) < appLimiterSweepAfter {
		return
	}
	for id, entry := range l.buckets {
		if now.Sub(entry.lastUsed) > appLimiterSweepAfter {
			delete(l.buckets, id)
		}
	}
	l.lastSweep = now
}
