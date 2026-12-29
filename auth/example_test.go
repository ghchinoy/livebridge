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

package auth_test

import (
	"errors"
	"fmt"
	"time"

	"github.com/ghchinoy/livebridge/auth"
)

func ExampleTicketStore() {
	store := auth.NewTicketStore(auth.TicketConfig{
		TTL: time.Minute,
	})

	token, _, err := store.Issue(auth.Identity{
		Subject:  "user-42",
		Provider: "iap",
	})
	if err != nil {
		panic(err)
	}

	id, err := store.VerifyAndConsume(token)
	if err != nil {
		panic(err)
	}
	// Tickets preserve the originating Identity.Provider so auth.OwnerKey
	// stays identical across IAP HTTP requests and ticket WebSockets.
	fmt.Println("verified:", id.Subject, id.Provider)

	// Tickets are single-use; replaying the same token is rejected.
	_, err = store.VerifyAndConsume(token)
	fmt.Println("replay rejected:", errors.Is(err, auth.ErrTokenReplayed))
	// Output:
	// verified: user-42 iap
	// replay rejected: true
}

func ExampleHostGuard() {
	guard := auth.NewHostGuard("app.example.com")

	fmt.Println("localhost:", guard.AllowsHost("localhost:8080"))
	fmt.Println("allowed:", guard.AllowsHost("app.example.com"))
	fmt.Println("blocked:", guard.AllowsHost("evil.example"))
	// Output:
	// localhost: true
	// allowed: true
	// blocked: false
}
