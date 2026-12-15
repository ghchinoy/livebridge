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
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"
)

func TestDeclarationsFromPageTools_Behavior(t *testing.T) {
	cases := []struct {
		name     string
		behavior string
		want     genai.Behavior
	}{
		{name: "empty", behavior: "", want: ""},
		{name: "blocking_upper", behavior: "BLOCKING", want: genai.BehaviorBlocking},
		{name: "blocking_lower_padded", behavior: " blocking ", want: genai.BehaviorBlocking},
		{name: "non_blocking_upper", behavior: "NON_BLOCKING", want: genai.BehaviorNonBlocking},
		{name: "non_blocking_mixed", behavior: "Non_Blocking", want: genai.BehaviorNonBlocking},
		{name: "invalid_omitted", behavior: "ASYNC_UNKNOWN", want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decls, rejected := DeclarationsFromPageTools([]PageTool{{
				Name:        "draw_box",
				Description: "Draws a box",
				Behavior:    tc.behavior,
			}}, PageToolPolicy{})
			if len(rejected) != 0 {
				t.Fatalf("DeclarationsFromPageTools rejected = %v, want empty", rejected)
			}
			if len(decls) != 1 {
				t.Fatalf("len(decls) = %d, want 1", len(decls))
			}
			if decls[0].Behavior != tc.want {
				t.Errorf("decls[0].Behavior = %q, want %q", decls[0].Behavior, tc.want)
			}
		})
	}

	t.Run("json_unmarshal_behavior", func(t *testing.T) {
		var pt PageTool
		raw := []byte(`{"name":"fetch_doc","description":"Fetch","behavior":"NON_BLOCKING"}`)
		if err := json.Unmarshal(raw, &pt); err != nil {
			t.Fatalf("json.Unmarshal failed: %v", err)
		}
		decls, rejected := DeclarationsFromPageTools([]PageTool{pt}, PageToolPolicy{})
		if len(rejected) != 0 || len(decls) != 1 || decls[0].Behavior != genai.BehaviorNonBlocking {
			t.Fatalf("got decls=%+v rejected=%v, want NON_BLOCKING", decls, rejected)
		}
	})
}

func TestFuncRegistry_BehaviorAndScheduling(t *testing.T) {
	cases := []struct {
		name         string
		declBehavior genai.Behavior
		specBehavior string
		wantBehavior genai.Behavior
	}{
		{name: "empty", wantBehavior: ""},
		{name: "decl_lowercase", declBehavior: "non_blocking", wantBehavior: genai.BehaviorNonBlocking},
		{name: "decl_invalid_cleared", declBehavior: "INVALID", wantBehavior: ""},
		{name: "spec_overrides_decl", declBehavior: genai.BehaviorBlocking, specBehavior: "non_blocking", wantBehavior: genai.BehaviorNonBlocking},
		{name: "spec_blocking", specBehavior: "blocking", wantBehavior: genai.BehaviorBlocking},
		{name: "spec_invalid_omitted", declBehavior: genai.BehaviorBlocking, specBehavior: "bogus", wantBehavior: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := NewFuncRegistry()
			origDecl := &genai.FunctionDeclaration{
				Name:        "search_docs",
				Description: "Search documentation",
				Behavior:    tc.declBehavior,
			}
			reg.RegisterSpec(FuncSpec{
				Declaration: origDecl,
				Behavior:    tc.specBehavior,
			}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
				return map[string]any{"ok": true}, nil
			})

			decls := reg.Declarations()
			if len(decls) != 1 {
				t.Fatalf("len(Declarations()) = %d, want 1", len(decls))
			}
			if decls[0].Behavior != tc.wantBehavior {
				t.Errorf("Declarations()[0].Behavior = %q, want %q", decls[0].Behavior, tc.wantBehavior)
			}
			if origDecl.Behavior != tc.declBehavior {
				t.Errorf("caller decl mutated: got %q, want %q", origDecl.Behavior, tc.declBehavior)
			}
		})
	}
}

