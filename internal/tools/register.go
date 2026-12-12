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

import "github.com/modelcontextprotocol/go-sdk/mcp"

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
