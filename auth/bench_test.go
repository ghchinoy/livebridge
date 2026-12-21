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
	"testing"
	"time"
)

func BenchmarkTicketStore_IssueAndConsume(b *testing.B) {
	store := NewTicketStore(TicketConfig{
		Secret: []byte("benchmark-32-byte-hmac-secret-key"),
		TTL:    time.Minute,
	})
	id := Identity{Subject: "user-1", Email: "dev@example.com", Provider: "iap"}

	b.ReportAllocs()
	for b.Loop() {
		tok, _, err := store.Issue(id)
		if err != nil {
			b.Fatalf("Issue() failed: %v", err)
		}
		if _, err := store.VerifyAndConsume(tok); err != nil {
			b.Fatalf("VerifyAndConsume() failed: %v", err)
		}
	}
}

func BenchmarkTicketStore_Issue_10kExpiredBurst(b *testing.B) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	store := NewTicketStore(TicketConfig{
		Secret:     []byte("benchmark-32-byte-hmac-secret-key"),
		TTL:        time.Minute,
		MaxPending: DefaultMaxPendingTickets,
		Now:        func() time.Time { return now },
	})
	id := Identity{Subject: "user-burst", Provider: "iap"}

	// Pre-fill 10,000 tickets and advance the clock past TTL so every Issue()
	// exercises the bounded 64-entry lazy sweep instead of an O(N) mutex stall.
	for range DefaultMaxPendingTickets {
		if _, _, err := store.Issue(id); err != nil {
			b.Fatalf("seed Issue() failed: %v", err)
		}
	}
	now = now.Add(2 * time.Minute)

	b.ReportAllocs()
	for b.Loop() {
		tok, _, err := store.Issue(id)
		if err != nil {
			b.Fatalf("Issue() during expired burst failed: %v", err)
		}
		// Keep store saturated with expired entries across benchmark iterations.
		if _, err := store.VerifyAndConsume(tok); err != nil {
			b.Fatalf("VerifyAndConsume() failed: %v", err)
		}
	}
}

func BenchmarkIPRateLimiter_Allow(b *testing.B) {
	rl := NewIPRateLimiter(RateLimitConfig{
		RequestsPerMinute: 1_000_000_000,
		Burst:             1_000_000_000,
	})

	b.ReportAllocs()
	for b.Loop() {
		if allowed, _ := rl.Allow("127.0.0.1"); !allowed {
			b.Fatal("Allow() unexpectedly denied under high burst limit")
		}
	}
}
