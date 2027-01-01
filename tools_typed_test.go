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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/genai"
)

type typedLookupInput struct {
	Query  string   `json:"query" description:"Search query."`
	Region string   `json:"region" enum:"us-east-1,eu-west-1,ap-south-1"`
	Limit  int      `json:"limit,omitempty" jsonschema_description:"Max results."`
	Tags   []string `json:"tags,omitempty"`
	Hidden string   `json:"-"`
}

type typedLookupOutput struct {
	Count   int    `json:"count"`
	Summary string `json:"summary"`
}

func TestRegisterTyped_SchemaInferenceAndExecution(t *testing.T) {
	reg := NewFuncRegistry()

	var seenTool string
	reg.Use(func(next ToolFuncWithMeta) ToolFuncWithMeta {
		return func(ctx context.Context, args map[string]any) (map[string]any, ToolResponseMeta, error) {
			if meta, ok := ToolCallContextFrom(ctx); ok {
				seenTool = meta.ToolName
			}
			return next(ctx, args)
		}
	})

	err := RegisterTypedSpec(reg, TypedToolSpec{
		Name:        "lookup_incidents",
		Description: "Looks up recent incidents.",
		Behavior:    "NON_BLOCKING",
		Scheduling:  "WHEN_IDLE",
	}, func(_ context.Context, in typedLookupInput) (typedLookupOutput, error) {
		return typedLookupOutput{
			Count:   in.Limit,
			Summary: in.Region + ":" + in.Query + ":" + strings.Join(in.Tags, ","),
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterTypedSpec: %v", err)
	}

	decls := reg.Declarations()
	if len(decls) != 1 {
		t.Fatalf("len(Declarations) = %d, want 1", len(decls))
	}
	schema, ok := decls[0].ParametersJsonSchema.(map[string]any)
	if !ok {
		t.Fatalf("ParametersJsonSchema type = %T, want map[string]any", decls[0].ParametersJsonSchema)
	}
	props, _ := schema["properties"].(map[string]any)
	if _, hasHidden := props["Hidden"]; hasHidden {
		t.Fatal("expected json:\"-\" field Hidden to be omitted from schema")
	}
	regionProp, _ := props["region"].(map[string]any)
	if enums, _ := regionProp["enum"].([]any); len(enums) != 3 {
		t.Fatalf("region enum = %v, want 3 items", regionProp["enum"])
	}
	reqFields, _ := schema["required"].([]string)
	if len(reqFields) != 2 || reqFields[0] != "query" || reqFields[1] != "region" {
		t.Fatalf("required = %v, want [query region]", reqFields)
	}

	ctx := WithToolCallContext(t.Context(), ToolCallContext{ToolName: "lookup_incidents"})
	res := reg.Execute(ctx, "lookup_incidents", map[string]any{
		"query":  "503",
		"region": "eu-west-1",
		"limit":  5,
		"tags":   []string{"p1", "checkout"},
	})
	if res["error"] != nil {
		t.Fatalf("Execute returned error: %+v", res)
	}
	if seenTool != "lookup_incidents" {
		t.Fatalf("middleware ToolName = %q, want lookup_incidents", seenTool)
	}
	if got := res["summary"]; got != "eu-west-1:503:p1,checkout" {
		t.Fatalf("summary = %v, want eu-west-1:503:p1,checkout", got)
	}
}

func TestOriginPolicy_ProtectMutation(t *testing.T) {
	p := NewOriginPolicy("https://trusted.example")
	h := p.ProtectMutation(true, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Disallowed origin -> 403 + Vary: Origin.
	req := httptest.NewRequest(http.MethodPost, "https://api.example/mutate", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disallowed origin status = %d, want 403", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Origin") {
		t.Fatalf("expected Vary: Origin header, got %q", rec.Header().Get("Vary"))
	}

	// Allowed origin with non-JSON Content-Type -> 415.
	req = httptest.NewRequest(http.MethodPost, "https://api.example/mutate", strings.NewReader("plain"))
	req.Header.Set("Origin", "https://trusted.example")
	req.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("non-JSON content-type status = %d, want 415", rec.Code)
	}

	// Allowed origin + application/json -> 200.
	req = httptest.NewRequest(http.MethodPost, "https://api.example/mutate", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://trusted.example")
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid mutation status = %d, want 200", rec.Code)
	}

	// Spoofed prefix application/json-foo -> 415.
	req = httptest.NewRequest(http.MethodPost, "https://api.example/mutate", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://trusted.example")
	req.Header.Set("Content-Type", "application/json-foo")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("spoofed json prefix status = %d, want 415", rec.Code)
	}
}

type embeddedBase struct {
	Tenant string `json:"tenant"`
	Shared string `json:"shared"`
}

type advancedTypedInput struct {
	embeddedBase
	Shared   string    `json:"shared,omitempty"` // shadows embeddedBase.Shared
	Since    time.Time `json:"since"`
	Priority int       `json:"priority" enum:"1,2,3"`
}

func TestRegisterTyped_EmbeddedTimeEnumsInterfaceAndPointer(t *testing.T) {
	reg := NewFuncRegistry()

	// Interface input must be rejected.
	if err := RegisterTyped[any, map[string]any](reg, "bad_iface", "rejects any", func(_ context.Context, _ any) (map[string]any, error) {
		return nil, nil
	}); err == nil {
		t.Fatal("RegisterTyped[any] succeeded, want error")
	}

	// Pointer input must allocate non-nil struct on empty/null args.
	if err := RegisterTyped[*advancedTypedInput, map[string]any](reg, "ptr_tool", "handles ptr", func(_ context.Context, in *advancedTypedInput) (map[string]any, error) {
		if in == nil {
			t.Fatal("pointer input was nil on empty payload")
		}
		return map[string]any{"tenant": in.Tenant, "priority": in.Priority}, nil
	}); err != nil {
		t.Fatalf("RegisterTyped[*advancedTypedInput]: %v", err)
	}

	decls := reg.Declarations()
	schema := decls[0].ParametersJsonSchema.(map[string]any)
	props := schema["properties"].(map[string]any)

	// Embedded struct must be flattened.
	if _, hasEmbedded := props["embeddedBase"]; hasEmbedded {
		t.Fatalf("embedded struct was not flattened: %+v", props)
	}
	if _, hasTenant := props["tenant"]; !hasTenant {
		t.Fatalf("missing flattened field tenant: %+v", props)
	}
	// time.Time must be string + date-time format.
	sinceProp := props["since"].(map[string]any)
	if sinceProp["type"] != "string" || sinceProp["format"] != "date-time" {
		t.Fatalf("time.Time schema = %+v, want string/date-time", sinceProp)
	}
	// Numeric enum must store integer values, not strings.
	prioProp := props["priority"].(map[string]any)
	enums := prioProp["enum"].([]any)
	if len(enums) != 3 || enums[0] != int64(1) || enums[2] != int64(3) {
		t.Fatalf("numeric enum = %#v, want [int64(1) int64(2) int64(3)]", enums)
	}

	// Execute with nil/empty args -> non-nil pointer.
	res := reg.Execute(t.Context(), "ptr_tool", nil)
	if res["error"] != nil {
		t.Fatalf("Execute(nil) returned error: %+v", res)
	}
}

func TestBuildConnectConfig_DeduplicatesToolsAndRejectsSwappedVoice(t *testing.T) {
	// Swapped avatar name in VoiceName must error.
	_, err := BuildConnectConfig(SessionSpec{
		Mode:      ModeAudio,
		VoiceName: "Kira",
	})
	if err == nil || !strings.Contains(err.Error(), "avatar preset") {
		t.Fatalf("BuildConnectConfig(VoiceName=Kira) err = %v, want avatar preset error", err)
	}

	// Duplicate tool name across ServerDeclarations and PageDeclarations must deduplicate (server wins).
	cfg, err := BuildConnectConfig(SessionSpec{
		Mode:      ModeAudio,
		VoiceName: "Puck",
		ServerDeclarations: []*genai.FunctionDeclaration{
			{Name: "lookup", Description: "server version"},
		},
		PageDeclarations: []*genai.FunctionDeclaration{
			{Name: "lookup", Description: "page duplicate"},
			{Name: "highlight", Description: "page only"},
		},
	})
	if err != nil {
		t.Fatalf("BuildConnectConfig: %v", err)
	}
	decls := cfg.Tools[0].FunctionDeclarations
	if len(decls) != 2 {
		t.Fatalf("len(FunctionDeclarations) = %d, want 2 (deduplicated)", len(decls))
	}
	if decls[0].Name != "lookup" || decls[0].Description != "server version" || decls[1].Name != "highlight" {
		t.Fatalf("unexpected decls: %+v", decls)
	}
}

func TestOwnerAlertBuses_IsolatesOwnersAndBacklog(t *testing.T) {
	pool := NewOwnerAlertBuses(4)

	// Publish to Alice before she subscribes (backlog).
	pool.Publish("iap:alice@example.com", Alert{ID: "a-backlog", Text: "alice secret"})

	// Subscribe Bob first: must NOT receive Alice's backlog or live alerts.
	bobCh, bobUnsub := pool.ForOwner("iap:bob@example.com").Subscribe()
	defer bobUnsub()

	aliceCh, aliceUnsub := pool.ForOwner("iap:alice@example.com").Subscribe()
	defer aliceUnsub()

	select {
	case got := <-aliceCh:
		if got.ID != "a-backlog" {
			t.Fatalf("Alice backlog = %q, want a-backlog", got.ID)
		}
	default:
		t.Fatal("Alice did not receive her backlog alert")
	}

	pool.Publish("iap:alice@example.com", Alert{ID: "a-live", Text: "alice live"})
	select {
	case got := <-aliceCh:
		if got.ID != "a-live" {
			t.Fatalf("Alice live = %q, want a-live", got.ID)
		}
	default:
		t.Fatal("Alice did not receive her live alert")
	}

	select {
	case leaked := <-bobCh:
		t.Fatalf("Bob received Alice's alert: %+v", leaked)
	default:
	}
}
