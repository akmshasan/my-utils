package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/robfig/cron/v3"
)

const maxCronRuns = 20

// Standard 5-field cron (minute hour day-of-month month day-of-week) plus
// descriptors like @daily, @hourly, @every 5m.
var cronParser = cron.NewParser(
	cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor,
)

var cronFieldNames = []string{"minute", "hour", "day_of_month", "month", "day_of_week"}

type CronInput struct {
	Expression string `json:"expression" jsonschema:"5-field cron expression (e.g. '*/15 9-17 * * 1-5') or descriptor (@daily, @every 1h)"`
	Timezone   string `json:"timezone,omitempty" jsonschema:"IANA zone the schedule runs in. Default UTC"`
	Count      int    `json:"count,omitempty" jsonschema:"number of upcoming run times to list, 1-20. Default 5"`
}

type CronOutput struct {
	Expression string            `json:"expression"`
	Timezone   string            `json:"timezone"`
	Fields     map[string]string `json:"fields,omitempty"`
	NextRuns   []string          `json:"next_runs"`
}

func ExplainCron(in CronInput, now time.Time) (CronOutput, error) {
	expr := strings.TrimSpace(in.Expression)
	if expr == "" {
		return CronOutput{}, fmt.Errorf("expression is empty")
	}
	if strings.HasPrefix(expr, "TZ=") || strings.HasPrefix(expr, "CRON_TZ=") {
		return CronOutput{}, fmt.Errorf("put the timezone in the 'timezone' argument, not the expression")
	}
	count := in.Count
	if count == 0 {
		count = 5
	}
	if count < 1 || count > maxCronRuns {
		return CronOutput{}, fmt.Errorf("count must be between 1 and %d, got %d", maxCronRuns, count)
	}
	loc, err := time.LoadLocation(cmpOr(in.Timezone, "UTC"))
	if err != nil {
		return CronOutput{}, fmt.Errorf("unknown timezone %q: %w", in.Timezone, err)
	}

	sched, err := cronParser.Parse(expr)
	if err != nil {
		return CronOutput{}, fmt.Errorf("invalid cron expression: %w", err)
	}

	out := CronOutput{Expression: expr, Timezone: loc.String()}
	if f := strings.Fields(expr); len(f) == 5 {
		out.Fields = make(map[string]string, 5)
		for i, name := range cronFieldNames {
			out.Fields[name] = f[i]
		}
	}

	t := now.In(loc)
	for range count {
		t = sched.Next(t)
		if t.IsZero() { // schedule can never fire, e.g. "0 0 30 2 *"
			break
		}
		out.NextRuns = append(out.NextRuns, t.Format("2006-01-02 15:04:05 MST (Mon)"))
	}
	if len(out.NextRuns) == 0 {
		return CronOutput{}, fmt.Errorf("expression %q never fires", expr)
	}
	return out, nil
}

func registerCron(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "cron_explain",
		Title:       "Explain cron expression",
		Description: "Validate a cron expression, break down its fields and list the next run times in a timezone.",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in CronInput) (*mcp.CallToolResult, CronOutput, error) {
		out, err := ExplainCron(in, time.Now())
		return nil, out, err
	})
}
