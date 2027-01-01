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

package livebridge

import (
	"strings"
	"testing"
)

func TestClientPool_ValidateCredentialsAndSummary(t *testing.T) {
	var nilPool *ClientPool
	if err := nilPool.ValidateCredentials(); err == nil {
		t.Fatal("expected error for nil ClientPool")
	}
	if got := nilPool.BackendSummary(); got != "unconfigured" {
		t.Fatalf("nil BackendSummary = %q, want unconfigured", got)
	}

	emptyGemini := NewGeminiAPIClientPool("", "")
	if err := emptyGemini.ValidateCredentials(); err == nil {
		t.Fatal("expected error for empty Gemini API key")
	}

	validGemini := NewGeminiAPIClientPool("AIza-super-secret-key", "")
	if err := validGemini.ValidateCredentials(); err != nil {
		t.Fatalf("unexpected error for valid Gemini API key: %v", err)
	}
	summary := validGemini.BackendSummary()
	if strings.Contains(summary, "AIza-super-secret-key") {
		t.Fatalf("BackendSummary leaked raw API key: %q", summary)
	}
	if !strings.Contains(summary, "Gemini Developer API") || !strings.Contains(summary, "v1beta") {
		t.Errorf("unexpected Gemini BackendSummary: %q", summary)
	}

	emptyVertex := NewClientPool("", "")
	if err := emptyVertex.ValidateCredentials(); err == nil {
		t.Fatal("expected error for empty Vertex AI project ID")
	}

	validVertex := NewClientPool("my-gcp-project", "")
	if err := validVertex.ValidateCredentials(); err != nil {
		t.Fatalf("unexpected error for valid Vertex AI project ID: %v", err)
	}
	if got := validVertex.BackendSummary(); !strings.Contains(got, "my-gcp-project") {
		t.Errorf("unexpected Vertex BackendSummary: %q", got)
	}
}
