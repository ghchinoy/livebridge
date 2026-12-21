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

// Command metrics collects, records, and compares a 4-pillar empirical
// scorecard for livebridge:
//
//  1. Boilerplate & Footprint (raw vs. livebridge LOC, gzipped browser bundle, npm deps)
//  2. Safety & Reliability Guardrail Probes (pre-dial 1007 traps, idle ctx shutdown,
//     non-blocking Coordinator.CancelActive, auth.ServerGuard fail-closed, 100k tool cap)
//  3. Hot-Path Go Microbenchmarks (ns/op, B/op, allocs/op + benchstat-compatible output)
//  4. Browser Media & TS Suite (Vitest headless Chromium pass counts & Fmp4Player MSE suite)
package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/managedagent"
)

// Scorecard is the machine-readable snapshot saved to benchmarks/scorecards/*.json.
type Scorecard struct {
	Version    string           `json:"version"`
	GitCommit  string           `json:"gitCommit"`
	GoVersion  string           `json:"goVersion"`
	Platform   string           `json:"platform"`
	Timestamp  string           `json:"timestamp"`
	Footprint  FootprintMetrics `json:"footprint"`
	Guardrails []GuardrailProbe `json:"guardrails"`
	Benchmarks []BenchResult    `json:"benchmarks,omitempty"`
	Browser    *BrowserMetrics  `json:"browser,omitempty"`
}

// FootprintMetrics captures verified LOC reductions and bundle/dependency sizes.
type FootprintMetrics struct {
	Targets                    []TargetLOC `json:"targets"`
	MinimalVoiceReductionPct   int         `json:"minimalVoiceReductionPct"`
	DuplexWebRTCReductionPct   int         `json:"duplexWebRTCReductionPct"`
	DuplexGoServerReductionPct int         `json:"duplexGoServerReductionPct"`
	BrowserBundleRawBytes      int         `json:"browserBundleRawBytes"`
	BrowserBundleGzipBytes     int         `json:"browserBundleGzipBytes"`
	NpmRuntimeDeps             int         `json:"npmRuntimeDeps"`
}

// TargetLOC holds exact file and line counts for one benchmark or example app.
type TargetLOC struct {
	Name          string `json:"name"`
	Files         int    `json:"files"`
	TotalLines    int    `json:"totalLines"`
	NonEmptyLines int    `json:"nonEmptyLines"`
	GoLines       int    `json:"goLines,omitempty"`
}

// GuardrailProbe records one live hermetic safety or reliability verification.
type GuardrailProbe struct {
	Name       string  `json:"name"`
	Passed     bool    `json:"passed"`
	DurationMs float64 `json:"durationMs"`
	Detail     string  `json:"detail"`
	Metric     float64 `json:"metric,omitempty"`
	MetricUnit string  `json:"metricUnit,omitempty"`
}

// BenchResult holds averaged Go benchmark metrics for one Benchmark* entry.
type BenchResult struct {
	Name        string  `json:"name"`
	Samples     int     `json:"samples"`
	NsPerOp     float64 `json:"nsPerOp"`
	BytesPerOp  float64 `json:"bytesPerOp"`
	AllocsPerOp float64 `json:"allocsPerOp"`
}

// BrowserMetrics summarizes the Vitest headless Chromium test run.
type BrowserMetrics struct {
	FilesPassed  int     `json:"filesPassed"`
	TestsPassed  int     `json:"testsPassed"`
	TestsFailed  int     `json:"testsFailed"`
	DurationMs   float64 `json:"durationMs"`
	Fmp4Tests    int     `json:"fmp4Tests"`
	Fmp4Duration float64 `json:"fmp4DurationMs"`
}

type targetSpec struct {
	Name  string
	Dir   string
	Files []string
}

var locTargets = []targetSpec{
	{Name: "benchmarks/raw-minimal-voice", Dir: "benchmarks/raw-minimal-voice", Files: []string{"main.go", "index.html"}},
	{Name: "examples/01-minimal-voice", Dir: "examples/01-minimal-voice", Files: []string{"main.go", "index.html"}},
	{Name: "examples/03-code-assistant", Dir: "examples/03-code-assistant", Files: []string{"main.go", "tools.go", "index.html"}},
	{Name: "benchmarks/raw-duplex-webrtc", Dir: "benchmarks/raw-duplex-webrtc", Files: []string{"main.go", "index.html"}},
	{Name: "examples/05-duplex-webrtc", Dir: "examples/05-duplex-webrtc", Files: []string{"main.go", "index.html"}},
}

