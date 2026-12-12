// Package oauth makes the MCP server an OAuth 2.1 RESOURCE SERVER, as the MCP
// authorization spec requires for HTTP transports.
//
// Roles (the MCP server never issues tokens itself):
//
//	MCP client (e.g. Claude Code) ──1. call /mcp, no token──────────────▶ MCP server (this)
//	                              ◀─2. 401 + WWW-Authenticate: resource_metadata=".../.well-known/oauth-protected-resource/mcp"
//	                              ──3. GET protected resource metadata ─▶ { authorization_servers: [issuer], scopes_supported }
//	                              ──4. OAuth 2.1 login (PKCE) ──────────▶ Authorization server (Keycloak, Auth0, Entra, ...)
//	                              ◀─5. JWT access token (aud = this server's URL)
//	                              ──6. call /mcp with Bearer token ─────▶ MCP server: verify signature (JWKS), iss, aud, exp, scopes
//
// The audience check (aud must name THIS server, RFC 8707) is what stops a
// token minted for some other API from being replayed here.
package oauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// WellKnownPath is the RFC 9728 metadata path prefix.
const WellKnownPath = "/.well-known/oauth-protected-resource"

// Signing algorithms accepted for access tokens. "none" and HMAC (HS*) are
// deliberately excluded: HMAC would need a shared secret with the issuer.
var supportedAlgs = []string{
	oidc.RS256, oidc.RS384, oidc.RS512,
	oidc.PS256, oidc.PS384, oidc.PS512,
	oidc.ES256, oidc.ES384, oidc.ES512,
	oidc.EdDSA,
}

type Config struct {
	// Issuer is the authorization server's issuer URL; must match the
	// token's "iss" claim exactly. (env MCP_OAUTH_ISSUER)
	Issuer string
	// ResourceURL is this MCP server's public, canonical URL including the
	// path, e.g. https://mcp.example.com/mcp. (env MCP_RESOURCE_URL)
	ResourceURL string
	// Audience the token's "aud" must contain. Defaults to ResourceURL.
	// Some providers (e.g. Auth0 API identifiers) use a different value.
	// (env MCP_OAUTH_AUDIENCE)
	Audience string
	// JWKSURL skips OIDC discovery. Needed for authorization servers that
	// do not serve /.well-known/openid-configuration. (env MCP_OAUTH_JWKS_URL)
	JWKSURL string
	// RequiredScopes must ALL be present in the token (403 otherwise).
	// (env MCP_OAUTH_REQUIRED_SCOPES, space or comma separated)
	RequiredScopes []string
	// ToolScopes: extra scopes needed per tool, e.g. jwt_decode -> mcp:jwt.
	// (env MCP_OAUTH_TOOL_SCOPES="jwt_decode=mcp:jwt;hash=mcp:crypto")
	ToolScopes ToolScopes
	// DiscoveryTimeout bounds the startup OIDC discovery request.
	DiscoveryTimeout time.Duration
}

