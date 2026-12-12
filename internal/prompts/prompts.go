// Package prompts exposes reusable prompt templates.
//
// Prompts are USER-controlled: the client shows them as commands (in Claude
// Code they appear as /mcp__my-utils__<name>) and the user picks one. The
// server turns arguments into ready-made messages, which typically steer the
// model towards this server's tools and resources.
//
// Prompt arguments are always strings. The SDK rejects a prompts/get request
// that is missing a Required argument before our handler runs.
package prompts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/akmshasan/my-utils/internal/resources"
)

const maxArgLen = 8 << 10

func Register(s *mcp.Server) {
	s.AddPrompt(&mcp.Prompt{
		Name:        "debug_jwt",
		Title:       "Debug a JWT",
		Description: "Decode a JWT and explain its claims, expiry and likely problems.",
		Arguments: []*mcp.PromptArgument{
			{Name: "token", Description: "the JWT to inspect", Required: true},
		},
	}, debugJWT)

	s.AddPrompt(&mcp.Prompt{
		Name:        "write_cron",
		Title:       "Write a cron expression",
		Description: "Turn a plain-English schedule into a verified cron expression.",
		Arguments: []*mcp.PromptArgument{
			{Name: "schedule", Description: "the schedule in plain English, e.g. 'every weekday at 9:30am'", Required: true},
			{Name: "timezone", Description: "IANA timezone the job runs in (default UTC)"},
		},
	}, writeCron)

	s.AddPrompt(&mcp.Prompt{
		Name:        "meeting_planner",
		Title:       "Plan a meeting across timezones",
		Description: "Find overlapping working hours across several timezones.",
		Arguments: []*mcp.PromptArgument{
			{Name: "zones", Description: "comma-separated IANA zones, e.g. 'Asia/Kuala_Lumpur, Europe/London'", Required: true},
			{Name: "working_hours", Description: "local working hours (default 09:00-18:00)"},
			{Name: "date", Description: "date in YYYY-MM-DD (default today)"},
		},
	}, meetingPlanner)
}

func debugJWT(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	token, err := arg(req, "token", "")
	if err != nil {
		return nil, err
	}
	return userPrompt("Debug a JWT", fmt.Sprintf(`Inspect this JWT:

%s

1. Decode it with the jwt_decode tool.
2. Explain each header field and claim in plain language.
3. State whether it is expired or not yet valid, using the decoded exp/nbf times.
4. Flag problems: alg "none", missing exp, very long lifetime (> 24h), sensitive data in the payload.
5. Remind me the signature was not verified.`, token)), nil
}

func writeCron(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	schedule, err := arg(req, "schedule", "")
	if err != nil {
		return nil, err
	}
	tz, err := arg(req, "timezone", "UTC")
	if err != nil {
		return nil, err
	}
	return &mcp.GetPromptResult{
		Description: "Write a cron expression",
		Messages: []*mcp.PromptMessage{
			// Embedding a resource in a prompt: the model gets the reference
			// material in the same turn, without a separate resources/read.
			{Role: "user", Content: &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
				URI:      resources.CronCheatsheet,
				MIMEType: "text/markdown",
				Text:     resources.CronCheatsheetText(),
			}}},
			{Role: "user", Content: &mcp.TextContent{Text: fmt.Sprintf(`Write a standard 5-field cron expression for: %q
Timezone: %s

Use the cheatsheet above. Then verify the expression with the cron_explain tool
(timezone %q, count 5) and show the next run times. If the runs do not match
the request, fix the expression and verify again. Mention any DST or
day-of-month/day-of-week gotchas that apply.`, schedule, tz, tz)}},
		},
	}, nil
}

func meetingPlanner(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	zones, err := arg(req, "zones", "")
	if err != nil {
		return nil, err
	}
	hours, err := arg(req, "working_hours", "09:00-18:00")
	if err != nil {
		return nil, err
	}
	date, err := arg(req, "date", time.Now().UTC().Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return nil, fmt.Errorf("date must be YYYY-MM-DD, got %q", date)
	}

	var list []string
	for z := range strings.SplitSeq(zones, ",") {
		if z = strings.TrimSpace(z); z != "" {
			list = append(list, z)
		}
	}
	if len(list) < 2 {
		return nil, fmt.Errorf("zones needs at least 2 comma-separated timezones")
	}

	return userPrompt("Plan a meeting across timezones", fmt.Sprintf(`Find meeting slots on %s for people in: %s.
Each person works %s local time.

1. Use the timezone_convert tool to map each zone's working hours onto UTC for that date (DST matters).
2. Compute the overlap window. If there is none, suggest the least-bad options and who is outside hours.
3. Present a table: one row per zone with the proposed slot in local time.`, date, strings.Join(list, ", "), hours)), nil
}

// arg returns a trimmed argument, def if it is absent or empty.
func arg(req *mcp.GetPromptRequest, name, def string) (string, error) {
	v := strings.TrimSpace(req.Params.Arguments[name])
	if len(v) > maxArgLen {
		return "", fmt.Errorf("argument %q too long: %d bytes (max %d)", name, len(v), maxArgLen)
	}
	if v == "" {
		if def == "" {
			return "", fmt.Errorf("argument %q is required", name)
		}
		return def, nil
	}
	return v, nil
}

func userPrompt(desc, text string) *mcp.GetPromptResult {
	return &mcp.GetPromptResult{
		Description: desc,
		Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}},
	}
}
