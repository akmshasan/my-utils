package tools

import (
	"encoding/base64"
	"strconv"
	"strings"
	"testing"
	"time"
)

var fixedNow = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func TestGenerateUUIDs(t *testing.T) {
	out, err := GenerateUUIDs(UUIDInput{Version: 7, Count: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.UUIDs) != 3 {
		t.Fatalf("got %d uuids, want 3", len(out.UUIDs))
	}
	for _, u := range out.UUIDs {
		if u[14] != '7' {
			t.Errorf("%s is not a v7 UUID", u)
		}
	}
	for _, bad := range []UUIDInput{{Version: 1}, {Count: 101}, {Count: -1}} {
		if _, err := GenerateUUIDs(bad); err == nil {
			t.Errorf("GenerateUUIDs(%+v): expected error", bad)
		}
	}
}

func TestHash(t *testing.T) {
	tests := []struct {
		in   HashInput
		want string
	}{
		{HashInput{Text: "hello"}, "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"},
		{HashInput{Text: "hello", Algorithm: "MD5"}, "5d41402abc4b2a76b9719d911017c592"},
		{HashInput{Text: "", Algorithm: "sha1"}, "da39a3ee5e6b4b0d3255bfef95601890afd80709"},
	}
	for _, tt := range tests {
		got, err := Hash(tt.in)
		if err != nil {
			t.Fatal(err)
		}
		if got.Digest != tt.want {
			t.Errorf("Hash(%+v) = %s, want %s", tt.in, got.Digest, tt.want)
		}
	}
	if _, err := Hash(HashInput{Text: "x", Algorithm: "crc32"}); err == nil {
		t.Error("expected error for unsupported algorithm")
	}
}

func TestBase64RoundTrip(t *testing.T) {
	for _, v := range []string{"", "std", "url", "raw-std", "raw-url"} {
		enc, err := Base64Encode(Base64Input{Text: "héllo?>>", Variant: v})
		if err != nil {
			t.Fatal(err)
		}
		dec, err := Base64Decode(Base64Input{Text: enc.Result, Variant: v})
		if err != nil {
			t.Fatalf("variant %q: %v", v, err)
		}
		if dec.Result != "héllo?>>" {
			t.Errorf("variant %q: round trip got %q", v, dec.Result)
		}
	}
	bin, err := Base64Decode(Base64Input{Text: "//79"}) // 0xff 0xfe 0xfd
	if err != nil {
		t.Fatal(err)
	}
	if *bin.IsUTF8 || bin.Result != "fffefd" {
		t.Errorf("binary decode = %+v, want hex fffefd", bin)
	}
	if _, err := Base64Decode(Base64Input{Text: "not base64!"}); err == nil {
		t.Error("expected error for invalid base64")
	}
}

func TestDecodeJWT(t *testing.T) {
	seg := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	exp := fixedNow.Add(-time.Hour).Unix()
	tok := seg(`{"alg":"HS256","typ":"JWT"}`) + "." +
		seg(`{"sub":"123","iat":1700000000,"exp":`+itoa(exp)+`}`) + ".sig"

	out, err := DecodeJWT(JWTInput{Token: "Bearer " + tok}, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	if out.Header["alg"] != "HS256" || out.Payload["sub"] != "123" {
		t.Errorf("unexpected decode: %+v", out)
	}
	if out.Expired == nil || !*out.Expired {
		t.Error("token should be expired")
	}
	if out.Times["iat"] != "2023-11-14T22:13:20Z" {
		t.Errorf("iat = %s", out.Times["iat"])
	}
	for _, bad := range []string{"", "a.b", "!!!.e30.x"} {
		if _, err := DecodeJWT(JWTInput{Token: bad}, fixedNow); err == nil {
			t.Errorf("DecodeJWT(%q): expected error", bad)
		}
	}
}

func TestConvertTimezone(t *testing.T) {
	out, err := ConvertTimezone(TimezoneInput{
		Time:     "2026-07-01 09:00",
		FromZone: "Asia/Kuala_Lumpur",
		ToZones:  []string{"UTC", "America/New_York"},
	}, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.Converted[0].Time; got != "2026-07-01 01:00:00" {
		t.Errorf("UTC = %s", got)
	}
	if got := out.Converted[1]; got.Time != "2026-06-30 21:00:00" || got.Abbrev != "EDT" {
		t.Errorf("New York = %+v (want DST-aware EDT)", got)
	}
	// Explicit offset wins over from_zone.
	out, _ = ConvertTimezone(TimezoneInput{Time: "2026-01-01T00:00:00+02:00", FromZone: "Asia/Tokyo", ToZones: []string{"UTC"}}, fixedNow)
	if got := out.Converted[0].Time; got != "2025-12-31 22:00:00" {
		t.Errorf("offset input = %s", got)
	}
	if _, err := ConvertTimezone(TimezoneInput{ToZones: []string{"Mars/Olympus"}}, fixedNow); err == nil {
		t.Error("expected error for unknown zone")
	}
}

func TestExplainCron(t *testing.T) {
	out, err := ExplainCron(CronInput{Expression: "*/15 9-17 * * 1-5", Count: 3}, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	// fixedNow is Saturday 2026-12-12; next weekday run is Monday 09:00.
	if !strings.HasPrefix(out.NextRuns[0], "2026-12-14 09:00:00") {
		t.Errorf("first run = %s", out.NextRuns[0])
	}
	if out.Fields["hour"] != "9-17" {
		t.Errorf("fields = %v", out.Fields)
	}
	if _, err := ExplainCron(CronInput{Expression: "@daily", Timezone: "Asia/Kuala_Lumpur"}, fixedNow); err != nil {
		t.Errorf("@daily: %v", err)
	}
	for _, bad := range []string{"", "* * *", "61 * * * *", "0 0 30 2 *"} {
		if _, err := ExplainCron(CronInput{Expression: bad}, fixedNow); err == nil {
			t.Errorf("ExplainCron(%q): expected error", bad)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestInputLimits(t *testing.T) {
	big := strings.Repeat("a", maxHashInput+1)
	if _, err := Hash(HashInput{Text: big}); err == nil {
		t.Error("Hash accepted oversized input")
	}
	if _, err := Hash(HashInput{Text: "x", Encoding: "base32"}); err == nil {
		t.Error("Hash accepted unknown encoding")
	}
	if _, err := Base64Encode(Base64Input{Text: big}); err == nil {
		t.Error("Base64Encode accepted oversized input")
	}
	if _, err := Base64Decode(Base64Input{Text: big}); err == nil {
		t.Error("Base64Decode accepted oversized input")
	}
	if _, err := Base64Decode(Base64Input{Text: "aGk=", Variant: "nope"}); err == nil {
		t.Error("Base64Decode accepted unknown variant")
	}
	if _, err := DecodeJWT(JWTInput{Token: strings.Repeat("a", maxJWTLen+1)}, fixedNow); err == nil {
		t.Error("DecodeJWT accepted oversized token")
	}
	zones := make([]string, maxTargetZones+1)
	if _, err := ConvertTimezone(TimezoneInput{ToZones: zones}, fixedNow); err == nil {
		t.Error("ConvertTimezone accepted too many zones")
	}
	if _, err := ConvertTimezone(TimezoneInput{FromZone: "Nowhere/X", ToZones: []string{"UTC"}}, fixedNow); err == nil {
		t.Error("ConvertTimezone accepted unknown from_zone")
	}
	if _, err := ConvertTimezone(TimezoneInput{Time: "yesterday", ToZones: []string{"UTC"}}, fixedNow); err == nil {
		t.Error("ConvertTimezone accepted unparseable time")
	}
	for _, in := range []CronInput{
		{Expression: "@daily", Count: 21},
		{Expression: "@daily", Timezone: "Nowhere/X"},
		{Expression: "CRON_TZ=UTC 0 * * * *"},
	} {
		if _, err := ExplainCron(in, fixedNow); err == nil {
			t.Errorf("ExplainCron(%+v): expected error", in)
		}
	}
}

func TestJWTPayloadErrorsAndNbf(t *testing.T) {
	seg := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	hdr := seg(`{"alg":"none"}`)
	if _, err := DecodeJWT(JWTInput{Token: hdr + ".!!!.x"}, fixedNow); err == nil {
		t.Error("bad payload base64 accepted")
	}
	if _, err := DecodeJWT(JWTInput{Token: hdr + "." + seg("not json") + ".x"}, fixedNow); err == nil {
		t.Error("non-JSON payload accepted")
	}
	out, err := DecodeJWT(JWTInput{Token: hdr + "." + seg(`{"nbf":1700000000.5,"exp":"soon"}`) + ".x"}, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	if out.Times["nbf"] == "" || out.Expired != nil {
		t.Errorf("nbf/exp handling: %+v", out)
	}
}
