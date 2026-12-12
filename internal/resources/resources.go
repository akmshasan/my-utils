// Package resources exposes read-only context the client can load.
//
// Tools vs resources:
//   - A tool is something the MODEL decides to call, with arguments.
//   - A resource is data identified by a URI. The client (or the user, e.g.
//     via @-mentions in Claude Code) decides to attach it to the conversation.
//
// Two kinds are shown here:
//   - static resource:   a fixed URI listed in resources/list
//   - resource template: a URI pattern (RFC 6570), listed in
//     resources/templates/list; the client fills in the variables.
package resources

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	Scheme           = "myutils://"
	CronCheatsheet   = Scheme + "cheatsheet/cron"
	CommonTimezones  = Scheme + "timezones/common"
	timezonePrefix   = Scheme + "timezone/"
	TimezoneTemplate = timezonePrefix + "{+zone}" // '+' lets the value contain '/', e.g. America/New_York
)

//go:embed cron_cheatsheet.md
var cronCheatsheet string

// commonZones is a curated list; the full IANA list is ~600 entries, which
// is too much context to hand an LLM in one go.
var commonZones = []string{
	"UTC",
	"America/Los_Angeles", "America/Denver", "America/Chicago", "America/New_York", "America/Sao_Paulo",
	"Europe/London", "Europe/Paris", "Europe/Berlin", "Europe/Istanbul",
	"Africa/Cairo", "Africa/Johannesburg",
	"Asia/Dubai", "Asia/Kolkata", "Asia/Dhaka", "Asia/Bangkok", "Asia/Jakarta",
	"Asia/Kuala_Lumpur", "Asia/Singapore", "Asia/Shanghai", "Asia/Tokyo", "Asia/Seoul",
	"Australia/Sydney", "Pacific/Auckland",
}

// now is a variable so tests can pin the clock.
var now = time.Now

type ZoneInfo struct {
	Zone        string `json:"zone"`
	CurrentTime string `json:"current_time"`
	Offset      string `json:"utc_offset"`
	Abbrev      string `json:"abbreviation"`
	IsDST       bool   `json:"is_dst"`
}

func zoneInfo(name string, t time.Time) (ZoneInfo, error) {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return ZoneInfo{}, err
	}
	lt := t.In(loc)
	abbr, _ := lt.Zone()
	return ZoneInfo{
		Zone:        loc.String(),
		CurrentTime: lt.Format("2006-01-02 15:04:05 Mon"),
		Offset:      lt.Format("-07:00"),
		Abbrev:      abbr,
		IsDST:       lt.IsDST(),
	}, nil
}

func Register(s *mcp.Server) {
	s.AddResource(&mcp.Resource{
		URI:         CronCheatsheet,
		Name:        "cron-cheatsheet",
		Title:       "Cron syntax cheatsheet",
		Description: "Field order, operators, descriptors and common examples for 5-field cron.",
		MIMEType:    "text/markdown",
	}, readCronCheatsheet)

	s.AddResource(&mcp.Resource{
		URI:         CommonTimezones,
		Name:        "common-timezones",
		Title:       "Common timezones",
		Description: "Frequently used IANA timezones with their current time and UTC offset.",
		MIMEType:    "application/json",
	}, readCommonTimezones)

	s.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: TimezoneTemplate,
		Name:        "timezone-info",
		Title:       "Timezone info",
		Description: "Current time, UTC offset and DST status for one IANA zone, e.g. " + timezonePrefix + "Asia/Kuala_Lumpur",
		MIMEType:    "application/json",
	}, readTimezone)
}

func readCronCheatsheet(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	return textResult(req.Params.URI, "text/markdown", cronCheatsheet), nil
}

func readCommonTimezones(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	t := now()
	out := make([]ZoneInfo, 0, len(commonZones))
	for _, z := range commonZones {
		info, err := zoneInfo(z, t)
		if err != nil {
			return nil, fmt.Errorf("loading %s: %w", z, err) // tzdata is embedded, so this is a bug
		}
		out = append(out, info)
	}
	return jsonResult(req.Params.URI, out)
}

func readTimezone(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := req.Params.URI
	zone, err := url.PathUnescape(strings.TrimPrefix(uri, timezonePrefix))
	if err != nil || zone == "" || zone == uri {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	info, err := zoneInfo(zone, now())
	if err != nil {
		// Unknown zone: "not found" is the correct protocol answer, not an internal error.
		return nil, mcp.ResourceNotFoundError(uri)
	}
	return jsonResult(uri, info)
}

func textResult(uri, mime, text string) *mcp.ReadResourceResult {
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: mime, Text: text}}}
}

func jsonResult(uri string, v any) (*mcp.ReadResourceResult, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return textResult(uri, "application/json", string(b)), nil
}

// CronCheatsheetText is exported so prompts can embed the same content.
func CronCheatsheetText() string { return cronCheatsheet }

// NameForURI maps a URI to its resource/template name. Used as a
// low-cardinality label in metrics and span names: every zone URI becomes
// "timezone-info" instead of creating one series per zone.
func NameForURI(uri string) string {
	switch {
	case uri == CronCheatsheet:
		return "cron-cheatsheet"
	case uri == CommonTimezones:
		return "common-timezones"
	case strings.HasPrefix(uri, timezonePrefix):
		return "timezone-info"
	}
	return "unknown"
}
