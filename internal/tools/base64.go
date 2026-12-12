package tools

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxBase64Input = 1 << 20

type Base64Input struct {
	Text    string `json:"text" jsonschema:"input text: plain text to encode, or base64 to decode"`
	Variant string `json:"variant,omitempty" jsonschema:"std, url, raw-std or raw-url (raw = no padding). Default std"`
}

type Base64Output struct {
	Variant string `json:"variant"`
	Result  string `json:"result"`
	// For decode only: false when decoded bytes are not valid UTF-8 and the
	// result is shown as hex instead.
	IsUTF8 *bool `json:"is_utf8,omitempty"`
}

func base64Encoding(variant string) (*base64.Encoding, string, error) {
	v := strings.ToLower(cmpOr(variant, "std"))
	switch v {
	case "std":
		return base64.StdEncoding, v, nil
	case "url":
		return base64.URLEncoding, v, nil
	case "raw-std":
		return base64.RawStdEncoding, v, nil
	case "raw-url":
		return base64.RawURLEncoding, v, nil
	}
	return nil, "", fmt.Errorf("unsupported variant %q: use std, url, raw-std or raw-url", variant)
}

func Base64Encode(in Base64Input) (Base64Output, error) {
	if len(in.Text) > maxBase64Input {
		return Base64Output{}, fmt.Errorf("text too large: %d bytes (max %d)", len(in.Text), maxBase64Input)
	}
	enc, v, err := base64Encoding(in.Variant)
	if err != nil {
		return Base64Output{}, err
	}
	return Base64Output{Variant: v, Result: enc.EncodeToString([]byte(in.Text))}, nil
}

func Base64Decode(in Base64Input) (Base64Output, error) {
	if len(in.Text) > maxBase64Input {
		return Base64Output{}, fmt.Errorf("text too large: %d bytes (max %d)", len(in.Text), maxBase64Input)
	}
	enc, v, err := base64Encoding(in.Variant)
	if err != nil {
		return Base64Output{}, err
	}
	b, err := enc.DecodeString(strings.TrimSpace(in.Text))
	if err != nil {
		return Base64Output{}, fmt.Errorf("invalid %s base64: %w", v, err)
	}
	ok := utf8.Valid(b)
	out := Base64Output{Variant: v, IsUTF8: &ok}
	if ok {
		out.Result = string(b)
	} else {
		out.Result = fmt.Sprintf("%x", b)
	}
	return out, nil
}

func registerBase64(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "base64_encode",
		Title:       "Base64 encode",
		Description: "Encode UTF-8 text as base64.",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in Base64Input) (*mcp.CallToolResult, Base64Output, error) {
		out, err := Base64Encode(in)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "base64_decode",
		Title:       "Base64 decode",
		Description: "Decode base64 to text. Binary (non-UTF-8) results are returned as hex.",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in Base64Input) (*mcp.CallToolResult, Base64Output, error) {
		out, err := Base64Decode(in)
		return nil, out, err
	})
}
