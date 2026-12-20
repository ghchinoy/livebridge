// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIPRateLimiterClientIPMultipleXForwardedForHeaders(t *testing.T) {
	t.Run("spoofed first header with appended real client IP", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "10.0.0.5:1234"
		req.Header.Add("X-Forwarded-For", "198.51.100.1")
		req.Header.Add("X-Forwarded-For", "203.0.113.50")

		behindOneProxy := NewIPRateLimiter(RateLimitConfig{
			TrustProxyHeaders: true,
			TrustedProxyHops:  1,
		})
		if got := behindOneProxy.ClientIP(req); got != "203.0.113.50" {
			t.Fatalf("expected rightmost IP from appended XFF header, got %q", got)
		}

		behindTwoProxies := NewIPRateLimiter(RateLimitConfig{
			TrustProxyHeaders: true,
			TrustedProxyHops:  2,
		})
		if got := behindTwoProxies.ClientIP(req); got != "198.51.100.1" {
			t.Fatalf("expected 2nd-from-right IP across XFF headers, got %q", got)
		}

		direct := NewIPRateLimiter(RateLimitConfig{TrustProxyHeaders: false})
		if got := direct.ClientIP(req); got != "10.0.0.5" {
			t.Fatalf("expected RemoteAddr when TrustProxyHeaders=false, got %q", got)
		}
	})

	t.Run("empty first header followed by real client IP header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "10.0.0.5:1234"
		req.Header.Add("X-Forwarded-For", "")
		req.Header.Add("X-Forwarded-For", "   ")
		req.Header.Add("X-Forwarded-For", "203.0.113.50")

		lim := NewIPRateLimiter(RateLimitConfig{
			TrustProxyHeaders: true,
			TrustedProxyHops:  1,
		})
		if got := lim.ClientIP(req); got != "203.0.113.50" {
			t.Fatalf("expected real client IP after empty XFF headers, got %q", got)
		}
	})

	t.Run("comma-separated entries across multiple headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "10.0.0.5:1234"
		req.Header.Add("X-Forwarded-For", "198.51.100.1, 198.51.100.2")
		req.Header.Add("X-Forwarded-For", "::ffff:203.0.113.50, 10.1.2.3")

		behindOneProxy := NewIPRateLimiter(RateLimitConfig{
			TrustProxyHeaders: true,
			TrustedProxyHops:  1,
		})
		if got := behindOneProxy.ClientIP(req); got != "10.1.2.3" {
			t.Fatalf("expected rightmost IP across multi-header chain, got %q", got)
		}

		behindTwoProxies := NewIPRateLimiter(RateLimitConfig{
			TrustProxyHeaders: true,
			TrustedProxyHops:  2,
		})
		if got := behindTwoProxies.ClientIP(req); got != "203.0.113.50" {
			t.Fatalf("expected unmapped 2nd-from-right IP across multi-header chain, got %q", got)
		}
	})
}

func TestIPRateLimiterMiddlewareBlocksMultiHeaderXFFBypass(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	lim := NewIPRateLimiter(RateLimitConfig{
		RequestsPerMinute: 60,
		Burst:             1,
		TrustProxyHeaders: true,
		TrustedProxyHops:  1,
		Now:               func() time.Time { return now },
	})
	handler := lim.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// First request: spoofed first X-Forwarded-For header + real client IP appended by proxy.
	req1 := httptest.NewRequest(http.MethodGet, "/", nil)
	req1.RemoteAddr = "10.0.0.5:1234"
	req1.Header.Add("X-Forwarded-For", "198.51.100.1")
	req1.Header.Add("X-Forwarded-For", "203.0.113.50")
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first request: expected 200 OK, got %d", rec1.Code)
	}

	// Second request: attacker rotates the first X-Forwarded-For header while proxy appends
	// the same real client IP. Rate limiter must still bucket by 203.0.113.50 and return 429.
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.RemoteAddr = "10.0.0.5:1235"
	req2.Header.Add("X-Forwarded-For", "198.51.100.2")
	req2.Header.Add("X-Forwarded-For", "203.0.113.50")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("second request with rotated spoofed XFF header: expected 429 Too Many Requests, got %d", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 response")
	}

	// Third request over an actual HTTP server with multiple wire X-Forwarded-For headers.
	srv := httptest.NewServer(handler)
	defer srv.Close()

	req3, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("http.NewRequest: %v", err)
	}
	req3.Header.Add("X-Forwarded-For", "198.51.100.3")
	req3.Header.Add("X-Forwarded-For", "203.0.113.50")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatalf("http.DefaultClient.Do: %v", err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third wire request with rotated spoofed XFF header: expected 429 Too Many Requests, got %d", resp3.StatusCode)
	}
}
