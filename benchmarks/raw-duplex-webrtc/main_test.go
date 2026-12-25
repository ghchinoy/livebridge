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
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeInteractionsUpstream struct {
	mu      sync.Mutex
	revoked []string
	srv     *httptest.Server
}

func newFakeInteractionsUpstream(t *testing.T) *fakeInteractionsUpstream {
	t.Helper()
	f := &fakeInteractionsUpstream{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/v1beta")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && path == "/interactions":
			_, _ = io.WriteString(w, `{"id":"int_raw_1","model":"gemini-live-duplex-1","status":"in_progress"}`)
		case r.Method == http.MethodPost && path == "/interactions/int_raw_1/auth_tokens":
			exp := time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339)
			_, _ = io.WriteString(w, `{"auth_token":"tok_raw_123","expire_time":"`+exp+`"}`)
		case r.Method == http.MethodPost && path == "/interactions/int_raw_1:webrtc":
			var in struct {
				Offer string `json:"offer_sdp"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			_, _ = io.WriteString(w, `{"answer_sdp":"v=0 answer-`+in.Offer+`"}`)
		case r.Method == http.MethodDelete && strings.HasPrefix(path, "/interactions/int_raw_1/auth_tokens/"):
			f.revoked = append(f.revoked, strings.TrimPrefix(path, "/interactions/int_raw_1/auth_tokens/"))
			_, _ = io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestRawDuplexWebRTC_EndToEndBrokerFlow(t *testing.T) {
	up := newFakeInteractionsUpstream(t)
	srv := httptest.NewServer(newMux(brokerConfig{
		BaseURL:      up.srv.URL + "/v1beta",
		APIKey:       "test-api-key",
		DefaultModel: defaultDuplexModel,
		DefaultVoice: defaultVoice,
	}))
	defer srv.Close()

	// 1. Embedded HTML must not import livebridge.
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	htmlBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || strings.Contains(string(htmlBytes), "livebridge") {
		t.Fatalf("GET / status=%d or unexpected livebridge reference in raw baseline", resp.StatusCode)
	}

	// 2. Missing or disallowed Origin rejected with 403.
	noOriginResp, err := http.Post(srv.URL+"/api/live/duplex", "application/json", strings.NewReader(`{"offerSdp":"v=0"}`))
	if err != nil {
		t.Fatalf("POST without Origin failed: %v", err)
	}
	_ = noOriginResp.Body.Close()
	if noOriginResp.StatusCode != http.StatusForbidden {
		t.Errorf("missing Origin status = %d, want 403", noOriginResp.StatusCode)
	}

	// 3. Create session with same-origin header.
	createReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/live/duplex", bytes.NewBufferString(`{"offerSdp":"offer-1","backchannel":"HIGH","interruption":"LOW"}`))
	createReq.Header.Set("Origin", srv.URL)
	createReq.Header.Set("Content-Type", "application/json")
	createResp, err := http.DefaultClient.Do(createReq)
	if err != nil {
		t.Fatalf("POST /api/live/duplex failed: %v", err)
	}
	var created createResponse
	_ = json.NewDecoder(createResp.Body).Decode(&created)
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusOK || created.InteractionID != "int_raw_1" || created.SessionToken == "" || !strings.Contains(created.AnswerSDP, "offer-1") {
		t.Fatalf("unexpected create response: status=%d body=%+v", createResp.StatusCode, created)
	}

	// 4. Tampered session token rejected on /tools.
	badToolReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/live/duplex/tools", bytes.NewBufferString(`{"callId":"c1","name":"get_server_time"}`))
	badToolReq.Header.Set("Origin", srv.URL)
	badToolReq.Header.Set(sessionHeader, created.SessionToken+"tampered")
	badToolResp, err := http.DefaultClient.Do(badToolReq)
	if err != nil {
		t.Fatalf("tampered /tools failed: %v", err)
	}
	_ = badToolResp.Body.Close()
	if badToolResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("tampered /tools status = %d, want 401", badToolResp.StatusCode)
	}

	// 5. Valid HMAC session token executes get_server_time.
	toolReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/live/duplex/tools", bytes.NewBufferString(`{"callId":"c1","name":"get_server_time"}`))
	toolReq.Header.Set("Origin", srv.URL)
	toolReq.Header.Set(sessionHeader, created.SessionToken)
	toolResp, err := http.DefaultClient.Do(toolReq)
	if err != nil {
		t.Fatalf("POST /tools failed: %v", err)
	}
	var toolOut map[string]any
	_ = json.NewDecoder(toolResp.Body).Decode(&toolOut)
	_ = toolResp.Body.Close()
	if toolResp.StatusCode != http.StatusOK || toolOut["isError"] != false {
		t.Fatalf("POST /tools status=%d body=%+v", toolResp.StatusCode, toolOut)
	}

	// 6. Warm reconnect proxies new SDP answer.
	recReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/live/duplex/reconnect", bytes.NewBufferString(`{"interactionId":"int_raw_1","offerSdp":"offer-2"}`))
	recReq.Header.Set("Origin", srv.URL)
	recReq.Header.Set(sessionHeader, created.SessionToken)
	recResp, err := http.DefaultClient.Do(recReq)
	if err != nil {
		t.Fatalf("POST /reconnect failed: %v", err)
	}
	var recOut map[string]string
	_ = json.NewDecoder(recResp.Body).Decode(&recOut)
	_ = recResp.Body.Close()
	if recResp.StatusCode != http.StatusOK || !strings.Contains(recOut["answerSdp"], "offer-2") {
		t.Fatalf("POST /reconnect status=%d body=%+v", recResp.StatusCode, recOut)
	}

	// 7. DELETE revokes upstream token.
	delReq, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/live/duplex", nil)
	delReq.Header.Set("Origin", srv.URL)
	delReq.Header.Set(sessionHeader, created.SessionToken)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE failed: %v", err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE status = %d, want 200", delResp.StatusCode)
	}

	up.mu.Lock()
	revoked := append([]string(nil), up.revoked...)
	up.mu.Unlock()
	if len(revoked) != 1 || revoked[0] != "tok_raw_123" {
		t.Errorf("revoked tokens = %v, want [tok_raw_123]", revoked)
	}
	if strings.Contains(created.SessionToken, "tok_raw_123") {
		t.Errorf("SessionToken leaked upstream auth token in cleartext")
	}
	if _, encoded, ok := strings.Cut(created.SessionToken, "."); ok {
		if raw, decErr := base64.RawURLEncoding.DecodeString(encoded); decErr == nil && strings.Contains(string(raw), "tok_raw_123") {
			t.Errorf("base64url-decoded SessionToken exposed upstream auth token in cleartext")
		}
	}

	// 8. DNS-rebinding Host header must be rejected with 421 Misdirected Request.
	rebindReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/live/duplex", strings.NewReader(`{"offerSdp":"v=0"}`))
	rebindReq.Host = "evil.example"
	rebindReq.Header.Set("Origin", "http://evil.example")
	rebindResp, err := http.DefaultClient.Do(rebindReq)
	if err != nil {
		t.Fatalf("DNS rebind request failed: %v", err)
	}
	_ = rebindResp.Body.Close()
	if rebindResp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("DNS-rebound Host status = %d, want 421", rebindResp.StatusCode)
	}

	// 9. Cross-port loopback, cross-scheme, and malformed origins must be rejected with 403.
	for _, badOrigin := range []string{
		"http://localhost:9999",
		strings.Replace(srv.URL, "http://", "https://", 1),
		srv.URL + "/extra",
		strings.Replace(srv.URL, "http://", "http://user@", 1),
	} {
		req, _ := http.NewRequest(http.MethodOptions, srv.URL+"/api/live/duplex", nil)
		req.Header.Set("Origin", badOrigin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("bad origin %q request failed: %v", badOrigin, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("Origin=%q status = %d, want 403", badOrigin, resp.StatusCode)
		}
		if acao := resp.Header.Get("Access-Control-Allow-Origin"); acao != "" {
			t.Errorf("Origin=%q reflected Access-Control-Allow-Origin=%q, want empty", badOrigin, acao)
		}
	}
}
