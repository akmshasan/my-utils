// Package server builds the MCP server with all tools, resources and prompts.
// Every transport (stdio, HTTP) and the tests use this one constructor, so they
// all expose exactly the same capabilities.
package server

import (
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/akmshasan/my-utils/internal/oauth"
	"github.com/akmshasan/my-utils/internal/prompts"
	"github.com/akmshasan/my-utils/internal/resources"
	"github.com/akmshasan/my-utils/internal/telemetry"
	"github.com/akmshasan/my-utils/internal/tools"
)

const Name = "my-utils"

type Options struct {
	Logger *slog.Logger
	// Metrics enables Prometheus metrics for MCP requests. nil = off.
	Metrics *telemetry.Metrics
	// Tracing is always wired; it is a no-op unless telemetry.SetupTracing
	// installed a real TracerProvider.

	// ToolScopes enforces per-tool OAuth scopes (OAuth mode only).
	ToolScopes oauth.ToolScopes
}

// New returns a fully registered MCP server.
func New(version string, opts Options) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{
		Name:    Name,
		Title:   "My Utilities",
		Version: version,
	}, &mcp.ServerOptions{
		Instructions: "Developer utility tools: UUIDs, hashing, base64, JWT decoding, " +
			"timezone conversion and cron expressions. All tools are pure and offline. " +
			"Resources: cron cheatsheet, common timezones, per-zone info. " +
			"Prompts: debug_jwt, write_cron, meeting_planner.",
		Logger: opts.Logger,
	})

	tools.Register(s)
	resources.Register(s)
	prompts.Register(s)

	// First = outermost: telemetry also records requests the scope check denies.
	s.AddReceivingMiddleware(
		telemetry.Middleware(telemetry.MiddlewareConfig{
			Metrics:      opts.Metrics,
			ResourceName: resources.NameForURI,
			Logger:       opts.Logger,
		}),
		oauth.MCPMiddleware(opts.ToolScopes),
	)
	return s
}