func TestToolRunner_ServerSchedulingAndOmitScheduling(t *testing.T) {
	cases := []struct {
		name           string
		specBehavior   string
		specScheduling string
		meta           *ToolResponseMeta
		omitScheduling bool
		wantSched      genai.FunctionResponseScheduling
		wantContinue   *bool
	}{
		{
			name:           "non_blocking_when_idle",
			specBehavior:   "NON_BLOCKING",
			specScheduling: "when_idle",
			wantSched:      genai.FunctionResponseSchedulingWhenIdle,
		},
		{
			name:           "non_blocking_interrupt",
			specBehavior:   "NON_BLOCKING",
			specScheduling: "INTERRUPT",
			wantSched:      genai.FunctionResponseSchedulingInterrupt,
		},
		{
			name:           "unspecified_behavior_allows_scheduling",
			specScheduling: "silent",
			wantSched:      genai.FunctionResponseSchedulingSilent,
		},
		{
			name:           "blocking_suppresses_default_scheduling",
			specBehavior:   "BLOCKING",
			specScheduling: "INTERRUPT",
			wantSched:      "",
		},
		{
			name:           "invalid_scheduling_omitted",
			specBehavior:   "NON_BLOCKING",
			specScheduling: "IMMEDIATELY",
			wantSched:      "",
		},
		{
			name:           "omit_scheduling_strips_spec_and_meta",
			specBehavior:   "NON_BLOCKING",
			specScheduling: "WHEN_IDLE",
			meta:           &ToolResponseMeta{Scheduling: "INTERRUPT", WillContinue: Bool(false)},
			omitScheduling: true,
			wantSched:      "",
			wantContinue:   Bool(false),
		},
		{
			name:           "meta_overrides_spec_scheduling",
			specBehavior:   "NON_BLOCKING",
			specScheduling: "WHEN_IDLE",
			meta:           &ToolResponseMeta{Scheduling: "SILENT", WillContinue: Bool(true)},
			wantSched:      genai.FunctionResponseSchedulingSilent,
			wantContinue:   Bool(true),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := NewFuncRegistry()
			spec := FuncSpec{
				Declaration: &genai.FunctionDeclaration{Name: "async_job"},
				Behavior:    tc.specBehavior,
				Scheduling:  tc.specScheduling,
			}
			if tc.meta != nil {
				meta := *tc.meta
				reg.RegisterWithMeta(spec, func(_ context.Context, _ map[string]any) (map[string]any, ToolResponseMeta, error) {
					return map[string]any{"status": "done"}, meta, nil
				})
			} else {
				reg.RegisterSpec(spec, func(_ context.Context, _ map[string]any) (map[string]any, error) {
					return map[string]any{"status": "done"}, nil
				})
			}

			runner := NewToolRunner(ToolRunnerConfig{
				Registry:       reg,
				Timeout:        2 * time.Second,
				OmitScheduling: tc.omitScheduling,
			})
			defer runner.Close()

			done := make(chan []*genai.FunctionResponse, 1)
			runner.Dispatch(
				t.Context(),
				&genai.LiveServerToolCall{
					FunctionCalls: []*genai.FunctionCall{{ID: "srv-1", Name: "async_job"}},
				},
				func(any) {},
				nil,
				func(resps []*genai.FunctionResponse) error {
					done <- resps
					return nil
				},
				nil,
			)

			select {
			case resps := <-done:
				if len(resps) != 1 {
					t.Fatalf("len(resps) = %d, want 1", len(resps))
				}
				if resps[0].Scheduling != tc.wantSched {
					t.Errorf("Scheduling = %q, want %q", resps[0].Scheduling, tc.wantSched)
				}
				if tc.wantContinue == nil {
					if resps[0].WillContinue != nil {
						t.Errorf("WillContinue = %v, want nil", *resps[0].WillContinue)
					}
				} else if resps[0].WillContinue == nil || *resps[0].WillContinue != *tc.wantContinue {
					t.Errorf("WillContinue = %v, want %v", resps[0].WillContinue, *tc.wantContinue)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for server tool response")
			}
		})
	}
}