func (c *Config) Validate() error {
	var errs []error
	if c.Issuer == "" {
		errs = append(errs, errors.New("issuer is required"))
	} else if err := requireHTTPS(c.Issuer); err != nil {
		errs = append(errs, fmt.Errorf("issuer: %w", err))
	}
	if c.ResourceURL == "" {
		errs = append(errs, errors.New("resource URL is required"))
	} else if err := requireHTTPS(c.ResourceURL); err != nil {
		errs = append(errs, fmt.Errorf("resource URL: %w", err))
	}
	if c.JWKSURL != "" {
		if err := requireHTTPS(c.JWKSURL); err != nil {
			errs = append(errs, fmt.Errorf("JWKS URL: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (c *Config) audience() string {
	if c.Audience != "" {
		return c.Audience
	}
	return c.ResourceURL
}

// requireHTTPS enforces TLS (OAuth 2.1), except for loopback hosts so local
// development and tests work.
func requireHTTPS(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid URL %q", raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	if h := u.Hostname(); u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1") {
		return nil
	}
	return fmt.Errorf("%q must use https (http is only allowed for localhost)", raw)
}

// ParseScopes splits a space- or comma-separated scope list.
func ParseScopes(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' })
}

// NewVerifier returns a TokenVerifier for auth.RequireBearerToken.
//
// ctx must live as long as the server: the JWKS is fetched lazily and
// re-fetched when a token arrives with an unknown key id (key rotation).
func NewVerifier(ctx context.Context, cfg Config) (auth.TokenVerifier, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	oidcCfg := &oidc.Config{
		ClientID:             cfg.audience(), // go-oidc checks that "aud" contains this
		SupportedSigningAlgs: supportedAlgs,
	}

	var verifier *oidc.IDTokenVerifier
	if cfg.JWKSURL != "" {
		verifier = oidc.NewVerifier(cfg.Issuer, oidc.NewRemoteKeySet(ctx, cfg.JWKSURL), oidcCfg)
	} else {
		timeout := cfg.DiscoveryTimeout
		if timeout == 0 {
			timeout = 10 * time.Second
		}
		dctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		// Fetches <issuer>/.well-known/openid-configuration and checks the
		// issuer it advertises matches exactly.
		provider, err := oidc.NewProvider(dctx, cfg.Issuer)
		if err != nil {
			return nil, fmt.Errorf("OIDC discovery for %s: %w (set the JWKS URL to skip discovery)", cfg.Issuer, err)
		}
		verifier = provider.Verifier(oidcCfg)
	}

	return func(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		// Verify: signature against the issuer's JWKS, alg allowlist, iss,
		// aud, exp (go-oidc requires exp to be present).
		tok, err := verifier.Verify(ctx, token)
		if err != nil {
			// Wrapping ErrInvalidToken makes the SDK answer 401 with
			// error="invalid_token", telling the client to get a new token.
			return nil, fmt.Errorf("%w: %v", auth.ErrInvalidToken, err)
		}
		var claims struct {
			Scope    string   `json:"scope"`     // RFC 9068: space-separated string
			Scp      []string `json:"scp"`       // Okta / Entra style: array
			ClientID string   `json:"client_id"` // RFC 9068
			Azp      string   `json:"azp"`       // OIDC style authorized party
		}
		if err := tok.Claims(&claims); err != nil {
			return nil, fmt.Errorf("%w: reading claims: %v", auth.ErrInvalidToken, err)
		}
		scopes := strings.Fields(claims.Scope)
		for _, s := range claims.Scp {
			if !slices.Contains(scopes, s) {
				scopes = append(scopes, s)
			}
		}
		client := claims.ClientID
		if client == "" {
			client = claims.Azp
		}
		// Required scopes are checked by the SDK middleware (403 insufficient_scope).
		return &auth.TokenInfo{
			UserID:     tok.Subject,
			Scopes:     scopes,
			Expiration: tok.Expiry,
			Extra:      map[string]any{"client_id": client, "issuer": tok.Issuer},
		}, nil
	}, nil
}

// MetadataPaths returns where the RFC 9728 document is served. For resource
// https://host/mcp the spec location is /.well-known/oauth-protected-resource/mcp;
// the bare /.well-known/oauth-protected-resource is served too because some
// clients try it first.
func MetadataPaths(cfg Config) []string {
	paths := []string{WellKnownPath}
	if u, err := url.Parse(cfg.ResourceURL); err == nil {
		if p := strings.TrimSuffix(u.Path, "/"); p != "" {
			paths = append(paths, WellKnownPath+p)
		}
	}
	return paths
}

// MetadataURL is the absolute URL advertised in WWW-Authenticate challenges.
func MetadataURL(cfg Config) string {
	u, err := url.Parse(cfg.ResourceURL)
	if err != nil {
		return ""
	}
	paths := MetadataPaths(cfg)
	u.Path = paths[len(paths)-1]
	u.RawQuery, u.Fragment = "", ""
	return u.String()
}

// MetadataHandler serves the Protected Resource Metadata document. It is
// public (no auth) and CORS-enabled so browser-based clients can read it.
func MetadataHandler(cfg Config) http.Handler {
	return auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               cfg.ResourceURL,
		AuthorizationServers:   []string{cfg.Issuer},
		ScopesSupported:        cfg.AllScopes(),
		BearerMethodsSupported: []string{"header"}, // never accept tokens in query strings
		ResourceName:           "my-utils MCP server",
	})
}
