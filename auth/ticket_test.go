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
	"strings"
	"testing"
	"time"
)

func TestNewTicketStoreFromEnv(t *testing.T) {
	t.Run("fails when unset", func(t *testing.T) {
		t.Setenv(EnvTicketHMACSecret, "")
		store, err := NewTicketStoreFromEnv()
		if err == nil {
			t.Fatal("expected error when TICKET_HMAC_SECRET is unset")
		}
		if store != nil {
			t.Fatalf("expected nil store on error, got %+v", store)
		}
		if !strings.Contains(err.Error(), EnvTicketHMACSecret) {
			t.Errorf("error %q should mention %s", err.Error(), EnvTicketHMACSecret)
		}
	})

	t.Run("fails when whitespace only", func(t *testing.T) {
		t.Setenv(EnvTicketHMACSecret, "   \t\n  ")
		store, err := NewTicketStoreFromEnv()
		if err == nil {
			t.Fatal("expected error when TICKET_HMAC_SECRET is whitespace-only")
		}
		if store != nil {
			t.Fatalf("expected nil store on error, got %+v", store)
		}
	})

	t.Run("succeeds when set and signs tickets with env secret", func(t *testing.T) {
		const secret = "super-secret-hmac-key-for-cloud-run-tests"
		t.Setenv(EnvTicketHMACSecret, "  "+secret+"  ")

		store, err := NewTicketStoreFromEnv()
		if err != nil {
			t.Fatalf("NewTicketStoreFromEnv() unexpected error: %v", err)
		}
		if store == nil {
			t.Fatal("NewTicketStoreFromEnv() returned nil store")
		}

		token, _, err := store.Issue(Identity{Subject: "user-42", Email: "dev@example.com"})
		if err != nil {
			t.Fatalf("Issue() failed: %v", err)
		}
		got, err := store.VerifyAndConsume(token)
		if err != nil {
			t.Fatalf("VerifyAndConsume() failed: %v", err)
		}
		if got.Subject != "user-42" || got.Email != "dev@example.com" || got.Provider != "ticket" {
			t.Fatalf("unexpected verified identity: %+v", got)
		}

		// A store with a different secret must reject tokens signed by store.
		other := NewTicketStore(TicketConfig{Secret: []byte("different-secret")})
		token2, _, err := store.Issue(Identity{Subject: "user-99"})
		if err != nil {
			t.Fatalf("Issue() failed: %v", err)
		}
		if _, err := other.VerifyAndConsume(token2); err == nil {
			t.Fatal("expected store with different secret to reject ticket")
		}
	})
}

func TestTicketStore_PreservesOriginatingProviderForOwnerKey(t *testing.T) {
	store := NewTicketStore(TicketConfig{
		Secret: []byte("owner-key-parity-secret"),
		TTL:    time.Minute,
	})

	iapIdentity := Identity{
		Subject:  "accounts.google.com:1042",
		Email:    "alice@example.com",
		Provider: "iap",
	}
	token, _, err := store.Issue(iapIdentity)
	if err != nil {
		t.Fatalf("Issue(iap) failed: %v", err)
	}
	wsIdentity, err := store.VerifyAndConsume(token)
	if err != nil {
		t.Fatalf("VerifyAndConsume(iap) failed: %v", err)
	}
	if wsIdentity.Provider != "iap" {
		t.Fatalf("ticket Provider = %q, want %q", wsIdentity.Provider, "iap")
	}

	httpCtx := WithIdentity(t.Context(), iapIdentity)
	wsCtx := WithIdentity(t.Context(), wsIdentity)
	if OwnerKey(httpCtx) != OwnerKey(wsCtx) {
		t.Fatalf("OwnerKey mismatch across HTTP and WS ticket: http=%q ws=%q", OwnerKey(httpCtx), OwnerKey(wsCtx))
	}
	if OwnerHash(httpCtx) != OwnerHash(wsCtx) {
		t.Fatalf("OwnerHash mismatch across HTTP and WS ticket: http=%q ws=%q", OwnerHash(httpCtx), OwnerHash(wsCtx))
	}
}

func TestTicketStore_BoundedExpiredSweep(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	store := NewTicketStore(TicketConfig{
		Secret:     []byte("bounded-sweep-secret"),
		TTL:        30 * time.Second,
		MaxPending: 500,
		Now:        func() time.Time { return now },
	})

	const total = 200
	tokens := make([]string, total)
	for i := range total {
		tok, _, err := store.Issue(Identity{Subject: "user"})
		if err != nil {
			t.Fatalf("Issue(%d) failed: %v", i, err)
		}
		tokens[i] = tok
	}

	// Expire all 200 tickets simultaneously.
	now = now.Add(60 * time.Second)

	// A single Issue call must sweep at most defaultTicketSweepLimit entries
	// under the mutex rather than doing an unbounded O(N) sweep.
	if _, _, err := store.Issue(Identity{Subject: "fresh"}); err != nil {
		t.Fatalf("Issue(fresh) failed: %v", err)
	}
	store.mu.Lock()
	remainingAfterIssue := len(store.pending)
	store.mu.Unlock()
	wantMin := total - defaultTicketSweepLimit + 1
	if remainingAfterIssue != wantMin {
		t.Errorf("pending map len after 1 Issue = %d, want %d (bounded sweep of %d)",
			remainingAfterIssue, wantMin, defaultTicketSweepLimit)
	}

	// A single VerifyAndConsume on an expired ticket also sweeps at most defaultTicketSweepLimit.
	if _, err := store.VerifyAndConsume(tokens[total-1]); err != ErrTokenExpired {
		t.Fatalf("VerifyAndConsume(expired) err = %v, want %v", err, ErrTokenExpired)
	}
	store.mu.Lock()
	remainingAfterVerify := len(store.pending)
	store.mu.Unlock()
	// tokens[total-1] was removed directly + up to defaultTicketSweepLimit swept from front.
	wantAfterVerify := remainingAfterIssue - 1 - defaultTicketSweepLimit
	if remainingAfterVerify != wantAfterVerify {
		t.Errorf("pending map len after 1 VerifyAndConsume = %d, want %d",
			remainingAfterVerify, wantAfterVerify)
	}

	// PendingCount performs a full sweep and reports only the 1 fresh active ticket.
	if got := store.PendingCount(); got != 1 {
		t.Errorf("PendingCount() = %d, want 1", got)
	}
}