func TestToolRunner_CompletePageCallWithOptions_SchedulingAndOmit(t *testing.T) {
	cases := []struct {
		name           string
		omitScheduling bool
		scheduling     string
		wantSched      genai.FunctionResponseScheduling
	}{
		{name: "empty", scheduling: "", wantSched: ""},
		{name: "when_idle_lower", scheduling: "when_idle", wantSched: genai.FunctionResponseSchedulingWhenIdle},
		{name: "interrupt", scheduling: "INTERRUPT", wantSched: genai.FunctionResponseSchedulingInterrupt},
		{name: "silent", scheduling: "Silent", wantSched: genai.FunctionResponseSchedulingSilent},
		{name: "invalid_omitted", scheduling: "URGENT", wantSched: ""},
		{name: "omit_scheduling_true_strips_valid", omitScheduling: true, scheduling: "INTERRUPT", wantSched: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := NewToolRunner(ToolRunnerConfig{
				AllowPageRelay: true,
				OmitScheduling: tc.omitScheduling,
				Timeout:        2 * time.Second,
			})
			defer runner.Close()

			var got []*genai.FunctionResponse
			sendResp := func(r []*genai.FunctionResponse) error {
				got = append(got, r...)
				return nil
			}
			runner.Dispatch(
				t.Context(),
				&genai.LiveServerToolCall{
					FunctionCalls: []*genai.FunctionCall{{ID: "page-sched-1", Name: "scan_dom"}},
				},
				func(any) {},
				nil,
				sendResp,
				nil,
			)

			ok := runner.CompletePageCallWithOptions(
				"page-sched-1", "", map[string]any{"ok": true}, "", 12,
				nil, nil, sendResp, nil,
				PageCallOptions{Scheduling: tc.scheduling},
			)
			if !ok {
				t.Fatal("CompletePageCallWithOptions = false, want true")
			}
			if len(got) != 1 {
				t.Fatalf("len(got) = %d, want 1", len(got))
			}
			if got[0].Scheduling != tc.wantSched {
				t.Errorf("Scheduling = %q, want %q", got[0].Scheduling, tc.wantSched)
			}
		})
	}
}

