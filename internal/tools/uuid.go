package tools

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxUUIDs = 100

type UUIDInput struct {
	Version int `json:"version,omitempty" jsonschema:"UUID version: 4 (random) or 7 (time-ordered). Default 4"`
	Count   int `json:"count,omitempty" jsonschema:"how many UUIDs to generate, 1-100. Default 1"`
}

type UUIDOutput struct {
	Version int      `json:"version"`
	UUIDs   []string `json:"uuids"`
}

func GenerateUUIDs(in UUIDInput) (UUIDOutput, error) {
	if in.Version == 0 {
		in.Version = 4
	}
	if in.Count == 0 {
		in.Count = 1
	}
	if in.Count < 1 || in.Count > maxUUIDs {
		return UUIDOutput{}, fmt.Errorf("count must be between 1 and %d, got %d", maxUUIDs, in.Count)
	}

	var gen func() (uuid.UUID, error)
	switch in.Version {
	case 4:
		gen = uuid.NewRandom
	case 7:
		gen = uuid.NewV7
	default:
		return UUIDOutput{}, fmt.Errorf("unsupported UUID version %d: use 4 or 7", in.Version)
	}

	out := UUIDOutput{Version: in.Version, UUIDs: make([]string, 0, in.Count)}
	for range in.Count {
		id, err := gen()
		if err != nil {
			return UUIDOutput{}, fmt.Errorf("generating UUID: %w", err)
		}
		out.UUIDs = append(out.UUIDs, id.String())
	}
	return out, nil
}

func registerUUID(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "uuid_generate",
		Title:       "Generate UUIDs",
		Description: "Generate one or more UUIDs (v4 random or v7 time-ordered).",
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: new(false)}, // not idempotent: new values every call
	}, func(ctx context.Context, req *mcp.CallToolRequest, in UUIDInput) (*mcp.CallToolResult, UUIDOutput, error) {
		out, err := GenerateUUIDs(in)
		return nil, out, err
	})
}
