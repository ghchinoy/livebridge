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

// Command licensecheck verifies that the repository LICENSE file is recognized
// as Apache-2.0 by github.com/google/licensecheck (the detector used by
// pkg.go.dev).
package main

import (
	"fmt"
	"os"

	"github.com/google/licensecheck"
)

const (
	expectedID  = "Apache-2.0"
	minCoverage = 90.0
)

func main() {
	path := "LICENSE"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}

	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "licensecheck: read %s: %v\n", path, err)
		os.Exit(1)
	}

	cov := licensecheck.Scan(data)
	hasExpected := false
	for _, m := range cov.Match {
		if m.ID != expectedID {
			fmt.Fprintf(os.Stderr, "licensecheck: %s matched unexpected license %q (coverage %.1f%%)\n", path, m.ID, cov.Percent)
			os.Exit(1)
		}
		if !m.IsURL {
			hasExpected = true
		}
	}

	if !hasExpected || cov.Percent < minCoverage {
		fmt.Fprintf(os.Stderr, "licensecheck: %s not recognized as %s (coverage %.1f%%, matches %d)\n", path, expectedID, cov.Percent, len(cov.Match))
		os.Exit(1)
	}

	fmt.Printf("LICENSE verified: %s (%.1f%% coverage)\n", expectedID, cov.Percent)
}
