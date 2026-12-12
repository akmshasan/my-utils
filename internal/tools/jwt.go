package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxJWTLen = 64 << 10

type JWTInput struct {
	Token string `json:"token" jsonschema:"the JWT (header.payload.signature); a leading 'Bearer ' is ignored"`
}

type JWTOutput struct {
	Header  map[string]any `json:"header"`
	Payload map[string]any `json:"payload"`
	// Human-readable versions of exp / iat / nbf (RFC3339, UTC).
	Times    map[string]string `json:"times,omitempty"`
	Expired  *bool             `json:"expired,omitempty"`
	Verified bool              `json:"signature_verified"`
	Warning  string            `json:"warning"`
}

func DecodeJWT(in JWTInput, now time.Time) (JWTOutput, error) {
	tok := strings.TrimSpace(in.Token)
	tok = strings.TrimSpace(strings.TrimPrefix(tok, "Bearer "))
	if tok == "" {
		return JWTOutput{}, fmt.Errorf("token is empty")
	}
	if len(tok) > maxJWTLen {
		return JWTOutput{}, fmt.Errorf("token too large: %d bytes (max %d)", len(tok), maxJWTLen)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return JWTOutput{}, fmt.Errorf("a JWT has 3 dot-separated parts, got %d", len(parts))
	}

	var out JWTOutput
	if err := decodeJWTPart(parts[0], &out.Header); err != nil {
		return JWTOutput{}, fmt.Errorf("header: %w", err)
	}
	if err := decodeJWTPart(parts[1], &out.Payload); err != nil {
		return JWTOutput{}, fmt.Errorf("payload: %w", err)
	}

	out.Times = map[string]string{}
	for _, claim := range []string{"exp", "iat", "nbf"} {
		if t, ok := numericDate(out.Payload[claim]); ok {
			out.Times[claim] = t.UTC().Format(time.RFC3339)
			if claim == "exp" {
				expired := now.After(t)
				out.Expired = &expired
			}
		}
	}
	if len(out.Times) == 0 {
		out.Times = nil
	}
	out.Warning = "Signature NOT verified. Do not trust these claims for authorization decisions."
	return out, nil
}

func decodeJWTPart(seg string, dst *map[string]any) error {
	// JWTs use unpadded base64url, but tolerate padding.
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(seg, "="))
	if err != nil {
		return fmt.Errorf("invalid base64url: %w", err)
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber() // keep large integers exact
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}

// numericDate converts a JWT NumericDate (seconds since epoch) to time.Time.
func numericDate(v any) (time.Time, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return time.Time{}, false
	}
	f, err := n.Float64()
	if err != nil {
		return time.Time{}, false
	}
	sec := int64(f)
	return time.Unix(sec, int64((f-float64(sec))*1e9)), true
}

func registerJWT(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "jwt_decode",
		Title:       "Decode JWT",
		Description: "Decode a JWT's header and payload, show exp/iat/nbf as dates and whether it is expired. Does NOT verify the signature.",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in JWTInput) (*mcp.CallToolResult, JWTOutput, error) {
		out, err := DecodeJWT(in, time.Now())
		return nil, out, err
	})
}
