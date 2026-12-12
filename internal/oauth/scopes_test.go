package oauth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

func TestParseToolScopes(t *testing.T) {
	ts, err := ParseToolScopes(" jwt_decode = mcp:jwt mcp:secrets ; hash=mcp:crypto;")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ts["jwt_decode"], []string{"mcp:jwt", "mcp:secrets"}) || !slices.Equal(ts["hash"], []string{"mcp:crypto"}) {
		t.Errorf("parsed %v", ts)
	}
	if ts, err := ParseToolScopes(""); err != nil || len(ts) != 0 {
		t.Errorf("empty: %v %v", ts, err)
	}
	for _, bad := range []string{"jwt_decode", "=mcp:jwt", "jwt_decode=", "a=x;a=y"} {
		if _, err := ParseToolScopes(bad); err == nil {
			t.Errorf("ParseToolScopes(%q): expected error", bad)
		}
	}
}

func TestToolScopesValidateMissingAll(t *testing.T) {
	ts := ToolScopes{"jwt_decode": {"mcp:jwt", "mcp:secrets"}}
	if err := ts.Validate([]string{"hash", "jwt_decode"}); err != nil {
		t.Error(err)
	}
	if err := (ToolScopes{"jwt_decod": {"x"}}).Validate([]string{"jwt_decode"}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("typo not caught: %v", err)
	}
	if m := ts.Missing("jwt_decode", []string{"mcp:jwt"}); !slices.Equal(m, []string{"mcp:secrets"}) {
		t.Errorf("missing = %v", m)
	}
	if m := ts.Missing("hash", nil); m != nil {
		t.Errorf("unlisted tool should need nothing extra, got %v", m)
	}
	cfg := Config{RequiredScopes: []string{"mcp:tools"}, ToolScopes: ts}
	if got := cfg.AllScopes(); !slices.Equal(got, []string{"mcp:jwt", "mcp:secrets", "mcp:tools"}) {
		t.Errorf("AllScopes = %v", got)
	}
}

func TestCalledTools(t *testing.T) {
	cases := map[string][]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"jwt_decode"}}`:                                   {"jwt_decode"},
		`[{"method":"tools/call","params":{"name":"a"}},{"method":"ping"},{"method":"tools/call","params":{"name":"b"}}]`: {"a", "b"},
		`{"method":"tools/list"}`: nil,
		`not json`:                nil,
	}
	for body, want := range cases {
		if got := calledTools([]byte(body)); !slices.Equal(got, want) {
			t.Errorf("calledTools(%s) = %v, want %v", body, got, want)
		}
	}
}

// stepUp runs StepUpMiddleware behind a bearer-auth layer that grants scopes.
func stepUp(t *testing.T, scopes []string, body string) *httptest.ResponseRecorder {
	t.Helper()
	cfg := Config{
		ResourceURL:    "https://mcp.example.com/mcp",
		RequiredScopes: []string{"mcp:tools"},
		ToolScopes:     ToolScopes{"jwt_decode": {"mcp:jwt"}},
	}
	verifier := func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{Scopes: scopes}, nil
	}
	final := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The body must still be readable after the middleware peeked at it.
		got, _ := io.ReadAll(r.Body)
		if string(got) != body {
			t.Errorf("body not restored: %q", got)
		}
		w.WriteHeader(http.StatusOK)
	})
	h := auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(
		StepUpMiddleware(cfg, 1<<20)(final))
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer x")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestStepUpMiddleware(t *testing.T) {
	call := func(tool string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `"}}`
	}
	rr := stepUp(t, []string{"mcp:tools"}, call("jwt_decode"))
	ch := rr.Header().Get("WWW-Authenticate")
	if rr.Code != http.StatusForbidden || !strings.Contains(ch, `error="insufficient_scope"`) ||
		!strings.Contains(ch, `scope="mcp:tools mcp:jwt"`) || !strings.Contains(ch, `resource_metadata="https://mcp.example.com/.well-known/oauth-protected-resource/mcp"`) {
		t.Errorf("status %d, challenge %q", rr.Code, ch)
	}
	if rr := stepUp(t, []string{"mcp:tools", "mcp:jwt"}, call("jwt_decode")); rr.Code != http.StatusOK {
		t.Errorf("scoped token: %d", rr.Code)
	}
	if rr := stepUp(t, []string{"mcp:tools"}, call("hash")); rr.Code != http.StatusOK {
		t.Errorf("unrestricted tool: %d", rr.Code)
	}
	if rr := stepUp(t, nil, `{"method":"tools/list"}`); rr.Code != http.StatusOK {
		t.Errorf("non-call: %d", rr.Code)
	}
	if rr := stepUp(t, nil, `[`+call("hash")+`,`+call("jwt_decode")+`]`); rr.Code != http.StatusForbidden {
		t.Errorf("batch containing a restricted call: %d", rr.Code)
	}
	// Oversized body: passed through untouched (the SDK enforces the limit).
	cfg := Config{ResourceURL: "https://x/mcp", ToolScopes: ToolScopes{"jwt_decode": {"mcp:jwt"}}}
	reached := false
	h := StepUpMiddleware(cfg, 10)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(call("jwt_decode")))
	h.ServeHTTP(httptest.NewRecorder(), req.WithContext(req.Context())) // no token info -> pass through
	if !reached {
		t.Error("request without token info should pass through")
	}
	if StepUpMiddleware(Config{}, 10)(http.NotFoundHandler()) == nil {
		t.Error("no tool scopes: expected the next handler")
	}
}
