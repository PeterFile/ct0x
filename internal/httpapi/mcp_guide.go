package httpapi

import (
	"context"
	"embed"
	"encoding/json"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

//go:embed tool_guides/*.txt
var toolGuides embed.FS

type toolGuideInput struct {
	Name domain.ToolName `json:"name"`
}

var guideTool = makeTool[toolGuideInput](domain.MemberMCPReadToolGuide, "Read the instructions and input schema for one listed member tool by name.")

func readToolGuide(ctx context.Context, s domain.Service, identity domain.ExecutionIdentity, args json.RawMessage) (toolDefinition, error) {
	input, valid := guideTool.decode(args)
	if !valid {
		return toolDefinition{}, domain.Invalid
	}
	name := input.(toolGuideInput).Name
	names, err := s.ListMemberTools(ctx, identity)
	if err != nil {
		return toolDefinition{}, err
	}
	for _, tool := range memberTools {
		if tool.Name != name {
			continue
		}
		if !slices.Contains(names, tool.Name) {
			return toolDefinition{}, domain.Forbidden
		}
		body, err := toolGuides.ReadFile("tool_guides/" + string(tool.Name) + ".txt")
		if err != nil {
			return toolDefinition{}, domain.Internal
		}
		tool.Description = strings.TrimSpace(string(body))
		return tool, nil
	}
	return toolDefinition{}, domain.Invalid
}
