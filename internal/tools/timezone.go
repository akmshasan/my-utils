package tools

import (
	"context"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // embed the IANA tz database so the binary works in minimal containers

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxTargetZones = 20

// Accepted input layouts, tried in order.
var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04",
	"2006-01-02 15:04",
	"2006-01-02",
}

type TimezoneInput struct {
	Time     string   `json:"time,omitempty" jsonschema:"time to convert: RFC3339 or 'YYYY-MM-DD HH:MM[:SS]'. Use 'now' or omit for the current time"`
	FromZone string   `json:"from_zone,omitempty" jsonschema:"IANA zone of the input when it has no offset, e.g. Asia/Kuala_Lumpur. Default UTC"`
	ToZones  []string `json:"to_zones" jsonschema:"IANA zones to convert to, e.g. [\"UTC\", \"America/New_York\"]"`
}

type ZoneTime struct {
	Zone    string `json:"zone"`
	Time    string `json:"time"`
	Offset  string `json:"offset"`
	Abbrev  string `json:"abbreviation"`
	Weekday string `json:"weekday"`
}

type TimezoneOutput struct {
	Input     string     `json:"input"`
	UnixSecs  int64      `json:"unix_seconds"`
	Converted []ZoneTime `json:"converted"`
}

func ConvertTimezone(in TimezoneInput, now time.Time) (TimezoneOutput, error) {
	if len(in.ToZones) == 0 {
		return TimezoneOutput{}, fmt.Errorf("to_zones must contain at least one zone")
	}
	if len(in.ToZones) > maxTargetZones {
		return TimezoneOutput{}, fmt.Errorf("too many zones: %d (max %d)", len(in.ToZones), maxTargetZones)
	}

	from, err := time.LoadLocation(cmpOr(in.FromZone, "UTC"))
	if err != nil {
		return TimezoneOutput{}, fmt.Errorf("unknown from_zone %q: %w", in.FromZone, err)
	}

	t, err := parseTime(in.Time, from, now)
	if err != nil {
		return TimezoneOutput{}, err
	}

	out := TimezoneOutput{Input: t.Format(time.RFC3339), UnixSecs: t.Unix()}
	for _, z := range in.ToZones {
		loc, err := time.LoadLocation(strings.TrimSpace(z))
		if err != nil {
			return TimezoneOutput{}, fmt.Errorf("unknown zone %q: %w", z, err)
		}
		lt := t.In(loc)
		abbr, _ := lt.Zone()
		out.Converted = append(out.Converted, ZoneTime{
			Zone:    loc.String(),
			Time:    lt.Format("2006-01-02 15:04:05"),
			Offset:  lt.Format("-07:00"),
			Abbrev:  abbr,
			Weekday: lt.Weekday().String(),
		})
	}
	return out, nil
}

func parseTime(s string, loc *time.Location, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "now") {
		return now.In(loc), nil
	}
	for _, layout := range timeLayouts {
		// ParseInLocation uses loc only when the string carries no offset.
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse time %q: use RFC3339 (2026-12-12T09:30:00Z) or 'YYYY-MM-DD HH:MM'", s)
}

func registerTimezone(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "timezone_convert",
		Title:       "Convert timezone",
		Description: "Convert a point in time between IANA timezones (DST-aware).",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in TimezoneInput) (*mcp.CallToolResult, TimezoneOutput, error) {
		out, err := ConvertTimezone(in, time.Now())
		return nil, out, err
	})
}
