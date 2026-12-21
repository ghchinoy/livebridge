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
