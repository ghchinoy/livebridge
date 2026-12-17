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

package interactions

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ghchinoy/livebridge"
)

// TestLiveDuplexSmoke exercises real Live Interactions session creation
// (gemini-live-duplex-1 with store: false), ephemeral auth token minting, and
// token revocation when GEMINI_LIVE_SMOKE=1 and GEMINI_API_KEY are set.
func TestLiveDuplexSmoke(t *testing.T) {
	if os.Getenv("GEMINI_LIVE_SMOKE") == "" {
		t.Skip("set GEMINI_LIVE_SMOKE=1 to run live Gemini Live Interactions smoke tests")
	}
	apiKey := os.Getenv("GEMINI_API_KEY")
	if apiKey == "" {
		t.Skip("set GEMINI_API_KEY to run live Gemini Live Interactions smoke tests")
	}

	model := os.Getenv("GEMINI_LIVE_DUPLEX_MODEL")
	if model == "" {
		model = ModelDuplex
	}

	req, err := BuildInteractionRequest(livebridge.SessionSpec{
		Mode:              livebridge.ModeAudio,
		Model:             model,
		VoiceName:         "Puck",
		SystemInstruction: "You are a concise test assistant.",
	}, DuplexOptions{
		BackchannelLevel:  LevelLow,
		InterruptionLevel: LevelLow,
	})
	if err != nil {
		t.Fatalf("BuildInteractionRequest(%q) failed: %v", model, err)
	}
	if req.Store {
		t.Fatalf("BuildInteractionRequest(%q) set Store=true, want false", model)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	client := &Client{APIKey: apiKey}

	inter, err := client.Create(ctx, req)
	if err != nil {
		t.Fatalf("Client.Create(%q) failed: %v", model, err)
	}
	if inter.ID == "" {
		t.Fatal("Client.Create() returned empty interaction ID")
	}
	t.Logf("created live interaction (model=%q, status=%q, id_len=%d)", inter.Model, inter.Status, len(inter.ID))

	tok, err := client.MintAuthToken(ctx, inter.ID, 5*time.Minute)
	if err != nil {
		t.Fatalf("Client.MintAuthToken() failed: %v", err)
	}
	if tok.Token == "" {
		t.Fatal("Client.MintAuthToken() returned empty token")
	}

	if err := client.RevokeAuthToken(ctx, inter.ID, tok.Token); err != nil {
		t.Fatalf("Client.RevokeAuthToken() failed: %v", err)
	}
}
