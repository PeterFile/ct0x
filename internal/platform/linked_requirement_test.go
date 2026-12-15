package platform

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestLinkedTaskRequirementLanguage(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"补充要求：保留日期列", "supplement"},
		{"要求改为保留日期列", "supplement"},
		{"要求改为保留日期列吗？", ""},
		{"如果要求改为保留日期列，成本会增加", ""},
		{"验收改为明天", ""},
	} {
		if got := linkedTaskAction(domain.Message{TaskID: "task", Content: tc.body}); got != tc.want {
			t.Errorf("关联任务原话 %q 被归为 %q，预期 %q", tc.body, got, tc.want)
		}
	}
}
