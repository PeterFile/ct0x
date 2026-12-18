package platform_test

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestSplitChatWork(t *testing.T) {
	for _, phase := range []string{"queued", "active"} {
		t.Run(phase, func(t *testing.T) {
			limit := 3
			if phase == "queued" {
				limit = 1
			}
			f := csvFixtureWithLimit(t, "", limit)
			admin := f.member(t, "王五", domain.Permanent)
			owner := f.member(t, "前端成员", domain.Permanent)
			data := f.member(t, "数据工程师", domain.Permanent)
			if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &admin.ID}, csvKey("default")); err != nil {
				t.Fatal(err)
			}
			ready := collectBudgetRuns(f)
			next := func(member domain.ID) rootBudgetRun {
				t.Helper()
				select {
				case r := <-ready:
					if r.id.MemberID != member {
						t.Fatalf("unexpected run %v", r.id)
					}
					return r
				case <-time.After(12 * time.Second):
					t.Fatal("missing run", member)
					return rootBudgetRun{}
				}
			}
			msg := f.message(t, domain.MessageInput{Content: "开发待办列表，带账号和共享数据"}, csvKey("request")).Message
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			chat := next(admin.ID)
			assign := func(key, title string, id domain.ID) domain.MessageResult {
				t.Helper()
				input := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: key}, SourceMessageID: msg.ID, AssigneeMemberID: id, Title: title}
				out, err := f.s.CallMemberTool(f.ctx, chat.id, domain.MemberCall{Name: domain.ToolCreateTask, Input: input, PayloadSHA256: csvKey(key).PayloadSHA256})
				if err != nil {
					t.Fatal(err)
				}
				return out.(domain.MessageResult)
			}
			task := assign("front", "开发页面并集成", owner.ID).Task
			if task == nil {
				t.Fatal("missing task")
			}
			var work rootBudgetRun
			if phase == "active" {
				work = next(owner.ID)
			}
			for _, key := range []string{"data", "retry"} {
				res := assign(key, "实现账号及共享接口", data.ID)
				if res.Task == nil || res.Task.ID != task.ID || res.Task.AssigneeMemberID != owner.ID || res.Delegation == nil || res.Delegation.Status != phase {
					t.Fatalf("%+v", res)
				}
			}
			chat.finish <- "已分工"
			if phase == "queued" {
				work = next(owner.ID)
				work.finish <- "等待接口"
			}
			child := next(data.ID)
			ds, err := f.s.Delegations(f.ctx, f.scope, task.ID, domain.PageQuery{})
			if err != nil || len(ds.Items) != 1 || ds.Items[0].DelegateMemberID != data.ID || ds.Items[0].Question != "实现账号及共享接口" {
				t.Fatalf("%+v %v", ds, err)
			}
			in := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "report"}, TaskID: task.ID, DelegationID: ds.Items[0].ID, HandbackInput: domain.HandbackInput{Report: "接口实现和测试结果"}}
			if _, err = f.s.CallMemberTool(f.ctx, child.id, domain.MemberCall{Name: domain.ToolHandbackWork, Input: in, PayloadSHA256: csvKey("report").PayloadSHA256}); err != nil {
				t.Fatal(err)
			}
			child.finish <- "已交回"
			if phase == "active" {
				work.finish <- "等待接口"
			}
			summary := next(owner.ID)
			if summary.id.TaskID != task.ID || summary.id.AttemptID == work.id.AttemptID {
				t.Fatal(summary.id)
			}
			summary.finish <- "已集成验证"
			waitFor(t, func() bool {
				d, err := f.s.Task(f.ctx, f.scope, task.ID)
				return err == nil && d.CompletedAttemptID == summary.id.AttemptID
			})
		})
	}
}