func main() {
	var (
		repoDir     = flag.String("repo", ".", "Repository root directory")
		outDir      = flag.String("out-dir", "benchmarks/scorecards", "Output directory for scorecards relative to repo root")
		saveName    = flag.String("save", "", "Optional named snapshot (for example v0.10.0-pre) in addition to latest")
		comparePath = flag.String("compare", "", "Optional baseline JSON scorecard path for before/after delta table")
		benchCount  = flag.Int("bench-count", 1, "Iterations per Go benchmark (-count)")
		benchTime   = flag.String("bench-time", "150ms", "Duration per Go benchmark (-benchtime)")
		skipBench   = flag.Bool("skip-bench", false, "Skip Go microbenchmarks")
		skipBrowser = flag.Bool("skip-browser", false, "Skip Vitest headless Chromium suite")
		noWrite     = flag.Bool("no-write", false, "Print scorecard to stdout without writing files")
	)
	flag.Parse()

	absRoot, err := filepath.Abs(*repoDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "metrics: resolve repo path: %v\n", err)
		os.Exit(1)
	}

	sc, rawBench, err := collectScorecard(absRoot, collectOptions{
		BenchCount:  *benchCount,
		BenchTime:   *benchTime,
		SkipBench:   *skipBench,
		SkipBrowser: *skipBrowser,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "metrics: %v\n", err)
		os.Exit(1)
	}

	md := renderMarkdown(sc)
	var diffMD string
	if strings.TrimSpace(*comparePath) != "" {
		base, err := loadScorecard(*comparePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "metrics: load baseline %q: %v\n", *comparePath, err)
			os.Exit(1)
		}
		diffMD = renderComparison(base, sc)
	}

	if !*noWrite {
		targetDir := *outDir
		if !filepath.IsAbs(targetDir) {
			targetDir = filepath.Join(absRoot, targetDir)
		}
		if err := writeSnapshot(targetDir, "latest", sc, md, rawBench); err != nil {
			fmt.Fprintf(os.Stderr, "metrics: write latest snapshot: %v\n", err)
			os.Exit(1)
		}
		if name := strings.TrimSpace(*saveName); name != "" {
			if err := writeSnapshot(targetDir, name, sc, md, rawBench); err != nil {
				fmt.Fprintf(os.Stderr, "metrics: write named snapshot %q: %v\n", name, err)
				os.Exit(1)
			}
		}
	}

	_, _ = fmt.Fprint(os.Stdout, md)
	if diffMD != "" {
		_, _ = fmt.Fprint(os.Stdout, "\n"+diffMD)
	}

	for _, g := range sc.Guardrails {
		if !g.Passed {
			fmt.Fprintf(os.Stderr, "metrics: guardrail probe %q failed: %s\n", g.Name, g.Detail)
			os.Exit(1)
		}
	}
	if sc.Browser != nil && sc.Browser.TestsFailed > 0 {
		fmt.Fprintf(os.Stderr, "metrics: browser suite reported %d failed tests\n", sc.Browser.TestsFailed)
		os.Exit(1)
	}
}

type collectOptions struct {
	BenchCount  int
	BenchTime   string
	SkipBench   bool
	SkipBrowser bool
}

func collectScorecard(repoRoot string, opts collectOptions) (Scorecard, string, error) {
	footprint, err := measureFootprint(repoRoot)
	if err != nil {
		return Scorecard{}, "", err
	}

	guardrails := runGuardrailProbes()

	var benchmarks []BenchResult
	var rawBench string
	if !opts.SkipBench {
		benchmarks, rawBench, err = runGoBenchmarks(repoRoot, opts.BenchCount, opts.BenchTime)
		if err != nil {
			return Scorecard{}, "", err
		}
	}

	var browser *BrowserMetrics
	if !opts.SkipBrowser {
		browser, err = runVitestChromium(repoRoot)
		if err != nil {
			return Scorecard{}, "", err
		}
	}

	return Scorecard{
		Version:    livebridge.Version,
		GitCommit:  gitShortCommit(repoRoot),
		GoVersion:  runtime.Version(),
		Platform:   runtime.GOOS + "/" + runtime.GOARCH,
		Timestamp:  time.Now().UTC().Format(time.RFC3339),
		Footprint:  footprint,
		Guardrails: guardrails,
		Benchmarks: benchmarks,
		Browser:    browser,
	}, rawBench, nil
}

