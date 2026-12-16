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
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/credentials"
	"google.golang.org/genai/interactions/models/interactions"
	"google.golang.org/genai/interactions/models/operations"
)

const (
	redactedSecret      = "[REDACTED]"
	maxCredentialPages  = 20
	credentialsPageSize = 100
)

var (
	credentialIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)
	envVarNamePattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// CredentialKind identifies the type of a server-managed v1beta/credentials resource.
type CredentialKind string

const (
	CredentialKindBearerToken CredentialKind = CredentialKind(credentials.TypeBearerToken)
	CredentialKindEnvVar      CredentialKind = CredentialKind(credentials.TypeEnvironmentVariable)
	CredentialKindOAuth2      CredentialKind = CredentialKind(credentials.TypeOauth2)
)

// InjectionLocation controls where an environment-variable credential may be
// injected by the Managed Agents egress proxy on outbound HTTP requests.
type InjectionLocation string

const (
	InjectHeader InjectionLocation = InjectionLocation(credentials.InjectionLocationEnumHeader)
	InjectQuery  InjectionLocation = InjectionLocation(credentials.InjectionLocationEnumQuery)
	InjectBody   InjectionLocation = InjectionLocation(credentials.InjectionLocationEnumBody)
)

// CredentialRef holds non-secret metadata for a server-managed write-only
// v1beta/credentials resource stored in Google-managed Secret Manager. Secret
// values are never returned by the API or stored in CredentialRef.
type CredentialRef struct {
	ID         string         `json:"id"`
	Kind       CredentialKind `json:"kind,omitempty"`
	Status     string         `json:"status,omitempty"`
	CreateTime time.Time      `json:"createTime,omitempty"`
	UpdateTime time.Time      `json:"updateTime,omitempty"`
}

// BearerCredentialInput supplies write-only parameters for creating an HTTP
// Bearer token credential on the Managed Agents egress proxy.
type BearerCredentialInput struct {
	ID         string
	Token      string
	HeaderName string
	Prefix     *string
}

// LogValue implements [slog.LogValuer], redacting Token so secret material can
// never leak into structured logs.
func (in BearerCredentialInput) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", in.ID),
		slog.String("headerName", in.HeaderName),
		slog.String("token", redactedSecret),
	)
}

// String redacts Token if formatted via fmt.
func (in BearerCredentialInput) String() string {
	return fmt.Sprintf("BearerCredentialInput{ID:%q, HeaderName:%q, Token:%s}", in.ID, in.HeaderName, redactedSecret)
}

// GoString redacts Token if formatted via %#v.
func (in BearerCredentialInput) GoString() string { return in.String() }

// EnvCredentialInput supplies write-only parameters for creating an environment
// variable credential injected by the Managed Agents egress proxy.
type EnvCredentialInput struct {
	ID                 string
	Value              string
	InjectionLocations []InjectionLocation
	TrustedDomains     []string
}

// LogValue implements [slog.LogValuer], redacting Value so secret material can
// never leak into structured logs.
func (in EnvCredentialInput) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", in.ID),
		slog.Any("trustedDomains", in.TrustedDomains),
		slog.String("value", redactedSecret),
	)
}

// String redacts Value if formatted via fmt.
func (in EnvCredentialInput) String() string {
	return fmt.Sprintf("EnvCredentialInput{ID:%q, TrustedDomains:%v, Value:%s}", in.ID, in.TrustedDomains, redactedSecret)
}

// GoString redacts Value if formatted via %#v.
func (in EnvCredentialInput) GoString() string { return in.String() }

// OAuth2CredentialInput supplies write-only parameters for creating an OAuth2
// refresh-token credential managed by the Managed Agents egress proxy.
type OAuth2CredentialInput struct {
	ID           string
	ClientID     string
	ClientSecret string
	RefreshToken string
	TokenURL     string
	Scopes       []string
}

// LogValue implements [slog.LogValuer], redacting ClientSecret and RefreshToken
// so secret material can never leak into structured logs.
func (in OAuth2CredentialInput) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", in.ID),
		slog.String("clientID", in.ClientID),
		slog.String("tokenURL", in.TokenURL),
		slog.String("clientSecret", redactedSecret),
		slog.String("refreshToken", redactedSecret),
	)
}

// String redacts ClientSecret and RefreshToken if formatted via fmt.
func (in OAuth2CredentialInput) String() string {
	return fmt.Sprintf("OAuth2CredentialInput{ID:%q, ClientID:%q, TokenURL:%q, ClientSecret:%s, RefreshToken:%s}",
		in.ID, in.ClientID, in.TokenURL, redactedSecret, redactedSecret)
}

// GoString redacts ClientSecret and RefreshToken if formatted via %#v.
func (in OAuth2CredentialInput) GoString() string { return in.String() }

