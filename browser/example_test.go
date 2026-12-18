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

package browser_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/ghchinoy/livebridge/browser"
)

func ExampleHandler() {
	handler := browser.Handler()

	// Initial GET returns the embedded ES module and a strong SHA-256 ETag.
	req := httptest.NewRequest(http.MethodGet, "/livebridge.js", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	etag := rec.Header().Get("ETag")
	fmt.Println("initial:", rec.Code, rec.Header().Get("Content-Type"), etag == browser.ETag())

	// Conditional GET with matching If-None-Match returns 304 Not Modified.
	req304 := httptest.NewRequest(http.MethodGet, "/livebridge.js", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	handler.ServeHTTP(rec304, req304)

	fmt.Println("cached:", rec304.Code, rec304.Body.Len())
	// Output:
	// initial: 200 text/javascript; charset=utf-8 true
	// cached: 304 0
}

func ExampleJS() {
	bundle := browser.JS()
	etag := browser.ETag()

	fmt.Println("non-empty bundle:", len(bundle) > 0)
	fmt.Println("quoted etag:", strings.HasPrefix(etag, `"`) && strings.HasSuffix(etag, `"`))
	// Output:
	// non-empty bundle: true
	// quoted etag: true
}
