package platform_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestSplitChatWork(t *testing.T) {
	for _, phase := range []string{"queued", "active", "missing", "reassign", "unavailable"} {
		t.Run(phase, func(t *testing.T) {
			running := phase != "queued"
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
			backup := f.member(t, "后端成员", domain.Permanent)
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
			if running {
				work = next(owner.ID)
			}
			if phase == "unavailable" {
				invalid := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "absent"}, SourceMessageID: msg.ID, AssigneeMemberID: "absent", Title: "实现账号与共享"}
				if _, err := f.s.CallMemberTool(f.ctx, chat.id, domain.MemberCall{Name: domain.ToolCreateTask, Input: invalid, PayloadSHA256: csvKey("absent").PayloadSHA256}); err == nil {
					t.Fatal("派给不存在的成员")
				}
				chat.finish <- "数据成员不可用"
				work.finish <- "页面完成，缺少账号和共享"
				repair := next(owner.ID)
				if !strings.Contains(repair.request.Prompt, "整体交付尚未确认") || repair.id.TaskID != task.ID {
					t.Fatal("派工失败丢失原任务")
				}
				blocked := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "blocked"}, TaskID: task.ID, HandbackInput: domain.HandbackInput{Outcome: domain.TaskBlocked, Report: "缺少共享权限规则，需要用户决定"}}
				if _, err := f.s.CallMemberTool(f.ctx, repair.id, domain.MemberCall{Name: domain.ToolHandbackWork, Input: blocked, PayloadSHA256: csvKey("blocked").PayloadSHA256}); err != nil {
					t.Fatal(err)
				}
				repair.finish <- "需要用户决定"
				next(admin.ID).finish <- "待确认"
				waitFor(t, func() bool {
					d, err := f.s.Task(f.ctx, f.scope, task.ID)
					return err == nil && d.Status == domain.TaskBlocked && d.CompletedAttemptID == "" && d.Assignment != nil
				})
				return
			}
			for _, key := range []string{"data", "retry"} {
				res := assign(key, "实现账号及共享接口", data.ID)
				if res.Task == nil || res.Task.ID != task.ID || res.Task.AssigneeMemberID != owner.ID || res.Delegation == nil || (running && res.Delegation.Status != "active") || (!running && res.Delegation.Status != "queued") {
					t.Fatalf("%+v", res)
				}
			}
			chat.finish <- "已分工"
			if phase == "queued" {
				work = next(owner.ID)
				work.finish <- "等待接口"
			}
			child := next(data.ID)
			if child.request.CWD == "" || child.request.CWD != work.request.CWD || !child.request.SingleUse ||
				child.request.SessionID == work.request.SessionID || child.request.NativeSessionID != "" {
				t.Fatal("协作成员应共用托管工作区，并使用独立的委派会话")
			}
			if running {
				if err := os.WriteFile(filepath.Join(work.request.CWD, "board.html"), []byte("board"), 0600); err != nil {
					t.Fatal(err)
				}
				if data, err := os.ReadFile(filepath.Join(child.request.CWD, "board.html")); err != nil || string(data) != "board" {
					t.Fatalf("协作成员无法读取负责人写入的文件 %q, %v", data, err)
				}
				work.finish <- "等待接口"
			}
			ds, err := f.s.Delegations(f.ctx, f.scope, task.ID, domain.PageQuery{})
			if err != nil || len(ds.Items) != 1 || ds.Items[0].DelegateMemberID != data.ID || ds.Items[0].Question != "实现账号及共享接口" {
				t.Fatalf("%+v %v", ds, err)
			}
			delegation := ds.Items[0].ID
			if phase == "reassign" {
				child.finish <- "缺少交回"
				retry := next(owner.ID)
				if !strings.Contains(retry.request.Prompt, "实现账号及共享接口") || !strings.Contains(retry.request.Prompt, "缺少正式交回") {
					t.Fatal("补派时缺少原分工或失败原因")
				}
				delegate := domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "replace"}, TaskID: task.ID, DelegationInput: domain.DelegationInput{DelegateMemberID: backup.ID, Question: "接手账号及共享接口"}}
				replacement, err := f.s.CallMemberTool(f.ctx, retry.id, domain.MemberCall{Name: domain.ToolDelegateWork, Input: delegate, PayloadSHA256: csvKey("replace").PayloadSHA256})
				if err != nil {
					t.Fatal(err)
				}
				delegation = replacement.(domain.WorkDelegation).ID
				child = next(backup.ID)
				retry.finish <- "已补派"
			}
			in := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "report"}, TaskID: task.ID, DelegationID: delegation, HandbackInput: domain.HandbackInput{Report: "接口实现和测试结果"}}
			if _, err = f.s.CallMemberTool(f.ctx, child.id, domain.MemberCall{Name: domain.ToolHandbackWork, Input: in, PayloadSHA256: csvKey("report").PayloadSHA256}); err != nil {
				t.Fatal(err)
			}
			child.finish <- "已交回"

			summary := next(owner.ID)
			if summary.id.TaskID != task.ID || summary.id.AttemptID == work.id.AttemptID {
				t.Fatal(summary.id)
			}
			if !strings.Contains(summary.request.Prompt, "接口实现和测试结果") {
				t.Fatal("未收到正式报告")
			}
			if running {
				body, err := os.ReadFile(filepath.Join(summary.request.CWD, "board.html"))
				if err != nil || string(body) != "board" {
					t.Fatal("负责人已有工作丢失", err)
				}
			}
			if phase == "missing" {
				summary.finish <- "执行结束，未交付"
				repair := next(owner.ID)
				if !strings.Contains(repair.request.Prompt, "整体交付尚未确认") {
					t.Fatal("缺少续办依据")
				}
				repair.finish <- "仍未交付"
				waitFor(t, func() bool {
					d, err := f.s.Task(f.ctx, f.scope, task.ID)
					return err == nil && d.Status == domain.TaskBlocked && d.CompletedAttemptID == "" && d.Assignment != nil
				})
				select {
				case <-ready:
					t.Fatal("无限重试")
				case <-time.After(200 * time.Millisecond):
				}
				return
			}
			final := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "done"}, TaskID: task.ID, HandbackInput: domain.HandbackInput{Outcome: domain.TaskCompleted, Report: "双账号共享联调通过"}}
			if _, err := f.s.CallMemberTool(f.ctx, summary.id, domain.MemberCall{Name: domain.ToolHandbackWork, Input: final, PayloadSHA256: csvKey("done").PayloadSHA256}); err != nil {
				t.Fatal(err)
			}
			summary.finish <- "已集成验证"
			review := next(admin.ID)
			result, err := f.s.CallMemberTool(f.ctx, review.id, domain.MemberCall{Name: domain.ToolReadTaskProgress, Input: domain.ToolReadTaskProgressInput{TaskID: task.ID}})
			if err != nil || result.(domain.ToolReadTaskProgressResult).Outcome != domain.TaskCompleted || result.(domain.ToolReadTaskProgressResult).LatestReport != final.Report {
				t.Fatal("管理员未获得整体报告", err)
			}
			review.finish <- "已核对"
			waitFor(t, func() bool {
				d, err := f.s.Task(f.ctx, f.scope, task.ID)
				return err == nil && d.CompletedAttemptID == summary.id.AttemptID
			})
		})
	}
}
