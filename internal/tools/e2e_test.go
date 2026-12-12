package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// connect starts a server with all tools and returns a connected client
// session. It exercises the full MCP protocol (initialize handshake, JSON
// schemas, JSON-RPC), just over an in-memory pipe instead of stdio.
func connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()

	server := mcp.NewServer(&mcp.Implementation{Name: "my-utils", Version: "test"}, nil)
	Register(server)

	serverT, clientT := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, serverT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func TestE2EListTools(t *testing.T) {
	cs := connect(t)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"uuid_generate": true, "hash": true, "base64_encode": true, "base64_decode": true,
		"jwt_decode": true, "timezone_convert": true, "cron_explain": true,
	}
	for _, tool := range res.Tools {
		if tool.InputSchema == nil {
			t.Errorf("%s has no input schema", tool.Name)
		}
		delete(want, tool.Name)
	}
	if len(want) > 0 {
		t.Errorf("missing tools: %v", want)
	}
}

func TestE2ECallTool(t *testing.T) {
	cs := connect(t)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "hash",
		Arguments: map[string]any{"text": "hello", "algorithm": "md5"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %+v", res.Content)
	}
	// Typed outputs arrive as structuredContent.
	b, _ := json.Marshal(res.StructuredContent)
	var out HashOutput
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Digest != "5d41402abc4b2a76b9719d911017c592" {
		t.Errorf("digest = %s", out.Digest)
	}
}

func TestE2EToolErrorIsReportedToModel(t *testing.T) {
	cs := connect(t)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "cron_explain",
		Arguments: map[string]any{"expression": "not a cron"},
	})
	if err != nil {
		t.Fatalf("bad input must be a tool error, not a protocol error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected IsError=true")
	}
}

// Every tool is reachable over MCP and its handler maps errors to isError.
func TestE2EAllTools(t *testing.T) {
	cs := connect(t)
	ok := map[string]map[string]any{
		"uuid_generate":    {"version": 7, "count": 2},
		"hash":             {"text": "x", "encoding": "base64"},
		"base64_encode":    {"text": "hello"},
		"base64_decode":    {"text": "aGVsbG8="},
		"jwt_decode":       {"token": "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.x"},
		"timezone_convert": {"time": "2026-01-01 09:00", "to_zones": []string{"UTC"}},
		"cron_explain":     {"expression": "@hourly"},
	}
	bad := map[string]map[string]any{
		"uuid_generate":    {"version": 1},
		"hash":             {"text": "x", "algorithm": "crc"},
		"base64_encode":    {"text": "x", "variant": "nope"},
		"base64_decode":    {"text": "%%%"},
		"jwt_decode":       {"token": "nope"},
		"timezone_convert": {"to_zones": []string{}},
		"cron_explain":     {"expression": "* *"},
	}
	for name, args := range ok {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Errorf("%s(%v): err=%v res=%+v", name, args, err, res)
		}
	}
	for name, args := range bad {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || !res.IsError {
			t.Errorf("%s(%v): want tool error, got err=%v res=%+v", name, args, err, res)
		}
	}
}
