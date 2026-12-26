package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDelegationToolsDescribePrerequisites(t *testing.T) {
	for _, name := range []domain.ToolName{domain.ToolCreateTask, domain.ToolDelegateWork, domain.ToolHandbackWork} {
		guide, raw := fetchToolGuide(t, name)
		var schema toolSchema
		if err := json.Unmarshal(raw, &schema); err != nil || schema.Properties == nil {
			t.Fatalf("%s 参数声明缺失 %v", name, err)
		}
		if name == domain.ToolHandbackWork {
			field := (*schema.Properties)["ready_for_dependents"]
			if field.Type != "boolean" || !strings.Contains(field.Description, "owner") || !strings.Contains(guide, "ready_for_dependents") {
				t.Fatal("负责人阶段交回缺少就绪声明")
			}
		} else {
			field := (*schema.Properties)["depends_on"]
			if field.Type != "array" || field.Items == nil || field.Items.Type != "string" || !strings.Contains(field.Description, "owner") || !strings.Contains(guide, "depends_on") {
				t.Fatalf("%s 未声明如何等待上游交回", name)
			}
		}
	}
}
