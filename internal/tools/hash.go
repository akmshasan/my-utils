package tools

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 1 MiB is plenty for a chat-driven tool and keeps memory bounded.
const maxHashInput = 1 << 20

var hashers = map[string]func() hash.Hash{
	"md5":    md5.New,
	"sha1":   sha1.New,
	"sha256": sha256.New,
	"sha512": sha512.New,
}

type HashInput struct {
	Text      string `json:"text" jsonschema:"the text to hash (UTF-8)"`
	Algorithm string `json:"algorithm,omitempty" jsonschema:"md5, sha1, sha256 or sha512. Default sha256"`
	Encoding  string `json:"encoding,omitempty" jsonschema:"output encoding: hex or base64. Default hex"`
}

type HashOutput struct {
	Algorithm string `json:"algorithm"`
	Encoding  string `json:"encoding"`
	Digest    string `json:"digest"`
}

func Hash(in HashInput) (HashOutput, error) {
	if len(in.Text) > maxHashInput {
		return HashOutput{}, fmt.Errorf("text too large: %d bytes (max %d)", len(in.Text), maxHashInput)
	}
	algo := strings.ToLower(cmpOr(in.Algorithm, "sha256"))
	enc := strings.ToLower(cmpOr(in.Encoding, "hex"))

	newHash, ok := hashers[algo]
	if !ok {
		return HashOutput{}, fmt.Errorf("unsupported algorithm %q: use md5, sha1, sha256 or sha512", in.Algorithm)
	}
	h := newHash()
	h.Write([]byte(in.Text)) // hash.Hash.Write never returns an error
	sum := h.Sum(nil)

	var digest string
	switch enc {
	case "hex":
		digest = hex.EncodeToString(sum)
	case "base64":
		digest = base64.StdEncoding.EncodeToString(sum)
	default:
		return HashOutput{}, fmt.Errorf("unsupported encoding %q: use hex or base64", in.Encoding)
	}
	return HashOutput{Algorithm: algo, Encoding: enc, Digest: digest}, nil
}

func registerHash(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "hash",
		Title:       "Hash text",
		Description: "Compute a cryptographic hash (md5, sha1, sha256, sha512) of text. md5/sha1 are for checksums only, not security.",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in HashInput) (*mcp.CallToolResult, HashOutput, error) {
		out, err := Hash(in)
		return nil, out, err
	})
}

// cmpOr returns v, or def when v is empty.
func cmpOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