// CredentialsStore manages write-only v1beta/credentials references on the
// Gemini Managed Agents egress proxy without storing or logging third-party
// secret values on the livebridge server.
type CredentialsStore interface {
	CreateBearer(ctx context.Context, in BearerCredentialInput) (CredentialRef, error)
	CreateEnvVar(ctx context.Context, in EnvCredentialInput) (CredentialRef, error)
	CreateOAuth2(ctx context.Context, in OAuth2CredentialInput) (CredentialRef, error)
	Get(ctx context.Context, id string) (CredentialRef, error)
	List(ctx context.Context) ([]CredentialRef, error)
	Delete(ctx context.Context, id string) error
}

// GenAICredentialsClient implements [CredentialsStore] using [*genai.Client]'s
// native Credentials service.
type GenAICredentialsClient struct {
	client *genai.Client
	logger *slog.Logger
}

// NewGenAICredentialsClient wraps an existing [*genai.Client] configured for
// the Gemini Developer API (v1beta).
func NewGenAICredentialsClient(client *genai.Client, logger *slog.Logger) (*GenAICredentialsClient, error) {
	if client == nil || client.Credentials == nil {
		return nil, errors.New("managedagent: genai client with Credentials service is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &GenAICredentialsClient{
		client: client,
		logger: logger,
	}, nil
}

// NewGenAICredentialsClientFromEnv constructs a [GenAICredentialsClient] using
// GEMINI_API_KEY or GOOGLE_API_KEY (v1beta).
func NewGenAICredentialsClientFromEnv(ctx context.Context, logger *slog.Logger) (*GenAICredentialsClient, error) {
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
	}
	if apiKey == "" {
		return nil, errors.New("managedagent: GEMINI_API_KEY or GOOGLE_API_KEY is required for v1beta/credentials")
	}
	baseURL := strings.TrimSpace(os.Getenv("GEMINI_FILES_BASE_URL"))
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		Backend: genai.BackendGeminiAPI,
		APIKey:  apiKey,
		HTTPOptions: genai.HTTPOptions{
			BaseURL:    baseURL,
			APIVersion: "v1beta",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("managedagent: creating Gemini credentials client: %w", err)
	}
	return NewGenAICredentialsClient(client, logger)
}

// ValidateCredentialID checks that id is a safe AIP-122 resource identifier.
func ValidateCredentialID(id string) (string, error) {
	trimmed := strings.TrimSpace(id)
	if !credentialIDPattern.MatchString(trimmed) {
		return "", fmt.Errorf("managedagent: invalid credential ID %q", trimmed)
	}
	return trimmed, nil
}

// CreateBearer registers a write-only HTTP Bearer token credential by ID.
func (c *GenAICredentialsClient) CreateBearer(ctx context.Context, in BearerCredentialInput) (CredentialRef, error) {
	id, err := ValidateCredentialID(in.ID)
	if err != nil {
		return CredentialRef{}, err
	}
	if strings.TrimSpace(in.Token) == "" {
		return CredentialRef{}, errors.New("managedagent: bearer credential token is required")
	}
	cfg := credentials.HTTPBearerConfig{
		ID:    id,
		Token: in.Token,
	}
	if h := strings.TrimSpace(in.HeaderName); h != "" {
		cfg.HeaderName = genai.Ptr(h)
	}
	if in.Prefix != nil {
		p := *in.Prefix
		cfg.Prefix = &p
	}

	res, err := c.client.Credentials.Create(ctx, operations.CreateCredentialRequest{
		Body: credentials.NewCredentialCreateParams(cfg),
	})
	if err != nil {
		return CredentialRef{}, fmt.Errorf("managedagent: creating bearer credential %q: %w", id, err)
	}
	ref := credentialRefFromSDK(res.GetCredential(), id, CredentialKindBearerToken)
	c.logger.Info("registered write-only credential", "id", ref.ID, "kind", ref.Kind, "status", ref.Status)
	return ref, nil
}

