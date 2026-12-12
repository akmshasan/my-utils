package oauth_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/akmshasan/my-utils/internal/oauth"
	"github.com/akmshasan/my-utils/internal/oauth/oauthtest"
)

const resource = "http://127.0.0.1:8080/mcp"

func newVerifier(t *testing.T, iss *oauthtest.Issuer, mutate func(*oauth.Config)) auth.TokenVerifier {
	t.Helper()
	cfg := oauth.Config{Issuer: iss.URL, ResourceURL: resource}
	if mutate != nil {
		mutate(&cfg)
	}
	v, err := oauth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestValidTokenViaDiscovery(t *testing.T) {
	iss := oauthtest.NewIssuer(t)
	v := newVerifier(t, iss, nil)

	claims := iss.Claims(resource)
	claims["scp"] = []string{"mcp:tools", "extra"} // Okta/Entra style, merged with "scope"
	info, err := v(context.Background(), iss.Mint(claims), nil)
	if err != nil {
		t.Fatal(err)
	}
	if info.UserID != "user-123" || info.Extra["client_id"] != "claude-code" || info.Extra["issuer"] != iss.URL {
		t.Errorf("token info = %+v", info)
	}
	for _, s := range []string{"mcp:tools", "openid", "extra"} {
		if !slices.Contains(info.Scopes, s) {
			t.Errorf("scope %q missing from %v", s, info.Scopes)
		}
	}
	if len(info.Scopes) != 3 {
		t.Errorf("scopes not de-duplicated: %v", info.Scopes)
	}
	if time.Until(info.Expiration) < 50*time.Minute {
		t.Errorf("expiration = %v", info.Expiration)
	}
}

func TestAzpUsedWhenNoClientID(t *testing.T) {
	iss := oauthtest.NewIssuer(t)
	v := newVerifier(t, iss, nil)
	claims := iss.Claims(resource)
	delete(claims, "client_id")
	claims["azp"] = "web-app"
	info, err := v(context.Background(), iss.Mint(claims), nil)
	if err != nil || info.Extra["client_id"] != "web-app" {
		t.Fatalf("info=%+v err=%v", info, err)
	}
}

func TestValidTokenViaExplicitJWKS(t *testing.T) {
	iss := oauthtest.NewIssuer(t)
	v := newVerifier(t, iss, func(c *oauth.Config) { c.JWKSURL = iss.JWKSURL })
	if _, err := v(context.Background(), iss.Mint(iss.Claims(resource)), nil); err != nil {
		t.Fatal(err)
	}
}

func TestCustomAudience(t *testing.T) {
	iss := oauthtest.NewIssuer(t)
	v := newVerifier(t, iss, func(c *oauth.Config) { c.Audience = "https://api.example.com" })
	if _, err := v(context.Background(), iss.Mint(iss.Claims("https://api.example.com")), nil); err != nil {
		t.Fatalf("custom audience rejected: %v", err)
	}
	if _, err := v(context.Background(), iss.Mint(iss.Claims(resource)), nil); err == nil {
		t.Fatal("resource URL accepted although a custom audience is configured")
	}
}

func TestRejectedTokens(t *testing.T) {
	iss := oauthtest.NewIssuer(t)
	v := newVerifier(t, iss, nil)
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)

	with := func(k string, val any) string {
		c := iss.Claims(resource)
		if val == nil {
			delete(c, k)
		} else {
			c[k] = val
		}
		return iss.Mint(c)
	}
	hs256 := func() string {
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, iss.Claims(resource))
		s, _ := tok.SignedString([]byte("shared-secret"))
		return s
	}

	cases := map[string]string{
		"wrong audience (token for another API)": with("aud", "https://other-api.example.com"),
		"expired":                                with("exp", time.Now().Add(-time.Hour).Unix()),
		"missing exp":                            with("exp", nil),
		"wrong issuer":                           with("iss", "https://evil.example.com"),
		"forged: signed by unknown key, same kid": iss.MintWith(otherKey, "test-key-1", iss.Claims(resource)),
		"unknown kid":    iss.MintWith(otherKey, "rotated-away", iss.Claims(resource)),
		"HMAC algorithm": hs256(),
		"garbage":        "not.a.jwt",
	}
	for name, tok := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := v(context.Background(), tok, nil)
			if !errors.Is(err, auth.ErrInvalidToken) {
				t.Fatalf("err = %v, want ErrInvalidToken (-> 401)", err)
			}
		})
	}
}

