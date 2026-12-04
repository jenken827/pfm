package middleware

import (
	"testing"
	"time"
)

func TestAppRateLimiterPerCredential(t *testing.T) {
	limiter := NewAppRateLimiter(2, time.Hour) // 桶容量 2，回补极慢
	for i := 0; i < 2; i++ {
		if !limiter.Allow(1) {
			t.Fatalf("第 %d 个请求应当放行", i+1)
		}
	}
	if limiter.Allow(1) {
		t.Fatal("第三个请求应当被限频")
	}
	// 另一个凭据不受影响：按凭据分桶的意义就在这里
	if !limiter.Allow(2) {
		t.Fatal("别的凭据不该被连坐")
	}
}

func TestAppRateLimiterRefills(t *testing.T) {
	limiter := NewAppRateLimiter(1, time.Millisecond)
	if !limiter.Allow(7) {
		t.Fatal("首个请求应当放行")
	}
	if limiter.Allow(7) {
		t.Fatal("桶空时应当拒绝")
	}
	time.Sleep(5 * time.Millisecond)
	if !limiter.Allow(7) {
		t.Fatal("回补后应当放行")
	}
}