func measureFootprint(repoRoot string) (FootprintMetrics, error) {
	var out FootprintMetrics
	byName := make(map[string]TargetLOC, len(locTargets))
	for _, spec := range locTargets {
		tl := TargetLOC{Name: spec.Name, Files: len(spec.Files)}
		for _, rel := range spec.Files {
			total, nonEmpty, err := countFileLines(filepath.Join(repoRoot, spec.Dir, rel))
			if err != nil {
				return FootprintMetrics{}, fmt.Errorf("count %s/%s: %w", spec.Dir, rel, err)
			}
			tl.TotalLines += total
			tl.NonEmptyLines += nonEmpty
			if strings.HasSuffix(rel, ".go") {
				tl.GoLines += total
			}
		}
		out.Targets = append(out.Targets, tl)
		byName[spec.Name] = tl
	}

	out.MinimalVoiceReductionPct = reductionPct(
		byName["benchmarks/raw-minimal-voice"].TotalLines,
		byName["examples/01-minimal-voice"].TotalLines,
	)
	out.DuplexWebRTCReductionPct = reductionPct(
		byName["benchmarks/raw-duplex-webrtc"].TotalLines,
		byName["examples/05-duplex-webrtc"].TotalLines,
	)
	out.DuplexGoServerReductionPct = reductionPct(
		byName["benchmarks/raw-duplex-webrtc"].GoLines,
		byName["examples/05-duplex-webrtc"].GoLines,
	)

	bundlePath := filepath.Join(repoRoot, "browser", "dist", "livebridge.esm.js")
	bundleBytes, err := os.ReadFile(bundlePath)
	if err != nil {
		return FootprintMetrics{}, fmt.Errorf("read %s: %w", bundlePath, err)
	}
	out.BrowserBundleRawBytes = len(bundleBytes)
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write(bundleBytes)
	_ = gzw.Close()
	out.BrowserBundleGzipBytes = gzBuf.Len()

	pkgPath := filepath.Join(repoRoot, "package.json")
	pkgBytes, err := os.ReadFile(pkgPath)
	if err != nil {
		return FootprintMetrics{}, fmt.Errorf("read %s: %w", pkgPath, err)
	}
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(pkgBytes, &pkg); err != nil {
		return FootprintMetrics{}, fmt.Errorf("parse package.json: %w", err)
	}
	out.NpmRuntimeDeps = len(pkg.Dependencies)
	return out, nil
}

func countFileLines(path string) (total, nonEmpty int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	if len(data) == 0 {
		return 0, 0, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	if data[len(data)-1] == '\n' {
		lines = lines[:len(lines)-1]
	}
	total = len(lines)
	for _, line := range lines {
		if len(bytes.TrimSpace(line)) > 0 {
			nonEmpty++
		}
	}
	return total, nonEmpty, nil
}

func reductionPct(rawTotal, lbTotal int) int {
	if rawTotal <= 0 {
		return 0
	}
	return int(math.Round(float64(rawTotal-lbTotal) * 100.0 / float64(rawTotal)))
}

func runGuardrailProbes() []GuardrailProbe {
	return []GuardrailProbe{
		probePreDialAvatarAPIKey(),
		probePreDialSquareAvatar(),
		probePreDialInvalidVAD(),
		probeBridgeIdleCtxShutdown(),
		probeCoordinatorCancelActive(),
		probeServerGuardFailClosed(),
		probeOversizedPageToolsAlloc(),
	}
}

func probePreDialAvatarAPIKey() GuardrailProbe {
	t0 := time.Now()
	_, err := livebridge.BuildConnectConfig(livebridge.SessionSpec{
		Mode:       livebridge.ModeAvatar,
		AvatarData: "Kira",
		Backend:    genai.BackendGeminiAPI,
	})
	ms := elapsedMs(t0)
	ok := err != nil && strings.Contains(err.Error(), "Vertex AI")
	return GuardrailProbe{
		Name:       "pre_dial_avatar_api_key_blocked",
		Passed:     ok,
		DurationMs: ms,
		Detail:     "ModeAvatar + BackendGeminiAPI rejected pre-dial (0 upstream dials)",
	}
}

func probePreDialSquareAvatar() GuardrailProbe {
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1024, 1024)))
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())

	t0 := time.Now()
	_, err := livebridge.BuildConnectConfig(livebridge.SessionSpec{
		Mode:       livebridge.ModeAvatar,
		AvatarData: dataURL,
	})
	ms := elapsedMs(t0)
	return GuardrailProbe{
		Name:       "pre_dial_square_avatar_blocked",
		Passed:     err != nil,
		DurationMs: ms,
		Detail:     "1024x1024 square custom avatar rejected pre-dial (prevents 1007)",
	}
}

