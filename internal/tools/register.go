// Package tools contains the MCP tools exposed by the server.
//
// Pattern used in every file:
//   - a pure function with the real logic (easy to unit test, no MCP types)
//   - an Input / Output struct pair; the SDK derives JSON schemas from them
//     using the `json` and `jsonschema` (description) struct tags
//   - a thin handler that calls the pure function
//
// Error handling: returning a Go error from a typed handler makes the SDK send
// a tool result with isError=true, so the LLM sees the message and can retry.
// That is what we want for bad user input. Protocol-level errors are reserved
// for things like unknown tools, which the SDK handles itself.
package tools

import (
	"slices"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// readOnly marks tools that have no side effects. Clients may use this to
// auto-approve calls.
var readOnly = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)}

// Register adds all tools to the server.
func Register(s *mcp.Server) {
	registerUUID(s)
	registerHash(s)
	registerBase64(s)
	registerJWT(s)
	registerTimezone(s)
	registerCron(s)
}

var (
	namesMu sync.Mutex
	names   = map[string]struct{}{}
)

// addTool registers a tool and remembers its name, so configuration that
// refers to tools by name (e.g. per-tool OAuth scopes) can be validated.
func addTool[In, Out any](s *mcp.Server, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	namesMu.Lock()
	names[t.Name] = struct{}{}
	namesMu.Unlock()
	mcp.AddTool(s, t, h)
}

// Names returns the registered tool names, sorted. Empty until Register runs.
func Names() []string {
	namesMu.Lock()
	defer namesMu.Unlock()
	out := make([]string, 0, len(names))
	for n := range names {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}
