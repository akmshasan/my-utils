package oauth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolScopes maps a tool name to the scopes a token needs to call it, on top
// of Config.RequiredScopes (which apply to every request).
type ToolScopes map[string][]string

// ParseToolScopes parses "tool=scope1 scope2;tool2=scope3".
// (Semicolons separate tools; scopes are space separated, like the OAuth
// "scope" parameter. Scope names may contain ':' so it cannot be a separator.)
func ParseToolScopes(s string) (ToolScopes, error) {
	out := ToolScopes{}
	for entry := range strings.SplitSeq(s, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		tool, scopes, ok := strings.Cut(entry, "=")
		tool = strings.TrimSpace(tool)
		list := strings.Fields(scopes)
		if !ok || tool == "" || len(list) == 0 {
			return nil, fmt.Errorf("invalid tool scope entry %q: want tool=scope1 scope2", entry)
		}
		if _, dup := out[tool]; dup {
			return nil, fmt.Errorf("tool %q listed twice", tool)
		}
		out[tool] = list
	}
	return out, nil
}

// Validate rejects tools that do not exist, so a typo cannot silently leave
// a tool unprotected.
func (ts ToolScopes) Validate(known []string) error {
	for tool := range ts {
		if !slices.Contains(known, tool) {
			return fmt.Errorf("tool scopes: unknown tool %q (known: %s)", tool, strings.Join(known, ", "))
		}
	}
	return nil
}

// Missing returns the scopes the token lacks for tool (nil = allowed).
func (ts ToolScopes) Missing(tool string, have []string) []string {
	var missing []string
	for _, s := range ts[tool] {
		if !slices.Contains(have, s) {
			missing = append(missing, s)
		}
	}
	return missing
}

// AllScopes is every scope this server understands, for scopes_supported.
func (c *Config) AllScopes() []string {
	all := slices.Clone(c.RequiredScopes)
	for _, scopes := range c.ToolScopes {
		all = append(all, scopes...)
	}
	slices.Sort(all)
	return slices.Compact(all)
}

// StepUpMiddleware runs after bearer auth on the HTTP endpoint. For a
// tools/call the token is not scoped for, it answers 403 with
//
//	WWW-Authenticate: Bearer error="insufficient_scope", scope="<what is needed>", resource_metadata="..."
//
// which is the MCP spec's signal for a client to re-authorize with more
// scope ("step-up") and retry. Enforcement itself does not depend on this
// HTTP-level check: MCPMiddleware re-checks on the SDK-parsed request.
func StepUpMiddleware(cfg Config, maxBody int64) func(http.Handler) http.Handler {
	metadataURL := MetadataURL(cfg)
	return func(next http.Handler) http.Handler {
		if len(cfg.ToolScopes) == 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			info := auth.TokenInfoFromContext(r.Context())
			if r.Method != http.MethodPost || info == nil {
				next.ServeHTTP(w, r)
				return
			}
			// Read (bounded) and restore the body for the real handler.
			body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
			r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(body))
			if err != nil || int64(len(body)) > maxBody {
				next.ServeHTTP(w, r) // let the SDK produce its usual error
				return
			}
			for _, tool := range calledTools(body) {
				if missing := cfg.ToolScopes.Missing(tool, info.Scopes); len(missing) > 0 {
					// Ask for everything this request needs, so one re-authorization is enough.
					want := append(slices.Clone(cfg.RequiredScopes), cfg.ToolScopes[tool]...)
					w.Header().Set("WWW-Authenticate", fmt.Sprintf(
						`Bearer error="insufficient_scope", scope=%q, resource_metadata=%q, error_description=%q`,
						strings.Join(want, " "), metadataURL,
						fmt.Sprintf("tool %s requires scope %s", tool, strings.Join(missing, " "))))
					http.Error(w, "insufficient scope for tool "+tool, http.StatusForbidden)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// calledTools returns tool names from tools/call messages in a JSON-RPC
// body (a single message or a batch). Unparseable bodies yield nothing; the
// SDK rejects them anyway.
func calledTools(body []byte) []string {
	type msg struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	var msgs []msg
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		_ = json.Unmarshal(body, &msgs)
	} else {
		var m msg
		if json.Unmarshal(body, &m) == nil {
			msgs = []msg{m}
		}
	}
	var tools []string
	for _, m := range msgs {
		if m.Method == "tools/call" {
			tools = append(tools, m.Params.Name)
		}
	}
	return tools
}

// MCPMiddleware is the authoritative per-tool check. It runs on the request
// AS THE SDK PARSED IT, so it cannot be bypassed by a body that a different
// JSON parser would read differently. Requests without token info (stdio,
// static token) are not subject to OAuth tool scopes.
func MCPMiddleware(ts ToolScopes) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		if len(ts) == 0 {
			return next
		}
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok {
					if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
						if missing := ts.Missing(p.Name, extra.TokenInfo.Scopes); len(missing) > 0 {
							return nil, fmt.Errorf("insufficient_scope: tool %q requires scope %s", p.Name, strings.Join(missing, " "))
						}
					}
				}
			}
			return next(ctx, method, req)
		}
	}
}
