package platform_test

import (
	"os"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestDelegateJourneyBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_JOURNEY_E2E") != "1" {
		t.Skip("设置 AW_RUN_JOURNEY_E2E=1 运行委派联动检查")
	}
	f := collaborationSetupWithWait(t, false, "", time.Minute)
	owner := f.next(t)
	defer close(owner.release)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for i := 0; i < 2; i++ {
			select {
			case <-stop:
				return
			case run := <-f.running:
				if run.identity.MemberID != f.child.ID {
					t.Error("委派给了非预期成员")
					close(run.release)
					return
				}
				if i == 0 {
					run.outcome <- domain.RunFailed
					continue
				}
				defer close(run.release)
				items, err := f.s.Delegations(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
				if err != nil || len(items.Items) != 2 {
					t.Errorf("读取委派失败 %v", err)
					return
				}
				input := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "retry-report"}, TaskID: f.task.ID, DelegationID: items.Items[0].ID, HandbackInput: domain.HandbackInput{Report: "重试后全部通过"}}
				_, err = f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolHandbackWork, Input: input, PayloadSHA256: key("retry-report").PayloadSHA256})
				if err != nil {
					t.Errorf("回报失败 %v", err)
				}
			}
		}
	}()
	runChatBrowser(t, f.s, os.Getenv("AW_JOURNEY_EVIDENCE"), "delegate-journey")
}
