package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/akmshasan/my-utils/internal/oauth"
	"github.com/akmshasan/my-utils/internal/oauth/oauthtest"
	"github.com/akmshasan/my-utils/internal/server"
)

// startOAuthServer runs the MCP HTTP handler as an OAuth resource server
// trusting a fake issuer. The resource URL must match the test server's real
// URL, so it is wired after httptest picks the port.
func startOAuthServer(t *testing.T, scopes ...string) (*httptest.Server, *oauthtest.Issuer, oauth.Config) {
	t.Helper()
	iss := oauthtest.NewIssuer(t)
	var h http.Handler
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	t.Cleanup(ts.Close)

	cfg := oauth.Config{Issuer: iss.URL, ResourceURL: ts.URL + MCPPath, RequiredScopes: scopes}
	a, err := OAuthAuth(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	h = Handler(server.New("test", server.Options{}), Config{Auth: a})
	return ts, iss, cfg
}

func TestOAuthChallengeAndMetadataDiscovery(t *testing.T) {
	ts, iss, cfg := startOAuthServer(t, "mcp:tools")

	// 1. No token: 401 with a challenge pointing at the metadata document.
	resp, err := http.Post(ts.URL+MCPPath, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	challenge := resp.Header.Get("WWW-Authenticate")
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(challenge, `resource_metadata="`+oauth.MetadataURL(cfg)+`"`) {
		t.Fatalf("status %d, WWW-Authenticate %q", resp.StatusCode, challenge)
	}

	// 2. Follow it, unauthenticated, exactly like a client would.
	for _, path := range oauth.MetadataPaths(cfg) {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var doc struct {
			Resource             string   `json:"resource"`
			AuthorizationServers []string `json:"authorization_servers"`
		}
		if err := json.Unmarshal(body, &doc); err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
		}
		if doc.Resource != cfg.ResourceURL || len(doc.AuthorizationServers) != 1 || doc.AuthorizationServers[0] != iss.URL {
			t.Errorf("%s: metadata %+v", path, doc)
		}
	}
}

func TestOAuthInvalidTokenGetsInvalidTokenChallenge(t *testing.T) {
	ts, iss, cfg := startOAuthServer(t)
	claims := iss.Claims("https://some-other-api.example.com") // wrong audience
	req, _ := http.NewRequest(http.MethodPost, ts.URL+MCPPath, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+iss.Mint(claims))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(resp.Header.Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Errorf("status %d, challenge %q (resource %s)", resp.StatusCode, resp.Header.Get("WWW-Authenticate"), cfg.ResourceURL)
	}
}

func TestOAuthMissingScopeIs403(t *testing.T) {
	ts, iss, cfg := startOAuthServer(t, "mcp:admin")
	req, _ := http.NewRequest(http.MethodPost, ts.URL+MCPPath, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+iss.Mint(iss.Claims(cfg.ResourceURL))) // has mcp:tools only
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	ch := resp.Header.Get("WWW-Authenticate")
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(ch, `error="insufficient_scope"`) || !strings.Contains(ch, `scope="mcp:admin"`) {
		t.Errorf("status %d, challenge %q", resp.StatusCode, ch)
	}
}

func TestOAuthFullMCPSession(t *testing.T) {
	ts, iss, cfg := startOAuthServer(t, "mcp:tools")
	cs, err := connectHTTP(t, ts.URL, iss.Mint(iss.Claims(cfg.ResourceURL)))
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "hash", Arguments: map[string]any{"text": "hello", "algorithm": "md5"},
	})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
}
