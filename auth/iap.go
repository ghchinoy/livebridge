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

package auth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"strings"

	"google.golang.org/api/idtoken"
)

const (
	// DefaultIAPHeader is the HTTP header injected by Google Cloud
	// Identity-Aware Proxy containing the signed ES256 JWT assertion.
	DefaultIAPHeader = "X-Goog-IAP-JWT-Assertion"

	// DefaultIAPIssuer is the standard JWT issuer claim for Google Cloud IAP.
	DefaultIAPIssuer = "https://cloud.google.com/iap"

	// EnvIAPAudience is the environment variable read by NewIAPAuthenticatorFromEnv.
	EnvIAPAudience = "IAP_AUDIENCE"
)

// IAPValidator validates a raw JWT assertion against an expected audience.
// Its signature matches google.golang.org/api/idtoken.Validate so callers can
// inject a hermetic stub in unit tests.
type IAPValidator func(ctx context.Context, token, audience string) (*idtoken.Payload, error)

// IAPConfig configures Google Cloud IAP JWT verification.
type IAPConfig struct {
	// Audience is the required expected JWT "aud" claim for IAP
	// (for example "/projects/123456789/global/backendServices/987654321"
	// or "/projects/123456789/apps/my-project").
	Audience string

	// Header is the HTTP request header carrying the IAP JWT assertion.
	// Defaults to DefaultIAPHeader ("X-Goog-IAP-JWT-Assertion").
	Header string

	// ExpectedIssuer optionally restricts the JWT "iss" claim. When empty and
	// DisableIssuerCheck is false, DefaultIAPIssuer ("https://cloud.google.com/iap")
	// is enforced for tokens produced by idtoken.Validate (and whenever a
	// custom Validator populates Payload.Issuer).
	ExpectedIssuer string

	// DisableIssuerCheck disables JWT "iss" verification.
	DisableIssuerCheck bool

	// Validator verifies the JWT signature, expiry, and audience.
	// Defaults to google.golang.org/api/idtoken.Validate.
	Validator IAPValidator
}

// IAPAuthenticator verifies Google Cloud IAP JWT assertions and extracts
// Subject ("sub") and Email ("email") into an Identity.
type IAPAuthenticator struct {
	audience           string
	header             string
	expectedIssuer     string
	requireIssuerClaim bool
	disableIssuerCheck bool
	validator          IAPValidator
}

// NewIAPAuthenticator validates cfg and constructs an IAPAuthenticator.
// It returns an error if cfg.Audience is empty.
func NewIAPAuthenticator(cfg IAPConfig) (*IAPAuthenticator, error) {
	aud := strings.TrimSpace(cfg.Audience)
	if aud == "" {
		return nil, errors.New("auth: IAPConfig.Audience is required")
	}
	header := strings.TrimSpace(cfg.Header)
	if header == "" {
		header = DefaultIAPHeader
	}
	validator := cfg.Validator
	usingDefaultValidator := validator == nil
	if usingDefaultValidator {
		validator = idtoken.Validate
	}

	expectedIssuer := strings.TrimSpace(cfg.ExpectedIssuer)
	requireIssuerClaim := false
	if !cfg.DisableIssuerCheck {
		if expectedIssuer != "" {
			requireIssuerClaim = true
		} else {
			expectedIssuer = DefaultIAPIssuer
			requireIssuerClaim = usingDefaultValidator
		}
	}

	return &IAPAuthenticator{
		audience:           aud,
		header:             header,
		expectedIssuer:     expectedIssuer,
		requireIssuerClaim: requireIssuerClaim,
		disableIssuerCheck: cfg.DisableIssuerCheck,
		validator:          validator,
	}, nil
}

// NewIAPAuthenticatorFromEnv constructs an IAPAuthenticator using the
// IAP_AUDIENCE environment variable.
func NewIAPAuthenticatorFromEnv() (*IAPAuthenticator, error) {
	return NewIAPAuthenticator(IAPConfig{
		Audience: os.Getenv(EnvIAPAudience),
	})
}

// Authenticate extracts and validates the IAP JWT assertion on r.
// Raw JWT values are never included in returned errors or logs.
func (a *IAPAuthenticator) Authenticate(r *http.Request) (Identity, error) {
	if a == nil {
		return Identity{}, ErrUnauthenticated
	}
	token := strings.TrimSpace(r.Header.Get(a.header))
	if token == "" {
		return Identity{}, ErrUnauthenticated
	}

	payload, err := a.validator(r.Context(), token, a.audience)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: IAP assertion validation failed", ErrInvalidToken)
	}
	if payload == nil {
		return Identity{}, fmt.Errorf("%w: empty IAP payload", ErrInvalidToken)
	}

	if !a.disableIssuerCheck && a.expectedIssuer != "" {
		if payload.Issuer != "" && payload.Issuer != a.expectedIssuer {
			return Identity{}, fmt.Errorf("%w: unexpected IAP issuer", ErrInvalidToken)
		}
		if a.requireIssuerClaim && payload.Issuer == "" {
			return Identity{}, fmt.Errorf("%w: missing IAP issuer", ErrInvalidToken)
		}
	}

	sub := strings.TrimSpace(payload.Subject)
	if sub == "" && payload.Claims != nil {
		if rawSub, ok := payload.Claims["sub"].(string); ok {
			sub = strings.TrimSpace(rawSub)
		}
	}
	if sub == "" {
		return Identity{}, fmt.Errorf("%w: missing IAP subject", ErrInvalidToken)
	}

	var email string
	if payload.Claims != nil {
		if rawEmail, ok := payload.Claims["email"].(string); ok {
			email = strings.TrimSpace(rawEmail)
		}
	}

	var claims map[string]any
	if payload.Claims != nil {
		claims = maps.Clone(payload.Claims)
	}

	return Identity{
		Subject:  sub,
		Email:    email,
		Provider: "iap",
		Claims:   claims,
	}, nil
}

// Middleware wraps next with IAP authentication.
func (a *IAPAuthenticator) Middleware(next http.Handler) http.Handler {
	return Middleware(a, next)
}