func TestToolRunner_CompletePageCallWithOptions_WillContinueLifecycle(t *testing.T) {
	t.Run("retains_pending_until_final_false", func(t *testing.T) {
		runner := NewToolRunner(ToolRunnerConfig{
			AllowPageRelay: true,
			EmitTiming:     true,
			Timeout:        2 * time.Second,
		})
		defer runner.Close()

		var mu sync.Mutex
		var resps []*genai.FunctionResponse
		var wsMsgs []map[string]any
		writeWS := func(v any) {
			mu.Lock()
			if m, ok := v.(map[string]any); ok {
				wsMsgs = append(wsMsgs, m)
			}
			mu.Unlock()
		}
		sendResp := func(r []*genai.FunctionResponse) error {
			mu.Lock()
			resps = append(resps, r...)
			mu.Unlock()
			return nil
		}

		runner.Dispatch(
			t.Context(),
			&genai.LiveServerToolCall{
				FunctionCalls: []*genai.FunctionCall{{ID: "gen-1", Name: "stream_logs"}},
			},
			writeWS,
			nil,
			sendResp,
			nil,
		)

		// Chunk 1: WillContinue = true
		if ok := runner.CompletePageCallWithOptions(
			"gen-1", "", map[string]any{"chunk": 1}, "", 5,
			writeWS, nil, sendResp, nil,
			PageCallOptions{Scheduling: "SILENT", WillContinue: Bool(true)},
		); !ok {
			t.Fatal("chunk 1 returned false, want true")
		}

		// Chunk 2: WillContinue = true
		if ok := runner.CompletePageCallWithOptions(
			"gen-1", "", map[string]any{"chunk": 2}, "", 6,
			writeWS, nil, sendResp, nil,
			PageCallOptions{Scheduling: "SILENT", WillContinue: Bool(true)},
		); !ok {
			t.Fatal("chunk 2 returned false, want true")
		}

		mu.Lock()
		timingDuringStream := 0
		for _, m := range wsMsgs {
			if m["type"] == "tool_timing" {
				timingDuringStream++
			}
		}
		mu.Unlock()
		if timingDuringStream != 0 {
			t.Errorf("tool_timing emitted %d times while WillContinue=true, want 0", timingDuringStream)
		}

		// Final chunk: WillContinue = false
		if ok := runner.CompletePageCallWithOptions(
			"gen-1", "", map[string]any{"done": true}, "", 15,
			writeWS, nil, sendResp, nil,
			PageCallOptions{Scheduling: "WHEN_IDLE", WillContinue: Bool(false)},
		); !ok {
			t.Fatal("final chunk returned false, want true")
		}

		// Subsequent duplicate after finalization must be rejected.
		if ok := runner.CompletePageCallWithOptions(
			"gen-1", "", map[string]any{"extra": true}, "", 1,
			writeWS, nil, sendResp, nil,
			PageCallOptions{},
		); ok {
			t.Error("post-finalization call returned true, want false")
		}

		mu.Lock()
		defer mu.Unlock()
		if len(resps) != 3 {
			t.Fatalf("len(resps) = %d, want 3", len(resps))
		}
		if resps[0].WillContinue == nil || !*resps[0].WillContinue || resps[0].Scheduling != genai.FunctionResponseSchedulingSilent {
			t.Errorf("resp[0] = %+v, want WillContinue=true, Scheduling=SILENT", resps[0])
		}
		if resps[1].WillContinue == nil || !*resps[1].WillContinue {
			t.Errorf("resp[1] = %+v, want WillContinue=true", resps[1])
		}
		if resps[2].WillContinue == nil || *resps[2].WillContinue || resps[2].Scheduling != genai.FunctionResponseSchedulingWhenIdle {
			t.Errorf("resp[2] = %+v, want WillContinue=false, Scheduling=WHEN_IDLE", resps[2])
		}

		timingAfterFinal := 0
		for _, m := range wsMsgs {
			if m["type"] == "tool_timing" {
				timingAfterFinal++
			}
		}
		if timingAfterFinal != 1 {
			t.Errorf("tool_timing count after final = %d, want 1", timingAfterFinal)
		}
	})

	t.Run("close_cleans_up_streaming_pending_call", func(t *testing.T) {
		runner := NewToolRunner(ToolRunnerConfig{
			AllowPageRelay: true,
			Timeout:        2 * time.Second,
		})
		sendResp := func([]*genai.FunctionResponse) error { return nil }
		runner.Dispatch(
			t.Context(),
			&genai.LiveServerToolCall{
				FunctionCalls: []*genai.FunctionCall{{ID: "gen-close", Name: "stream_logs"}},
			},
			func(any) {},
			nil,
			sendResp,
			nil,
		)
		if !runner.CompletePageCallWithOptions(
			"gen-close", "", map[string]any{"chunk": 1}, "", 2,
			nil, nil, sendResp, nil,
			PageCallOptions{WillContinue: Bool(true)},
		) {
			t.Fatal("initial streaming chunk returned false")
		}
		runner.Close()
		if runner.CompletePageCallWithOptions(
			"gen-close", "", map[string]any{"chunk": 2}, "", 2,
			nil, nil, sendResp, nil,
			PageCallOptions{WillContinue: Bool(false)},
		) {
			t.Error("call after Close() returned true, want false")
		}
	})

	t.Run("timeout_cleans_up_streaming_pending_call", func(t *testing.T) {
		runner := NewToolRunner(ToolRunnerConfig{
			AllowPageRelay: true,
			Timeout:        40 * time.Millisecond,
		})
		defer runner.Close()

		timedOut := make(chan []*genai.FunctionResponse, 1)
		sendResp := func(r []*genai.FunctionResponse) error {
			if len(r) > 0 && r[0].Response["error"] != nil {
				timedOut <- r
			}
			return nil
		}
		runner.Dispatch(
			t.Context(),
			&genai.LiveServerToolCall{
				FunctionCalls: []*genai.FunctionCall{{ID: "gen-timeout", Name: "stream_logs"}},
			},
			func(any) {},
			nil,
			sendResp,
			nil,
		)
		if !runner.CompletePageCallWithOptions(
			"gen-timeout", "", map[string]any{"chunk": 1}, "", 2,
			nil, nil, sendResp, nil,
			PageCallOptions{WillContinue: Bool(true)},
		) {
			t.Fatal("initial streaming chunk returned false")
		}

		select {
		case resps := <-timedOut:
			if len(resps) != 1 || resps[0].ID != "gen-timeout" {
				t.Fatalf("unexpected timeout response: %+v", resps)
			}
		case <-time.After(1 * time.Second):
			t.Fatal("timed out waiting for streaming page call timeout")
		}

		if runner.CompletePageCallWithOptions(
			"gen-timeout", "", map[string]any{"chunk": 2}, "", 2,
			nil, nil, sendResp, nil,
			PageCallOptions{WillContinue: Bool(false)},
		) {
			t.Error("call after timeout returned true, want false")
		}
	})

	t.Run("preserves_relay_and_pending_security_invariants", func(t *testing.T) {
		disabledRunner := NewToolRunner(ToolRunnerConfig{AllowPageRelay: false})
		defer disabledRunner.Close()
		var called int
		if disabledRunner.CompletePageCallWithOptions(
			"forged-id", "evil", map[string]any{"ok": true}, "", 1,
			nil, nil, func([]*genai.FunctionResponse) error { called++; return nil }, nil,
			PageCallOptions{Scheduling: "INTERRUPT", WillContinue: Bool(true)},
		) {
			t.Error("CompletePageCallWithOptions(AllowPageRelay=false) = true, want false")
		}

		enabledRunner := NewToolRunner(ToolRunnerConfig{AllowPageRelay: true, Timeout: time.Second})
		defer enabledRunner.Close()
		if enabledRunner.CompletePageCallWithOptions(
			"unknown-id", "evil", map[string]any{"ok": true}, "", 1,
			nil, nil, func([]*genai.FunctionResponse) error { called++; return nil }, nil,
			PageCallOptions{Scheduling: "INTERRUPT", WillContinue: Bool(true)},
		) {
			t.Error("CompletePageCallWithOptions(unknown-id) = true, want false")
		}
		if called != 0 {
			t.Errorf("sendResponses called %d times, want 0", called)
		}
	})
}