func TestDiscoveryFailure(t *testing.T) {
	dead := httptest.NewServer(nil)
	dead.Close()
	_, err := oauth.NewVerifier(context.Background(), oauth.Config{
		Issuer: dead.URL, ResourceURL: resource, DiscoveryTimeout: 2 * time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "OIDC discovery") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidate(t *testing.T) {
	ok := oauth.Config{Issuer: "https://idp.example.com", ResourceURL: "https://mcp.example.com/mcp"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	local := oauth.Config{Issuer: "http://localhost:8081/realms/dev", ResourceURL: "http://127.0.0.1:8080/mcp"}
	if err := local.Validate(); err != nil {
		t.Fatalf("http on localhost should be allowed: %v", err)
	}
	for name, c := range map[string]oauth.Config{
		"empty":             {},
		"no resource":       {Issuer: "https://idp.example.com"},
		"http issuer":       {Issuer: "http://idp.example.com", ResourceURL: "https://mcp.example.com/mcp"},
		"http resource":     {Issuer: "https://idp.example.com", ResourceURL: "http://mcp.example.com/mcp"},
		"http jwks":         {Issuer: "https://idp.example.com", ResourceURL: "https://mcp.example.com/mcp", JWKSURL: "http://idp.example.com/jwks"},
		"not a URL":         {Issuer: "::::", ResourceURL: "https://mcp.example.com/mcp"},
		"relative resource": {Issuer: "https://idp.example.com", ResourceURL: "/mcp"},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
	if _, err := oauth.NewVerifier(context.Background(), oauth.Config{}); err == nil {
		t.Error("NewVerifier accepted an invalid config")
	}
}

func TestMetadata(t *testing.T) {
	cfg := oauth.Config{
		Issuer:         "https://idp.example.com/realms/x",
		ResourceURL:    "https://mcp.example.com/mcp",
		RequiredScopes: []string{"mcp:tools"},
	}
	if got := oauth.MetadataPaths(cfg); !slices.Equal(got, []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"}) {
		t.Errorf("paths = %v", got)
	}
	if got := oauth.MetadataURL(cfg); got != "https://mcp.example.com/.well-known/oauth-protected-resource/mcp" {
		t.Errorf("url = %s", got)
	}
	root := oauth.Config{ResourceURL: "https://mcp.example.com/"}
	if got := oauth.MetadataPaths(root); len(got) != 1 {
		t.Errorf("root resource paths = %v", got)
	}

	rr := httptest.NewRecorder()
	oauth.MetadataHandler(cfg).ServeHTTP(rr, httptest.NewRequest("GET", "/.well-known/oauth-protected-resource/mcp", nil))
	var doc struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
		ScopesSupported      []string `json:"scopes_supported"`
		BearerMethods        []string `json:"bearer_methods_supported"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &doc); err != nil {
		t.Fatal(err, rr.Body.String())
	}
	if doc.Resource != cfg.ResourceURL || doc.AuthorizationServers[0] != cfg.Issuer ||
		doc.ScopesSupported[0] != "mcp:tools" || doc.BearerMethods[0] != "header" {
		t.Errorf("metadata = %+v", doc)
	}
	if rr.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("metadata must be CORS-readable")
	}
}

func TestParseScopes(t *testing.T) {
	if got := oauth.ParseScopes(" mcp:tools, mcp:resources  openid,"); !slices.Equal(got, []string{"mcp:tools", "mcp:resources", "openid"}) {
		t.Errorf("got %v", got)
	}
	if got := oauth.ParseScopes(""); len(got) != 0 {
		t.Errorf("empty: %v", got)
	}
}
