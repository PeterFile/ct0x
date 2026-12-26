package httpapi

import (
	"encoding/base64"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type skillRead struct {
	domain.ToolLoadSkillInput
	Offset int `json:"offset,omitempty"`
}

func skillPage(result domain.ToolLoadSkillResult, offset int) (domain.ToolLoadSkillResult, error) {
	raw := result.Content
	text := utf8.ValidString(raw)
	if offset < 0 || offset > 0 && (offset >= len(raw) || text && !utf8.RuneStart(raw[offset])) {
		return domain.ToolLoadSkillResult{}, domain.Invalid
	}
	encode := func(data string) string {
		if text {
			return data
		}
		result.Encoding = "base64"
		return base64.StdEncoding.EncodeToString([]byte(data))
	}
	if offset == 0 && len(raw) < domain.MaxMCPToolPayloadBytes {
		result.Content = encode(raw)
		if _, err := domain.MarshalMCPToolPayload(result); err == nil {
			return result, nil
		}
	}
	result.Skill.Content = ""
	result.Skill.Resources = nil
	end := min(len(raw), offset+domain.MaxWorkspaceReadChunkBytes)
	if text {
		for end < len(raw) && !utf8.RuneStart(raw[end]) {
			end--
		}
	}
	if end < len(raw) {
		result.NextOffset = end
	}
	result.Content = encode(raw[offset:end])
	return result, nil
}
