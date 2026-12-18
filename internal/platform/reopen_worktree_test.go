package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestCompletedTreeResume(t *testing.T) {
	for _, mode := range []string{"pending", "merged", "discarded", "unavailable", "moved", "tampered", "cleared", "conflict", "branch", "branch_conflict", "branch_tampered"} {
		t.Run(mode, func(t *testing.T) {
			f := newAnswerWorkspace(t, false)
			first := f.next(t)
			file := filepath.Join(first.request.CWD, "first")
			if err := os.WriteFile(file, []byte("first result"), 0600); err != nil {
				t.Fatal(err)
			}
			f.complete(t, first)
			reopenFixture(t, &f.fixture)
			status, err := f.s.Task(f.ctx, f.scope, f.task.ID)
			if err != nil || status.Status != domain.TaskCompleted || status.CompletedAttemptID != first.identity.AttemptID {
				t.Fatal(err, status.Status)
			}
			review, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, first.identity.AttemptID, domain.WorktreeReviewQuery{})
			if err != nil || len(review.Files) != 1 {
				t.Fatal(err)
			}
			t.Logf("重启后任务状态 %s，原工作树未合回，文件 %q", status.Status, review.Files[0].Path)
			author := domain.WorktreeAuthor{Name: "Test", Email: "test@example.invalid"}
			var blocked []string
			if mode == "branch" || mode == "branch_conflict" || mode == "branch_tampered" {
				f.git(t, "checkout", "-qb", "topic/continuation")
				blocked = []string{"分支", review.Branch, "topic", "continuation"}
			}
			switch mode {
			case "merged":
				if _, err := f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, first.identity.AttemptID, domain.WorktreeApplyInput{Revision: review.Revision, Author: author}, key("merge")); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(f.root, "first"), []byte("current"), 0600); err != nil {
					t.Fatal(err)
				}
				f.git(t, "add", "first")
				f.git(t, "commit", "-qm", "new baseline")
			case "discarded":
				preview, err := f.s.WorktreeDiscardPreview(f.ctx, f.scope.ProjectID, first.identity.AttemptID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.s.DiscardWorktree(f.ctx, f.scope.ProjectID, first.identity.AttemptID, domain.WorktreeDiscardInput{Revision: preview.Revision, Confirmation: preview.Confirmation}, key("discard")); err != nil {
					t.Fatal(err)
				}
			case "unavailable":
				if _, err := f.s.LeaveMember(f.ctx, f.scope, f.owner.ID, key("leave")); err != nil {
					t.Fatal(err)
				}
			case "conflict", "branch_conflict":
				blocked = append(blocked, "基线", "first")
				if err := os.WriteFile(filepath.Join(f.root, "first"), []byte("conflicting"), 0600); err != nil {
					t.Fatal(err)
				}
				f.git(t, "add", "first")
				f.git(t, "commit", "-qm", "conflict")
			case "moved":
				blocked = []string{"基线"}
				f.git(t, "commit", "--allow-empty", "-qm", "changed")
			case "cleared":
				blocked = []string{"封存"}
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			case "tampered", "branch_tampered":
				blocked = []string{"封存"}
				if err := os.WriteFile(file, []byte("tampered"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			in := domain.WorkInput{Content: "继续追加日期列"}
			input, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, in, key("more"))
			if mode == "unavailable" {
				if err == nil || !strings.Contains(err.Error(), "负责人") {
					t.Fatalf("负责人离开没有说明原因 %v", err)
				}
				task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
				if err != nil || task.AssigneeMemberID != f.owner.ID || task.CompletedAttemptID != first.identity.AttemptID {
					t.Fatal("负责人或已完成记录被更换", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("重启后在原任务续改失败 %v", err)
			}
			again, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, in, key("more"))
			if err != nil || again.ID != input.ID {
				t.Fatalf("重复续改产生额外输入 %v", err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			if len(blocked) > 0 {
				waitForLaunchTest(t, func() bool {
					rows, err := f.s.Attempts(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
					if err != nil {
						return false
					}
					for _, a := range rows.Items {
						if a.ID == first.identity.AttemptID {
							continue
						}
						if a.State != domain.RunStarting && a.State != domain.RunNotStarted {
							t.Fatalf("工作树无法核实时仍启动了执行 %s", a.State)
						}
						if a.State == domain.RunNotStarted {
							run, err := f.s.AgentRun(f.ctx, a.TurnID)
							if err != nil {
								t.Fatal(err)
							}
							for _, want := range blocked {
								if !strings.Contains(run.Reason, want) {
									t.Fatalf("阻塞说明缺少 %q，实际为 %q", want, run.Reason)
								}
							}
							t.Log(run.Reason)
							return true
						}
					}
					return false
				})
				return
			}
			next := f.next(t)
			if next.identity.MemberID != first.identity.MemberID || next.identity.TaskID != f.task.ID || next.request.CWD == first.request.CWD || !strings.Contains(next.request.Prompt, in.Content) {
				t.Fatal("续改没有由原负责人在新工作树承接")
			}
			data, err := os.ReadFile(filepath.Join(next.request.CWD, "first"))
			switch mode {
			case "pending":
				if err != nil || string(data) != "first result" {
					t.Fatal("丢失上轮结果", err)
				}
			case "merged":
				if err != nil || string(data) != "current" {
					t.Fatal("没有基于当前代码", err)
				}
			case "discarded":
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal("丢弃的修改被恢复")
				}
			}
			if err := os.WriteFile(filepath.Join(next.request.CWD, "second"), []byte("second result"), 0600); err != nil {
				t.Fatal(err)
			}
			confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: input.ID}
			if _, err := f.s.CallMemberTool(f.ctx, next.identity, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
				t.Fatal(err)
			}
			f.complete(t, next)
			reopenFixture(t, &f.fixture)
			task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
			if err != nil || task.CompletedAttemptID != next.identity.AttemptID || task.Status != domain.TaskCompleted {
				t.Fatalf("未在原任务再次完成 %s %v", task.Status, err)
			}
			changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{TaskID: f.task.ID})
			if err != nil || len(changes.Items) != 2 || len(changes.Items[0].Files) != 1 || changes.Items[0].Files[0].Path != "second" || changes.Items[1].AttemptID != first.identity.AttemptID {
				t.Fatalf("逐次差异或来源不符 %v", err)
			}
			want := 1
			if mode == "pending" {
				want = 2
			}
			cumulative, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, next.identity.AttemptID, domain.WorktreeReviewQuery{})
			if err != nil || len(cumulative.Files) != want || !cumulative.ApplyAllowed {
				t.Fatalf("累计差异不符 %d %v", len(cumulative.Files), err)
			}
			t.Logf("负责人相同，原任务完成，逐次记录 %d，累计待合回文件 %d", len(changes.Items), len(cumulative.Files))
			if _, err := f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, next.identity.AttemptID, domain.WorktreeApplyInput{Revision: cumulative.Revision, Author: author}, key("merge-next")); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(filepath.Join(f.root, "second")); err != nil || string(data) != "second result" {
				t.Fatal("合回结果不符", err)
			}
		})
	}
}

