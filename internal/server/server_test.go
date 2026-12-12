package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/akmshasan/my-utils/internal/resources"
)

func connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	ss, err := New("test", Options{}).Connect(ctx, serverT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func TestCapabilitiesAdvertised(t *testing.T) {
	caps := connect(t).InitializeResult().Capabilities
	if caps.Tools == nil || caps.Resources == nil || caps.Prompts == nil {
		t.Fatalf("missing capabilities: %+v", caps)
	}
}

func TestListResourcesAndTemplates(t *testing.T) {
	cs := connect(t)
	ctx := context.Background()

	res, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range res.Resources {
		got[r.URI] = true
	}
	for _, want := range []string{resources.CronCheatsheet, resources.CommonTimezones} {
		if !got[want] {
			t.Errorf("resource %s not listed", want)
		}
	}

	tmpl, err := cs.ListResourceTemplates(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tmpl.ResourceTemplates) != 1 || tmpl.ResourceTemplates[0].URITemplate != resources.TimezoneTemplate {
		t.Errorf("templates = %+v", tmpl.ResourceTemplates)
	}
}

func TestReadResources(t *testing.T) {
	cs := connect(t)
	ctx := context.Background()

	read := func(uri string) *mcp.ResourceContents {
		t.Helper()
		res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("read %s: %v", uri, err)
		}
		return res.Contents[0]
	}

	if c := read(resources.CronCheatsheet); !strings.Contains(c.Text, "day of week") || c.MIMEType != "text/markdown" {
		t.Errorf("cheatsheet = %.80q (%s)", c.Text, c.MIMEType)
	}

	var zones []resources.ZoneInfo
	if err := json.Unmarshal([]byte(read(resources.CommonTimezones).Text), &zones); err != nil || len(zones) < 10 {
		t.Errorf("common zones: %v, %d entries", err, len(zones))
	}

	// Template with a '/' inside the variable: exercises {+zone}.
	var info resources.ZoneInfo
	if err := json.Unmarshal([]byte(read("myutils://timezone/America/New_York").Text), &info); err != nil {
		t.Fatal(err)
	}
	if info.Zone != "America/New_York" {
		t.Errorf("zone = %+v", info)
	}
	if err := json.Unmarshal([]byte(read("myutils://timezone/UTC").Text), &info); err != nil || info.Offset != "+00:00" {
		t.Errorf("UTC = %+v, %v", info, err)
	}

	for _, bad := range []string{"myutils://timezone/Mars/Olympus", "myutils://nope"} {
		if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: bad}); err == nil {
			t.Errorf("read %s: expected not-found error", bad)
		}
	}
}

func TestPrompts(t *testing.T) {
	cs := connect(t)
	ctx := context.Background()

	list, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Prompts) != 3 {
		t.Errorf("got %d prompts, want 3", len(list.Prompts))
	}

	get := func(name string, args map[string]string) (*mcp.GetPromptResult, error) {
		return cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: name, Arguments: args})
	}

	res, err := get("write_cron", map[string]string{"schedule": "every weekday at 9:30", "timezone": "Asia/Kuala_Lumpur"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Messages) != 2 {
		t.Fatalf("write_cron: %d messages, want 2 (embedded cheatsheet + instruction)", len(res.Messages))
	}
	if er, ok := res.Messages[0].Content.(*mcp.EmbeddedResource); !ok || er.Resource.URI != resources.CronCheatsheet {
		t.Errorf("first message should embed the cheatsheet, got %T", res.Messages[0].Content)
	}
	if txt := res.Messages[1].Content.(*mcp.TextContent).Text; !strings.Contains(txt, "Asia/Kuala_Lumpur") {
		t.Errorf("timezone missing from prompt: %s", txt)
	}

	res, err = get("meeting_planner", map[string]string{"zones": "Asia/Dhaka, Europe/London", "date": "2026-12-14"})
	if err != nil {
		t.Fatal(err)
	}
	if txt := res.Messages[0].Content.(*mcp.TextContent).Text; !strings.Contains(txt, "09:00-18:00") {
		t.Errorf("default working hours missing: %s", txt)
	}

	if _, err := get("debug_jwt", map[string]string{"token": "a.b.c"}); err != nil {
		t.Errorf("debug_jwt: %v", err)
	}

	// Errors: missing required arg (rejected by the SDK) and invalid args (rejected by us).
	for name, args := range map[string]map[string]string{
		"debug_jwt":       nil,
		"write_cron":      {"timezone": "UTC"},
		"meeting_planner": {"zones": "UTC"},
	} {
		if _, err := get(name, args); err == nil {
			t.Errorf("%s(%v): expected error", name, args)
		}
	}
	if _, err := get("meeting_planner", map[string]string{"zones": "UTC,Asia/Tokyo", "date": "tomorrow"}); err == nil {
		t.Error("expected error for bad date")
	}
}
