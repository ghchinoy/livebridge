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

package managedagent_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/ghchinoy/livebridge/managedagent"
)

func ExampleValidateSandboxPath() {
	clean, err := managedagent.ValidateSandboxPath("charts/revenue.png")
	if err != nil {
		panic(err)
	}
	fmt.Println("valid:", clean)

	_, err = managedagent.ValidateSandboxPath("../etc/passwd")
	fmt.Println("traversal rejected:", errors.Is(err, managedagent.ErrInvalidSandboxPath))
	// Output:
	// valid: charts/revenue.png
	// traversal rejected: true
}

func ExampleArtifactStore() {
	store := managedagent.NewArtifactStore(4)
	saved := store.Put(managedagent.Artifact{
		ID:       "chart-1",
		JobID:    "job-1",
		Path:     "charts/summary.png",
		MIMEType: "image/png",
		Data:     []byte{0x89, 'P', 'N', 'G'},
	})

	req := httptest.NewRequest(http.MethodGet, "/"+saved.ID, nil)
	rec := httptest.NewRecorder()
	store.Handler().ServeHTTP(rec, req)

	fmt.Println("stored:", store.Len(), "status:", rec.Code)
	fmt.Println("content-type:", rec.Header().Get("Content-Type"))
	fmt.Println("nosniff:", rec.Header().Get("X-Content-Type-Options"))
	// Output:
	// stored: 1 status: 200
	// content-type: image/png
	// nosniff: nosniff
}

func ExampleBuildCredentialEnvironment() {
	env, err := managedagent.BuildCredentialEnvironment(managedagent.CredentialEnvironmentConfig{
		EnvCredentials: map[string]string{
			"GITHUB_TOKEN": "cred-12345",
		},
	})
	if err != nil {
		panic(err)
	}

	fmt.Println("configured:", env != nil)
	// Output:
	// configured: true
}
