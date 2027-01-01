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
	"strings"
	"testing"
)

func TestLoopbackBootstrap_Actionable401HTMLAndPlainText(t *testing.T) {
	lb := NewLoopbackBootstrap(LoopbackBootstrapConfig{
		BootstrapToken: "secret-one-time-token-do-not-leak",
	})
	handler := lb.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Browser request (Accept: text/html) receives actionable HTML recovery hint without leaking the token.
	reqHTML := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/", nil)
	reqHTML.Header.Set("Accept", "text/html,application/xhtml+xml")
	recHTML := httptest.NewRecorder()
	handler.ServeHTTP(recHTML, reqHTML)

	if recHTML.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", recHTML.Code)
	}
	if ct := recHTML.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}
	bodyHTML := recHTML.Body.String()
	if !strings.Contains(bodyHTML, "?bootstrap=...") {
		t.Errorf("HTML 401 body missing bootstrap URL hint: %q", bodyHTML)
	}
	if strings.Contains(bodyHTML, "secret-one-time-token-do-not-leak") {
		t.Fatalf("HTML 401 body leaked secret bootstrap token!")
	}

	// API / plain-text request receives actionable plain-text hint without leaking the token.
	reqAPI := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/status", nil)
	reqAPI.Header.Set("Accept", "application/json")
	recAPI := httptest.NewRecorder()
	handler.ServeHTTP(recAPI, reqAPI)

	if recAPI.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", recAPI.Code)
	}
	bodyAPI := recAPI.Body.String()
	if !strings.Contains(bodyAPI, "?bootstrap=...") {
		t.Errorf("plain-text 401 body missing bootstrap URL hint: %q", bodyAPI)
	}
	if strings.Contains(bodyAPI, "secret-one-time-token-do-not-leak") {
		t.Fatalf("plain-text 401 body leaked secret bootstrap token!")
	}

	// Consumed / invalid bootstrap token surfaces the "already been used" hint.
	reqBad := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/?bootstrap=wrong", nil)
	reqBad.Header.Set("Accept", "text/html")
	recBad := httptest.NewRecorder()
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", recBad.Code)
	}
	if !strings.Contains(recBad.Body.String(), "already been used") {
		t.Errorf("invalid bootstrap 401 missing already-used hint: %q", recBad.Body.String())
	}
}
