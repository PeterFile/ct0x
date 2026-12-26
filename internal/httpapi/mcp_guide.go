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

type toolGuide struct {
	Name        domain.ToolName `json:"name"`
	Description string          `json:"description"`
	Schema      toolSchema      `json:"inputSchema"`
}

var guideTool = makeTool[toolGuideInput](domain.MemberMCPReadToolGuide)

func readToolGuide(ctx context.Context, s domain.Service, identity domain.ExecutionIdentity, args json.RawMessage) (toolGuide, error) {
	input, err := guideTool.decode(args)
	if err != nil {
		return toolGuide{}, err
	}
	name := input.(toolGuideInput).Name
	names, err := s.ListMemberTools(ctx, identity)
	if err != nil {
		return toolGuide{}, err
	}
	for _, tool := range memberTools {
		if tool.Name != name {
			continue
		}
		if !slices.Contains(names, tool.Name) {
			return toolGuide{}, domain.Forbidden
		}
		body, err := toolGuides.ReadFile("tool_guides/" + string(tool.Name) + ".txt")
		if err != nil {
			return toolGuide{}, domain.Internal
		}
		return toolGuide{Name: tool.Name, Description: strings.TrimSpace(string(body)), Schema: tool.Schema}, nil
	}
	return toolGuide{}, domain.Problem{Code: domain.Invalid, Message: "参数 name 不是有效的成员工具名，请传入 tools/list 返回的裸工具名"}
}