// CreateEnvVar registers a write-only environment variable credential by ID.
func (c *GenAICredentialsClient) CreateEnvVar(ctx context.Context, in EnvCredentialInput) (CredentialRef, error) {
	id, err := ValidateCredentialID(in.ID)
	if err != nil {
		return CredentialRef{}, err
	}
	if in.Value == "" {
		return CredentialRef{}, errors.New("managedagent: environment credential value is required")
	}
	if len(in.InjectionLocations) == 0 {
		return CredentialRef{}, errors.New("managedagent: at least one injection location is required")
	}
	locs := make([]credentials.InjectionLocationEnum, 0, len(in.InjectionLocations))
	for _, rawLoc := range in.InjectionLocations {
		loc := credentials.InjectionLocationEnum(strings.ToLower(strings.TrimSpace(string(rawLoc))))
		switch loc {
		case credentials.InjectionLocationEnumHeader,
			credentials.InjectionLocationEnumQuery,
			credentials.InjectionLocationEnumBody:
			locs = append(locs, loc)
		default:
			return CredentialRef{}, fmt.Errorf("managedagent: unsupported injection location %q", rawLoc)
		}
	}

	var domains []string
	for _, d := range in.TrustedDomains {
		trimmed := strings.TrimSpace(d)
		if trimmed != "" {
			domains = append(domains, trimmed)
		}
	}

	cfg := credentials.EnvironmentVariableConfig{
		ID:                id,
		Value:             in.Value,
		InjectionLocation: credentials.NewEnvironmentVariableConfigInjectionLocation(locs),
		TrustedDomains:    domains,
	}
	res, err := c.client.Credentials.Create(ctx, operations.CreateCredentialRequest{
		Body: credentials.NewCredentialCreateParams(cfg),
	})
	if err != nil {
		return CredentialRef{}, fmt.Errorf("managedagent: creating environment credential %q: %w", id, err)
	}
	ref := credentialRefFromSDK(res.GetCredential(), id, CredentialKindEnvVar)
	c.logger.Info("registered write-only credential", "id", ref.ID, "kind", ref.Kind, "status", ref.Status)
	return ref, nil
}

// CreateOAuth2 registers a write-only OAuth2 refresh-token credential by ID.
func (c *GenAICredentialsClient) CreateOAuth2(ctx context.Context, in OAuth2CredentialInput) (CredentialRef, error) {
	id, err := ValidateCredentialID(in.ID)
	if err != nil {
		return CredentialRef{}, err
	}
	clientID := strings.TrimSpace(in.ClientID)
	if clientID == "" {
		return CredentialRef{}, errors.New("managedagent: oauth2 clientID is required")
	}
	if in.ClientSecret == "" || in.RefreshToken == "" {
		return CredentialRef{}, errors.New("managedagent: oauth2 clientSecret and refreshToken are required")
	}
	tokenURL := strings.TrimSpace(in.TokenURL)
	u, err := url.Parse(tokenURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return CredentialRef{}, errors.New("managedagent: oauth2 tokenURL must be a valid https:// URL")
	}

	cfg := credentials.OAuth2Config{
		ID:           id,
		ClientID:     clientID,
		ClientSecret: in.ClientSecret,
		RefreshToken: in.RefreshToken,
		TokenURL:     tokenURL,
		Scopes:       slices.Clone(in.Scopes),
	}
	res, err := c.client.Credentials.Create(ctx, operations.CreateCredentialRequest{
		Body: credentials.NewCredentialCreateParams(cfg),
	})
	if err != nil {
		return CredentialRef{}, fmt.Errorf("managedagent: creating oauth2 credential %q: %w", id, err)
	}
	ref := credentialRefFromSDK(res.GetCredential(), id, CredentialKindOAuth2)
	c.logger.Info("registered write-only credential", "id", ref.ID, "kind", ref.Kind, "status", ref.Status)
	return ref, nil
}

// Get retrieves non-secret metadata for a server-managed credential by ID.
func (c *GenAICredentialsClient) Get(ctx context.Context, id string) (CredentialRef, error) {
	cleanID, err := ValidateCredentialID(id)
	if err != nil {
		return CredentialRef{}, err
	}
	res, err := c.client.Credentials.Get(ctx, operations.GetCredentialRequest{
		ID: cleanID,
	})
	if err != nil {
		return CredentialRef{}, fmt.Errorf("managedagent: getting credential %q: %w", cleanID, err)
	}
	if res == nil || res.Credential == nil {
		return CredentialRef{}, fmt.Errorf("managedagent: credential %q returned empty metadata", cleanID)
	}
	return credentialRefFromSDK(res.Credential, cleanID, ""), nil
}

// List returns non-secret metadata for all registered credentials in the project.
func (c *GenAICredentialsClient) List(ctx context.Context) ([]CredentialRef, error) {
	var out []CredentialRef
	pageToken := ""
	pageSize := credentialsPageSize

	for range maxCredentialPages {
		req := operations.ListCredentialsRequest{
			PageSize: &pageSize,
		}
		if pageToken != "" {
			tok := pageToken
			req.PageToken = &tok
		}
		res, err := c.client.Credentials.List(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("managedagent: listing credentials: %w", err)
		}
		body := res.GetCredentialListResponse()
		if body == nil {
			break
		}
		for i := range body.Credentials {
			cred := body.Credentials[i]
			out = append(out, credentialRefFromSDK(&cred, cred.ID, ""))
		}
		if body.NextPageToken == nil || *body.NextPageToken == "" {
			break
		}
		pageToken = *body.NextPageToken
	}
	return out, nil
}