func probePreDialInvalidVAD() GuardrailProbe {
	t0 := time.Now()
	cfg, err := livebridge.BuildConnectConfig(livebridge.SessionSpec{
		Mode:                     livebridge.ModeAudio,
		StartOfSpeechSensitivity: "INVALID_LEVEL",
		EndOfSpeechSensitivity:   "   ",
	})
	ms := elapsedMs(t0)
	ok := err == nil && cfg != nil && cfg.RealtimeInputConfig == nil
	return GuardrailProbe{
		Name:       "pre_dial_invalid_vad_omitted",
		Passed:     ok,
		DurationMs: ms,
		Detail:     "Invalid VAD sensitivity strings omit empty AutomaticActivityDetection struct",
	}
}

type probeLiveSession struct {
	mu     sync.Mutex
	recvCh chan *genai.LiveServerMessage
	closed bool
}

func (s *probeLiveSession) SendRealtimeInput(genai.LiveSendRealtimeInputParameters) error { return nil }
func (s *probeLiveSession) SendToolResponse(genai.LiveSendToolResponseParameters) error   { return nil }
func (s *probeLiveSession) Receive() (*genai.LiveServerMessage, error) {
	msg, ok := <-s.recvCh
	if !ok {
		return nil, io.EOF
	}
	return msg, nil
}
func (s *probeLiveSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.recvCh)
	}
	return nil
}

func probeBridgeIdleCtxShutdown() GuardrailProbe {
	parentCtx, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()

	fake := &probeLiveSession{recvCh: make(chan *genai.LiveServerMessage, 1)}
	bridgeDone := make(chan struct{})

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		b := livebridge.NewBridge(parentCtx, livebridge.NewSafeConn(raw), fake, livebridge.BridgeConfig{
			Mode:            livebridge.ModeAudio,
			EmitSessionInfo: true,
			Timings:         livebridge.Timings{SessionCap: 10 * time.Minute},
		})
		b.Run()
		close(bridgeDone)
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		return GuardrailProbe{Name: "bridge_idle_ctx_shutdown", Passed: false, Detail: err.Error()}
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := conn.ReadJSON(&info); err != nil {
		return GuardrailProbe{Name: "bridge_idle_ctx_shutdown", Passed: false, Detail: err.Error()}
	}

	t0 := time.Now()
	parentCancel()
	select {
	case <-bridgeDone:
	case <-time.After(1 * time.Second):
		return GuardrailProbe{Name: "bridge_idle_ctx_shutdown", Passed: false, DurationMs: 1000, Detail: "timed out waiting for idle shutdown"}
	}
	ms := elapsedMs(t0)

	_, _, closeErr := conn.ReadMessage()
	var ce *websocket.CloseError
	ok := errors.As(closeErr, &ce) && ce.Code == websocket.CloseGoingAway && ms < 500
	return GuardrailProbe{
		Name:       "bridge_idle_ctx_shutdown",
		Passed:     ok,
		DurationMs: ms,
		Metric:     ms,
		MetricUnit: "ms",
		Detail:     fmt.Sprintf("Idle Bridge exited in %.2fms with 1001 Going Away (vs 9m55s SessionCap)", ms),
	}
}

type probeSlowCancelRunner struct {
	startedCh  chan string
	cancelGate chan struct{}
}