func TestToolRunner_MultimodalFunctionResponseParts(t *testing.T) {
	t.Run("server_tool_meta_parts", func(t *testing.T) {
		reg := NewFuncRegistry()
		pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A}
		reg.RegisterWithMeta(FuncSpec{
			Declaration: &genai.FunctionDeclaration{Name: "render_chart"},
		}, func(_ context.Context, _ map[string]any) (map[string]any, ToolResponseMeta, error) {
			return map[string]any{"ok": true}, ToolResponseMeta{
				Parts: []*genai.FunctionResponsePart{
					genai.NewFunctionResponsePartFromBytes(pngBytes, "image/png"),
				},
			}, nil
		})

		runner := NewToolRunner(ToolRunnerConfig{Registry: reg, Timeout: time.Second})
		defer runner.Close()

		gotCh := make(chan []*genai.FunctionResponse, 1)
		runner.Dispatch(
			context.Background(),
			&genai.LiveServerToolCall{FunctionCalls: []*genai.FunctionCall{{ID: "srv-img-1", Name: "render_chart"}}},
			func(any) {},
			nil,
			func(resps []*genai.FunctionResponse) error {
				gotCh <- resps
				return nil
			},
			nil,
		)

		select {
		case resps := <-gotCh:
			if len(resps) != 1 || len(resps[0].Parts) != 1 || resps[0].Parts[0].InlineData == nil {
				t.Fatalf("server FunctionResponse.Parts = %+v, want 1 InlineData part", resps)
			}
			if got := resps[0].Parts[0].InlineData.MIMEType; got != "image/png" {
				t.Errorf("InlineData.MIMEType = %q, want %q", got, "image/png")
			}
			if string(resps[0].Parts[0].InlineData.Data) != string(pngBytes) {
				t.Errorf("InlineData.Data = %x, want %x", resps[0].Parts[0].InlineData.Data, pngBytes)
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for server multimodal FunctionResponse")
		}
	})

	t.Run("page_call_options_parts_combined_with_image", func(t *testing.T) {
		runner := NewToolRunner(ToolRunnerConfig{
			AllowPageRelay:   true,
			SeeVisualResults: true,
			Timeout:          time.Second,
		})
		defer runner.Close()

		runner.Dispatch(
			context.Background(),
			&genai.LiveServerToolCall{FunctionCalls: []*genai.FunctionCall{{ID: "page-img-1", Name: "capture"}}},
			func(any) {},
			nil,
			func([]*genai.FunctionResponse) error { return nil },
			nil,
		)

		extraPart := genai.NewFunctionResponsePartFromBytes([]byte("extra"), "image/png")
		imgURL := "data:image/jpeg;base64,/9j/4A=="
		var got []*genai.FunctionResponse
		ok := runner.CompletePageCallWithOptions(
			"page-img-1", "capture", map[string]any{"ok": true}, imgURL, 5,
			nil, nil,
			func(resps []*genai.FunctionResponse) error {
				got = resps
				return nil
			},
			nil,
			PageCallOptions{Parts: []*genai.FunctionResponsePart{extraPart}},
		)
		if !ok {
			t.Fatal("CompletePageCallWithOptions = false, want true")
		}
		if len(got) != 1 || len(got[0].Parts) != 2 {
			t.Fatalf("FunctionResponse.Parts = %+v, want 2 parts", got)
		}
		if got[0].Parts[0].InlineData.MIMEType != "image/png" || got[0].Parts[1].InlineData.MIMEType != "image/jpeg" {
			t.Errorf("Parts MIME types = [%q, %q], want [image/png, image/jpeg]",
				got[0].Parts[0].InlineData.MIMEType, got[0].Parts[1].InlineData.MIMEType)
		}
	})
}
