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

package managedagent

import (
	"context"
	"net/http"

	"github.com/ghchinoy/livebridge"
)

// DefaultSessionAlertBuffer is the default per-session AlertBus buffer size
// created by [NewSessionSetup].
const DefaultSessionAlertBuffer = 16

type sessionSetupOptions struct {
	alertBuffer   int
	formatAlert   func(livebridge.Alert) (prompt string, browserMsg any)
	customize     func(r *http.Request, spec livebridge.SessionSpec, cfg *CoordinatorConfig) error
	onCoordinator func(r *http.Request, coord *Coordinator)
}

// SessionSetupOption configures [NewSessionSetup].
type SessionSetupOption func(*sessionSetupOptions)

// WithAlertBuffer overrides the per-session AlertBus buffer size used by
// [NewSessionSetup] (defaults to [DefaultSessionAlertBuffer]).
func WithAlertBuffer(size int) SessionSetupOption {
	return func(o *sessionSetupOptions) {
		if size > 0 {
			o.alertBuffer = size
		}
	}
}

// WithFormatAlert overrides [FormatAlert] for formatting alerts published by
// the per-session [Coordinator].
func WithFormatAlert(fn func(livebridge.Alert) (prompt string, browserMsg any)) SessionSetupOption {
	return func(o *sessionSetupOptions) {
		if fn != nil {
			o.formatAlert = fn
		}
	}
}

// WithCoordinatorConfigFunc inspects or adjusts the per-session
// [CoordinatorConfig] before [NewCoordinator] runs (for example, setting
// InitialEnvironmentID or SystemInstruction from the HTTP request or
// SessionSpec). NewSessionSetup always enforces a private per-session AlertBus
// so concurrent sessions never receive each other's sandbox alerts.
func WithCoordinatorConfigFunc(fn func(r *http.Request, spec livebridge.SessionSpec, cfg *CoordinatorConfig) error) SessionSetupOption {
	return func(o *sessionSetupOptions) {
		o.customize = fn
	}
}

// WithOnCoordinator observes each newly constructed per-session [Coordinator]
// before the Gemini Live connection is dialed.
func WithOnCoordinator(fn func(r *http.Request, coord *Coordinator)) SessionSetupOption {
	return func(o *sessionSetupOptions) {
		o.onCoordinator = fn
	}
}

// NewSessionSetup returns a [livebridge.FixedHandlerConfig.SessionSetup] /
// [livebridge.DynamicHandlerConfig.SessionSetup] factory that wires a stateful
// per-session [Coordinator] into either standard handler.
//
// For every WebSocket session, the returned setup function:
//   - creates an isolated per-session [livebridge.AlertBus] (never sharing a bus
//     across concurrent sessions),
//   - constructs a per-session [Coordinator] bound to the session context,
//   - registers delegate_sandbox_task, get_sandbox_status, and
//     cancel_sandbox_task onto a per-session [livebridge.FuncRegistry] before
//     BuildConnectConfig runs,
//   - aligns SessionHooks.ToolTimeout with CoordinatorConfig.JobTimeout
//     (defaulting to [DefaultJobTimeout] = 4m so inline delegate_sandbox_task
//     calls are not prematurely cancelled at livebridge.DefaultToolTimeout = 2m),
//   - binds the live [*livebridge.Bridge] via [Coordinator.BindBridge], and
//   - registers [Coordinator.Close] for guaranteed deferred teardown.
func NewSessionSetup(
	baseCfg CoordinatorConfig,
	opts ...SessionSetupOption,
) func(ctx context.Context, r *http.Request, spec livebridge.SessionSpec) (livebridge.SessionHooks, error) {
	o := sessionSetupOptions{
		alertBuffer: DefaultSessionAlertBuffer,
		formatAlert: FormatAlert,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}

	return func(ctx context.Context, r *http.Request, spec livebridge.SessionSpec) (livebridge.SessionHooks, error) {
		alerts := livebridge.NewAlertBus(o.alertBuffer)
		sessionCfg := baseCfg
		sessionCfg.Alerts = alerts

		if o.customize != nil {
			if err := o.customize(r, spec, &sessionCfg); err != nil {
				return livebridge.SessionHooks{}, err
			}
			// Always enforce per-session AlertBus isolation.
			sessionCfg.Alerts = alerts
		}

		coord, err := NewCoordinator(ctx, sessionCfg)
		if err != nil {
			return livebridge.SessionHooks{}, err
		}
		if o.onCoordinator != nil {
			o.onCoordinator(r, coord)
		}

		jobTimeout := sessionCfg.JobTimeout
		if jobTimeout <= 0 {
			jobTimeout = DefaultJobTimeout
		}

		return livebridge.SessionHooks{
			Registry:    coord.Registry(),
			ToolTimeout: jobTimeout,
			AlertBus:    alerts,
			FormatAlert: o.formatAlert,
			OnBridge:    coord.BindBridge,
			Close:       coord.Close,
		}, nil
	}
}