func (r *probeSlowCancelRunner) RunStream(ctx context.Context, _ managedagent.RunRequest, onStep managedagent.StepFunc) (managedagent.Result, error) {
	onStep(managedagent.Step{InteractionID: "int-probe-1", Kind: "running", Summary: "Running"})
	r.startedCh <- "int-probe-1"
	<-ctx.Done()
	return managedagent.Result{}, ctx.Err()
}

func (r *probeSlowCancelRunner) Cancel(ctx context.Context, _ string) error {
	select {
	case <-r.cancelGate:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func probeCoordinatorCancelActive() GuardrailProbe {
	runner := &probeSlowCancelRunner{
		startedCh:  make(chan string, 1),
		cancelGate: make(chan struct{}),
	}
	defer close(runner.cancelGate)

	coord, err := managedagent.NewCoordinator(context.Background(), managedagent.CoordinatorConfig{
		Runner:        runner,
		AsyncDispatch: true,
	})
	if err != nil {
		return GuardrailProbe{Name: "coordinator_cancel_active", Passed: false, Detail: err.Error()}
	}
	defer coord.Close()

	if _, _, err := coord.StartAsync("probe task", "", false); err != nil {
		return GuardrailProbe{Name: "coordinator_cancel_active", Passed: false, Detail: err.Error()}
	}
	<-runner.startedCh

	t0 := time.Now()
	jobID := coord.CancelActive()
	ms := elapsedMs(t0)
	ok := jobID != "" && ms < 100
	return GuardrailProbe{
		Name:       "coordinator_cancel_active",
		Passed:     ok,
		DurationMs: ms,
		Metric:     ms,
		MetricUnit: "ms",
		Detail:     fmt.Sprintf("CancelActive returned in %.2fms under hung remote Cancel (vs 5000ms blocking)", ms),
	}
}

func probeServerGuardFailClosed() GuardrailProbe {
	t0 := time.Now()
	guard := auth.NewServerGuard(auth.ServerGuardConfig{})

	// Non-loopback BIND_ADDR must fail closed in loopback-bootstrap mode.
	prevBind, hadBind := os.LookupEnv(auth.EnvBindAddr)
	_ = os.Setenv(auth.EnvBindAddr, "0.0.0.0:8080")
	_, bindErr := guard.ResolveBindAddr("8080")
	if hadBind {
		_ = os.Setenv(auth.EnvBindAddr, prevBind)
	} else {
		_ = os.Unsetenv(auth.EnvBindAddr)
	}

	mux := http.NewServeMux()
	mux.Handle("GET /protected", guard.ProtectHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	handler := guard.GuardMux(mux)

	// Unauthenticated request -> 401.
	req401 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/protected", nil)
	rec401 := httptest.NewRecorder()
	handler.ServeHTTP(rec401, req401)

	// DNS rebinding Host header -> 421 Misdirected Request.
	reqRebind := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/protected", nil)
	reqRebind.Host = "evil.example:8080"
	recRebind := httptest.NewRecorder()
	handler.ServeHTTP(recRebind, reqRebind)

	ms := elapsedMs(t0)
	ok := bindErr != nil && rec401.Code == http.StatusUnauthorized && recRebind.Code == http.StatusMisdirectedRequest
	return GuardrailProbe{
		Name:       "server_guard_fail_closed",
		Passed:     ok,
		DurationMs: ms,
		Detail:     fmt.Sprintf("non-loopback rejected=%v, unauth=%d, rebindHost=%d", bindErr != nil, rec401.Code, recRebind.Code),
	}
}

func probeOversizedPageToolsAlloc() GuardrailProbe {
	tools := make([]livebridge.PageTool, 100_000)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	t0 := time.Now()
	decls, rejected := livebridge.DeclarationsFromPageTools(tools, livebridge.PageToolPolicy{})
	ms := elapsedMs(t0)
	runtime.ReadMemStats(&after)

	allocKiB := round2(float64(after.TotalAlloc-before.TotalAlloc) / 1024.0)
	ok := len(decls) == 0 && len(rejected) == livebridge.DefaultMaxPageTools+1 && allocKiB < 4096
	return GuardrailProbe{
		Name:       "oversized_page_tools_alloc",
		Passed:     ok,
		DurationMs: ms,
		Metric:     allocKiB,
		MetricUnit: "KiB",
		Detail:     fmt.Sprintf("100k invalid page tools allocated %.1f KiB (cap < 4096 KiB; pre-fix ~60,300 KiB)", allocKiB),
	}
}

var benchLineRe = regexp.MustCompile(`^(Benchmark\S+)\s+(\d+)\s+([0-9.]+)\s+ns/op(?:\s+([0-9.]+)\s+B/op)?(?:\s+([0-9.]+)\s+allocs/op)?`)

func runGoBenchmarks(repoRoot string, count int, benchTime string) ([]BenchResult, string, error) {
	if count <= 0 {
		count = 1
	}
	if strings.TrimSpace(benchTime) == "" {
		benchTime = "150ms"
	}
	cmd := exec.Command(
		"go", "test",
		"-run=^$",
		"-bench=.",
		"-benchmem",
		fmt.Sprintf("-count=%d", count),
		"-benchtime="+benchTime,
		".", "./auth", "./managedagent",
	)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	raw := string(out)
	if err != nil {
		return nil, raw, fmt.Errorf("go test -bench failed: %w\n%s", err, raw)
	}
	return parseGoBenchmarks(raw), raw, nil
}

func parseGoBenchmarks(raw string) []BenchResult {
	type accum struct {
		samples int
		ns      float64
		bytes   float64
		allocs  float64
	}
	byName := make(map[string]*accum)
	var order []string

	for _, line := range strings.Split(raw, "\n") {
		m := benchLineRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		name := stripCPUSuffix(m[1])
		ns, _ := strconv.ParseFloat(m[3], 64)
		var bOp, aOp float64
		if m[4] != "" {
			bOp, _ = strconv.ParseFloat(m[4], 64)
		}
		if m[5] != "" {
			aOp, _ = strconv.ParseFloat(m[5], 64)
		}
		acc, ok := byName[name]
		if !ok {
			acc = &accum{}
			byName[name] = acc
			order = append(order, name)
		}
		acc.samples++
		acc.ns += ns
		acc.bytes += bOp
		acc.allocs += aOp
	}

	results := make([]BenchResult, 0, len(order))
	for _, name := range order {
		acc := byName[name]
		n := float64(acc.samples)
		results = append(results, BenchResult{
			Name:        name,
			Samples:     acc.samples,
			NsPerOp:     round2(acc.ns / n),
			BytesPerOp:  round2(acc.bytes / n),
			AllocsPerOp: round2(acc.allocs / n),
		})
	}
	return results
}

func stripCPUSuffix(name string) string {
	idx := strings.LastIndexByte(name, '-')
	if idx == -1 || idx == len(name)-1 {
		return name
	}
	if _, err := strconv.Atoi(name[idx+1:]); err == nil {
		return name[:idx]
	}
	return name
}

func runVitestChromium(repoRoot string) (*BrowserMetrics, error) {
	tmpFile, err := os.CreateTemp("", "livebridge-vitest-*.json")
	if err != nil {
		return nil, err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer func() { _ = os.Remove(tmpPath) }()

	t0 := time.Now()
	cmd := exec.Command("npx", "vitest", "run", "--reporter=json", "--outputFile="+tmpPath)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	durMs := elapsedMs(t0)
	if err != nil {
		return nil, fmt.Errorf("vitest chromium failed: %w\n%s", err, string(out))
	}

	raw, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, fmt.Errorf("read vitest json report: %w", err)
	}
	return parseVitestReport(raw, durMs)
}

func parseVitestReport(raw []byte, fallbackDurationMs float64) (*BrowserMetrics, error) {
	var rep struct {
		NumPassedTestSuites int `json:"numPassedTestSuites"`
		NumPassedTests      int `json:"numPassedTests"`
		NumFailedTests      int `json:"numFailedTests"`
		TestResults         []struct {
			Name             string  `json:"name"`
			StartTime        float64 `json:"startTime"`
			EndTime          float64 `json:"endTime"`
			AssertionResults []struct {
				Status string `json:"status"`
			} `json:"assertionResults"`
		} `json:"testResults"`
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		return nil, fmt.Errorf("parse vitest json: %w", err)
	}
	bm := &BrowserMetrics{
		FilesPassed: len(rep.TestResults),
		TestsPassed: rep.NumPassedTests,
		TestsFailed: rep.NumFailedTests,
		DurationMs:  fallbackDurationMs,
	}
	for _, tr := range rep.TestResults {
		if strings.HasSuffix(tr.Name, "fmp4-player.test.ts") {
			bm.Fmp4Tests = len(tr.AssertionResults)
			if tr.EndTime >= tr.StartTime {
				bm.Fmp4Duration = round2(tr.EndTime - tr.StartTime)
			}
		}
	}
	return bm, nil
}

func renderMarkdown(sc Scorecard) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# livebridge Metrics Scorecard (`v%s` @ `%s`)\n\n", sc.Version, sc.GitCommit)
	fmt.Fprintf(&sb, "- **Captured:** `%s` · **Go:** `%s` · **Platform:** `%s`\n", sc.Timestamp, sc.GoVersion, sc.Platform)
	fmt.Fprintf(&sb, "- **Reproduce:** `make metrics` (snapshot + scorecard) · `make bench` (`benchstat`-ready 6-sample Go perf)\n\n")

	sb.WriteString("## 1. Boilerplate & Footprint\n\n")
	sb.WriteString("| Target | Files | Total Lines | Non-Empty Lines | Go Lines |\n")
	sb.WriteString("| :--- | ---: | ---: | ---: | ---: |\n")
	for _, t := range sc.Footprint.Targets {
		fmt.Fprintf(&sb, "| `%s` | %d | %d | %d | %d |\n", t.Name, t.Files, t.TotalLines, t.NonEmptyLines, t.GoLines)
	}
	fmt.Fprintf(&sb, "\n- **Minimal Voice Reduction:** **%d%% fewer lines**\n", sc.Footprint.MinimalVoiceReductionPct)
	fmt.Fprintf(&sb, "- **Duplex WebRTC Reduction:** **%d%% fewer total lines** (**%d%% fewer Go server lines**)\n",
		sc.Footprint.DuplexWebRTCReductionPct, sc.Footprint.DuplexGoServerReductionPct)
	fmt.Fprintf(&sb, "- **Browser Bundle (`browser/dist/livebridge.esm.js`):** %.2f KiB raw (**%.2f KiB gzipped**) · **%d npm runtime dependencies**\n\n",
		float64(sc.Footprint.BrowserBundleRawBytes)/1024.0,
		float64(sc.Footprint.BrowserBundleGzipBytes)/1024.0,
		sc.Footprint.NpmRuntimeDeps,
	)

	sb.WriteString("## 2. Safety & Reliability Guardrail Probes\n\n")
	sb.WriteString("| Probe | Status | Measured | Detail |\n")
	sb.WriteString("| :--- | :---: | ---: | :--- |\n")
	for _, g := range sc.Guardrails {
		status := "PASS"
		if !g.Passed {
			status = "FAIL"
		}
		measured := fmt.Sprintf("%.2f ms", g.DurationMs)
		if g.MetricUnit != "" {
			measured = fmt.Sprintf("%.2f %s", g.Metric, g.MetricUnit)
		}
		fmt.Fprintf(&sb, "| `%s` | **%s** | %s | %s |\n", g.Name, status, measured, g.Detail)
	}
	sb.WriteString("\n")

	if len(sc.Benchmarks) > 0 {
		sb.WriteString("## 3. Hot-Path Go Microbenchmarks\n\n")
		sb.WriteString("| Benchmark | Samples | ns/op | B/op | allocs/op |\n")
		sb.WriteString("| :--- | ---: | ---: | ---: | ---: |\n")
		for _, b := range sc.Benchmarks {
			fmt.Fprintf(&sb, "| `%s` | %d | %.2f | %.0f | %.0f |\n", b.Name, b.Samples, b.NsPerOp, b.BytesPerOp, b.AllocsPerOp)
		}
		sb.WriteString("\n")
	}

	if sc.Browser != nil {
		sb.WriteString("## 4. Headless Chromium Suite & Media Smoothness\n\n")
		fmt.Fprintf(&sb, "- **Vitest Chromium:** **%d/%d passed** across %d test files (%.0f ms total)\n",
			sc.Browser.TestsPassed, sc.Browser.TestsPassed+sc.Browser.TestsFailed, sc.Browser.FilesPassed, sc.Browser.DurationMs)
		fmt.Fprintf(&sb, "- **Avatar MSE (`fmp4-player.test.ts`):** **%d tests passed** (%.0f ms — jitter pre-roll, gap-jump recovery, late attach, error surfacing)\n",
			sc.Browser.Fmp4Tests, sc.Browser.Fmp4Duration)
	}
	return sb.String()
}

func renderComparison(before, after Scorecard) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "## Before vs. After Delta (`%s` → `%s`)\n\n", before.GitCommit, after.GitCommit)
	sb.WriteString("| Metric | Before | After | Delta |\n")
	sb.WriteString("| :--- | ---: | ---: | ---: |\n")

	fmt.Fprintf(&sb, "| Minimal Voice Reduction | %d%% | %d%% | %+d pp |\n",
		before.Footprint.MinimalVoiceReductionPct,
		after.Footprint.MinimalVoiceReductionPct,
		after.Footprint.MinimalVoiceReductionPct-before.Footprint.MinimalVoiceReductionPct,
	)
	fmt.Fprintf(&sb, "| Duplex WebRTC Reduction | %d%% | %d%% | %+d pp |\n",
		before.Footprint.DuplexWebRTCReductionPct,
		after.Footprint.DuplexWebRTCReductionPct,
		after.Footprint.DuplexWebRTCReductionPct-before.Footprint.DuplexWebRTCReductionPct,
	)
	fmt.Fprintf(&sb, "| Browser Bundle (gzip bytes) | %d | %d | %s |\n",
		before.Footprint.BrowserBundleGzipBytes,
		after.Footprint.BrowserBundleGzipBytes,
		formatDelta(float64(before.Footprint.BrowserBundleGzipBytes), float64(after.Footprint.BrowserBundleGzipBytes)),
	)

	beforeBench := make(map[string]BenchResult, len(before.Benchmarks))
	for _, b := range before.Benchmarks {
		beforeBench[b.Name] = b
	}
	for _, a := range after.Benchmarks {
		b, ok := beforeBench[a.Name]
		if !ok {
			continue
		}
		fmt.Fprintf(&sb, "| `%s` (ns/op) | %.2f | %.2f | %s |\n",
			a.Name, b.NsPerOp, a.NsPerOp, formatDelta(b.NsPerOp, a.NsPerOp))
	}

	beforeGuard := make(map[string]GuardrailProbe, len(before.Guardrails))
	for _, g := range before.Guardrails {
		beforeGuard[g.Name] = g
	}
	for _, a := range after.Guardrails {
		if a.MetricUnit == "" {
			continue
		}
		b, ok := beforeGuard[a.Name]
		if !ok {
			continue
		}
		fmt.Fprintf(&sb, "| `%s` (%s) | %.2f | %.2f | %s |\n",
			a.Name, a.MetricUnit, b.Metric, a.Metric, formatDelta(b.Metric, a.Metric))
	}

	return sb.String()
}