// Delete revokes and removes a server-managed credential by ID.
func (c *GenAICredentialsClient) Delete(ctx context.Context, id string) error {
	cleanID, err := ValidateCredentialID(id)
	if err != nil {
		return err
	}
	if _, err := c.client.Credentials.Delete(ctx, operations.DeleteCredentialRequest{ID: cleanID}); err != nil {
		return fmt.Errorf("managedagent: deleting credential %q: %w", cleanID, err)
	}
	c.logger.Info("deleted write-only credential", "id", cleanID)
	return nil
}

func credentialRefFromSDK(cred *credentials.Credential, fallbackID string, fallbackKind CredentialKind) CredentialRef {
	ref := CredentialRef{
		ID:   fallbackID,
		Kind: fallbackKind,
	}
	if cred == nil {
		return ref
	}
	if cred.ID != "" {
		ref.ID = cred.ID
	}
	if cred.Type != nil && *cred.Type != "" {
		ref.Kind = CredentialKind(*cred.Type)
	}
	if cred.Status != nil {
		ref.Status = string(*cred.Status)
	}
	if cred.CreateTime != nil {
		ref.CreateTime = *cred.CreateTime
	}
	if cred.UpdateTime != nil {
		ref.UpdateTime = *cred.UpdateTime
	}
	return ref
}

// EgressRule binds an outbound domain pattern (for example "api.github.com" or
// "*.example.com") to an optional write-only Credential resource ID so the
// Managed Agents egress proxy injects headers automatically without exposing
// secret values to the livebridge process.
type EgressRule struct {
	Domain       string
	CredentialID string
}

// CredentialEnvironmentConfig configures write-only Credential references and
// network egress allowlists on a Managed Agent sandbox environment.
type CredentialEnvironmentConfig struct {
	// EnvironmentID optionally updates an existing sandbox environment.
	EnvironmentID string
	// Mode optionally selects an EnvironmentMode (e.g. EnvironmentModeOnDemand or self_hosted).
	Mode interactions.EnvironmentMode
	// EnvCredentials maps sandbox environment variable names (e.g. "STRIPE_API_KEY")
	// to server-managed Credential resource IDs.
	EnvCredentials map[string]string
	// PlainEnv maps non-secret sandbox environment variable names to plain values.
	PlainEnv map[string]string
	// EgressRules configures outbound domain allowlist entries and credential header injection.
	EgressRules []EgressRule
}

// BuildCredentialEnvironment constructs an [*interactions.Environment] referencing
// write-only Credential IDs so zero third-party secret values are stored on livebridge.
func BuildCredentialEnvironment(cfg CredentialEnvironmentConfig) (*interactions.Environment, error) {
	env := &interactions.Environment{}
	if envID := strings.TrimSpace(cfg.EnvironmentID); envID != "" {
		env.EnvironmentID = genai.Ptr(envID)
	}
	if mode := strings.TrimSpace(string(cfg.Mode)); mode != "" {
		m := interactions.EnvironmentMode(mode)
		env.Mode = &m
	}

	if len(cfg.EnvCredentials) > 0 || len(cfg.PlainEnv) > 0 {
		envMap := make(map[string]interactions.Env, len(cfg.EnvCredentials)+len(cfg.PlainEnv))
		for k, v := range cfg.PlainEnv {
			name := strings.TrimSpace(k)
			if !envVarNamePattern.MatchString(name) {
				return nil, fmt.Errorf("managedagent: invalid environment variable name %q", name)
			}
			envMap[name] = interactions.NewEnv(v)
		}
		for k, credID := range cfg.EnvCredentials {
			name := strings.TrimSpace(k)
			if !envVarNamePattern.MatchString(name) {
				return nil, fmt.Errorf("managedagent: invalid environment variable name %q", name)
			}
			cleanCredID, err := ValidateCredentialID(credID)
			if err != nil {
				return nil, err
			}
			envMap[name] = interactions.NewEnv(interactions.EnvVar{
				Credential: genai.Ptr(cleanCredID),
			})
		}
		env.Env = envMap
	}

	if len(cfg.EgressRules) > 0 {
		entries := make([]interactions.AllowlistEntry, 0, len(cfg.EgressRules))
		for _, rule := range cfg.EgressRules {
			domain := strings.TrimSpace(rule.Domain)
			if domain == "" {
				return nil, errors.New("managedagent: egress rule domain is required")
			}
			entry := interactions.AllowlistEntry{Domain: domain}
			if strings.TrimSpace(rule.CredentialID) != "" {
				cleanCredID, err := ValidateCredentialID(rule.CredentialID)
				if err != nil {
					return nil, err
				}
				entry.Credential = genai.Ptr(cleanCredID)
			}
			entries = append(entries, entry)
		}
		allowlist := interactions.NewAllowlist(entries)
		env.Network = genai.Ptr(interactions.NewNetwork(interactions.EnvironmentNetworkEgressAllowlist{
			Allowlist: &allowlist,
		}))
	}

	return env, nil
}
