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

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRunGuardrailProbes_AllPass(t *testing.T) {
	probes := runGuardrailProbes()
	if len(probes) != 7 {
		t.Fatalf("len(probes) = %d, want 7", len(probes))
	}
	for _, p := range probes {
		if !p.Passed {
			t.Errorf("guardrail probe %q failed: %s", p.Name, p.Detail)
		}
	}
}

func TestParseGoBenchmarks_AveragesSamplesAndStripsCPU(t *testing.T) {
	sample := `
goos: darwin
goarch: arm64
BenchmarkTicketStore_IssueAndConsume-10    	  100000	     10000 ns/op	    1024 B/op	      12 allocs/op
BenchmarkTicketStore_IssueAndConsume-10    	  100000	     12000 ns/op	    1024 B/op	      12 allocs/op
BenchmarkSniffMP4-10                       	 1000000	       250.5 ns/op	      64 B/op	       2 allocs/op
PASS
`
	got := parseGoBenchmarks(sample)
	if len(got) != 2 {
		t.Fatalf("len(parseGoBenchmarks) = %d, want 2", len(got))
	}
	if got[0].Name != "BenchmarkTicketStore_IssueAndConsume" || got[0].Samples != 2 || got[0].NsPerOp != 11000 || got[0].BytesPerOp != 1024 || got[0].AllocsPerOp != 12 {
		t.Errorf("got[0] = %+v, want averaged BenchmarkTicketStore_IssueAndConsume", got[0])
	}
	if got[1].Name != "BenchmarkSniffMP4" || got[1].Samples != 1 || got[1].NsPerOp != 250.5 {
		t.Errorf("got[1] = %+v, want BenchmarkSniffMP4", got[1])
	}
}

func TestRenderComparison_ShowsExactBeforeAfterDeltas(t *testing.T) {
	before := Scorecard{
		GitCommit: "abc1234",
		Footprint: FootprintMetrics{
			MinimalVoiceReductionPct: 69,
			DuplexWebRTCReductionPct: 40,
			BrowserBundleGzipBytes:   30000,
		},
		Benchmarks: []BenchResult{
			{Name: "BenchmarkTicketStore_IssueAndConsume", NsPerOp: 10000},
		},
		Guardrails: []GuardrailProbe{
			{Name: "oversized_page_tools_alloc", Metric: 1000, MetricUnit: "KiB"},
		},
	}
	after := Scorecard{
		GitCommit: "def5678",
		Footprint: FootprintMetrics{
			MinimalVoiceReductionPct: 69,
			DuplexWebRTCReductionPct: 46,
			BrowserBundleGzipBytes:   27000,
		},
		Benchmarks: []BenchResult{
			{Name: "BenchmarkTicketStore_IssueAndConsume", NsPerOp: 8000},
		},
		Guardrails: []GuardrailProbe{
			{Name: "oversized_page_tools_alloc", Metric: 500, MetricUnit: "KiB"},
		},
	}

	diff := renderComparison(before, after)
	for _, want := range []string{
		"+6 pp",
		"-10.0%",
		"-20.0%",
		"-50.0%",
		"BenchmarkTicketStore_IssueAndConsume",
		"oversized_page_tools_alloc",
	} {
		if !strings.Contains(diff, want) {
			t.Errorf("renderComparison missing %q:\n%s", want, diff)
		}
	}
}

func TestMeasureFootprint_ActualRepo(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fp, err := measureFootprint(repoRoot)
	if err != nil {
		t.Fatalf("measureFootprint() failed: %v", err)
	}
	if fp.MinimalVoiceReductionPct <= 0 || fp.DuplexWebRTCReductionPct <= 0 {
		t.Errorf("expected positive LOC reductions, got %+v", fp)
	}
	if fp.BrowserBundleGzipBytes <= 0 || fp.NpmRuntimeDeps != 0 {
		t.Errorf("unexpected bundle/deps metrics: %+v", fp)
	}
}