func TestCompletedCleanTreeResume(t *testing.T) {
	f := newAnswerWorkspace(t, false)
	first := f.next(t)
	f.complete(t, first)
	reopenFixture(t, &f.fixture)
	if err := os.WriteFile(filepath.Join(f.root, "current"), []byte("new baseline"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git(t, "add", "current")
	f.git(t, "commit", "-qm", "update after completion")
	if err := os.WriteFile(filepath.Join(f.root, "current"), []byte("private draft"), 0600); err != nil {
		t.Fatal(err)
	}
	input, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "继续核对日期列"}, key("more"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	next := f.next(t)
	if next.identity.MemberID != first.identity.MemberID || next.request.CWD == first.request.CWD || next.request.CWD == f.root {
		t.Fatal("原负责人未在独立工作树续做")
	}
	if data, err := os.ReadFile(filepath.Join(next.request.CWD, "current")); err != nil || string(data) != "new baseline" {
		t.Fatalf("上轮没有待合回变更，续做未使用当前提交 %q %v", data, err)
	}
	confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: input.ID}
	if _, err := f.s.CallMemberTool(f.ctx, next.identity, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
		t.Fatal(err)
	}
	f.complete(t, next)
	if changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{TaskID: f.task.ID}); err != nil || len(changes.Items) != 0 {
		t.Fatalf("续做不应记录其他提交或用户草稿 %v", err)
	}
}

func TestCompletedTaskRestoresMatchingSession(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "样本整理负责人", domain.Permanent)
	task, _ := delegationPromptChat(t, f, owner, "按序归档白桦样本")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	first := nextRun(t, f.p)
	waitFor(t, func() bool {
		current, err := f.s.Task(f.ctx, f.scope, task.ID)
		return err == nil && current.Status == domain.TaskCompleted
	})
	reopenFixture(t, &f)
	const more = "继续核对登记时间"
	if _, err := f.s.AddWorkInput(f.ctx, f.scope, task.ID, domain.WorkInput{Content: more}, key("resume")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	next := nextRun(t, f.p)
	detail, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var lifecycle []string
	for _, event := range detail.Activity {
		switch event.Kind {
		case "delivery":
			if event.Run == "" || event.Actor != owner.ID {
				t.Fatal("缺少交付执行或负责人")
			}
			lifecycle = append(lifecycle, event.Kind)
		case "created", "completed", "task_reopened":
			lifecycle = append(lifecycle, event.Kind)
		}
	}
	if !strings.HasPrefix(strings.Join(lifecycle, ","), "created,delivery,completed,task_reopened") {
		t.Fatalf("续做时未保留交付历史 %+v", detail.Activity)
	}
	if next.SessionID != first.SessionID || next.NativeSessionID != "native" || !strings.Contains(next.Prompt, more) {
		t.Fatalf("原生会话没有接续原负责人的输入。会话相同 %v，已提供原生标识 %v", next.SessionID == first.SessionID, next.NativeSessionID != "")
	}
}