func formatDelta(before, after float64) string {
	diff := after - before
	if before == 0 {
		return fmt.Sprintf("%+.2f", diff)
	}
	pct := (diff / before) * 100.0
	return fmt.Sprintf("%+.1f%%", pct)
}

func loadScorecard(path string) (Scorecard, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Scorecard{}, err
	}
	var sc Scorecard
	if err := json.Unmarshal(raw, &sc); err != nil {
		return Scorecard{}, err
	}
	return sc, nil
}

func writeSnapshot(dir, name string, sc Scorecard, md, rawBench string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	jsonBytes, err := json.MarshalIndent(sc, "", "  ")
	if err != nil {
		return err
	}
	jsonBytes = append(jsonBytes, '\n')
	if err := os.WriteFile(filepath.Join(dir, name+".json"), jsonBytes, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(md), 0o644); err != nil {
		return err
	}
	if strings.TrimSpace(rawBench) != "" {
		if err := os.WriteFile(filepath.Join(dir, name+".bench.txt"), []byte(rawBench), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func gitShortCommit(repoRoot string) string {
	cmd := exec.Command("git", "rev-parse", "--short", "HEAD")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func elapsedMs(t0 time.Time) float64 {
	return round2(float64(time.Since(t0).Microseconds()) / 1000.0)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
