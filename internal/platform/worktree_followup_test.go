package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestWorktreeOwnerFollowups(t *testing.T) {
	for _, trigger := range []string{"task_input", "delegation_report"} {
		t.Run(trigger, func(t *testing.T) {
			f := newAnswerWorkspace(t, false)
			first := f.next(t)
			check := func(root, name, want string) {
				t.Helper()
				got, err := os.ReadFile(filepath.Join(root, name))
				if err != nil || string(got) != want {
					t.Fatalf("%s 内容为 %q，期望 %q，错误 %v", name, got, want, err)
				}
			}
			if err := os.WriteFile(filepath.Join(first.request.CWD, "preparation"), []byte("first"), 0600); err != nil {
				t.Fatal(err)
			}
			q := f.ask(t, first, "要附上导出示例吗")
			var input domain.TaskWorkInput
			if trigger == "task_input" {
				var err error
				input, err = f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "补充日期列"}, key("more"))
				if err != nil {
					t.Fatal(err)
				}
			} else {
				peer := f.member(t, "检查样例的成员", domain.Permanent)
				d, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: peer.ID, Question: "检查日期列"}, key("check"))
				if err != nil {
					t.Fatal(err)
				}
				child := f.next(t)
				if child.identity.MemberID != peer.ID || child.request.CWD == first.request.CWD {
					t.Fatal("委派未隔离负责人工作树")
				}
				report := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "report"}, TaskID: f.task.ID, DelegationID: d.ID,
					HandbackInput: domain.HandbackInput{Report: "需要保留日期列"}}
				if _, err := f.s.CallMemberTool(f.ctx, child.identity, domain.MemberCall{Name: domain.ToolHandbackWork, Input: report, PayloadSHA256: key("report").PayloadSHA256}); err != nil {
					t.Fatal(err)
				}
				f.complete(t, child)
			}
			f.complete(t, first)
			next := f.next(t)
			if next.identity.MemberID != first.identity.MemberID || next.request.CWD == first.request.CWD || next.request.CWD == f.root {
				t.Fatal("负责人续办没有使用新的私有工作树")
			}
			check(next.request.CWD, "preparation", "first")
			if input.ID != "" {
				confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: input.ID}
				if _, err := f.s.CallMemberTool(f.ctx, next.identity, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(next.request.CWD, "format"), []byte("csv"), 0600); err != nil {
				t.Fatal(err)
			}
			f.complete(t, next)
			f.answer(t, q)
			last := f.next(t)
			check(last.request.CWD, "preparation", "first")
			check(last.request.CWD, "format", "csv")
			f.complete(t, last)
			changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{TaskID: f.task.ID})
			if err != nil || len(changes.Items) != 2 || changes.Items[0].AttemptID != next.identity.AttemptID ||
				len(changes.Items[0].Files) != 1 || changes.Items[0].Files[0].Path != "format" || changes.Items[1].AttemptID != first.identity.AttemptID {
				t.Fatalf("各轮增量记录错误 %+v %v", changes, err)
			}
			review, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, last.identity.AttemptID, domain.WorktreeReviewQuery{})
			if err != nil || !review.ApplyAllowed || len(review.Files) != 2 || f.git(t, "status", "--porcelain") != "" {
				t.Fatalf("手动合入前的累计预览错误 %+v %v", review, err)
			}
			applied, err := f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, last.identity.AttemptID, domain.WorktreeApplyInput{
				Revision: review.Revision, Author: domain.WorktreeAuthor{Name: "Test", Email: "test@example.invalid"}}, key("apply"))
			if err != nil || !applied.Applied {
				t.Fatalf("合入失败 %v", err)
			}
			check(f.root, "preparation", "first")
			check(f.root, "format", "csv")
		})
	}
}

func TestWorktreeInputBoundary(t *testing.T) {
	for _, kind := range []string{"revision", "tamper", "head"} {
		t.Run(kind, func(t *testing.T) {
			f := newAnswerWorkspace(t, false)
			first := f.next(t)
			file := filepath.Join(first.request.CWD, "pending")
			if err := os.WriteFile(file, []byte("first"), 0600); err != nil {
				t.Fatal(err)
			}
			f.ask(t, first, "还要补什么")
			f.complete(t, first)
			input := domain.WorkInput{Content: "增加日期列"}
			switch kind {
			case "revision":
				input.Constraint = "保留原格式"
				input.DirectoryLimit = domain.WorkDirectoryUnchanged
			case "tamper":
				if err := os.WriteFile(file, []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
			case "head":
				f.git(t, "commit", "--allow-empty", "-qm", "changed")
			}
			if _, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, input, key("extra")); err != nil {
				t.Fatal(err)
			}
			if kind == "revision" {
				next := f.next(t)
				if next.identity.AssignmentID == first.identity.AssignmentID {
					t.Fatal("约束变化后仍沿用原分派")
				}
				if _, err := os.Stat(filepath.Join(next.request.CWD, "pending")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("新分派带入了旧工作树")
				}
				f.complete(t, next)
				return
			}
			waitFor(t, func() bool {
				rows, err := f.s.Attempts(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				for _, a := range rows.Items {
					if a.ID != first.identity.AttemptID && a.State == domain.RunNotStarted {
						return true
					}
				}
				return false
			})
			if len(f.running) != 0 {
				t.Fatal("封存或基线不一致时仍启动了续办")
			}
			if _, err := os.Stat(file); err != nil {
				t.Fatal("原工作树丢失")
			}
		})
	}
}

func TestWorktreeReviewRejectsReplacedProjectRoot(t *testing.T) {
	f := newAnswerWorkspace(t, false)
	run := f.next(t)
	if err := os.WriteFile(filepath.Join(run.request.CWD, "pending.txt"), []byte("pending"), 0600); err != nil {
		t.Fatal(err)
	}
	f.complete(t, run)
	review := func() (domain.WorktreeReview, error) {
		return f.s.WorktreeReview(f.ctx, f.scope.ProjectID, run.identity.AttemptID, domain.WorktreeReviewQuery{})
	}
	before, err := review()
	if err != nil || !before.ApplyAllowed || len(before.Files) != 1 {
		t.Fatalf("原目录无法预览工作树 %+v，%v", before, err)
	}
	move := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	parent := t.TempDir()
	original := filepath.Join(parent, "original")
	move(f.root, original)
	if err := os.Mkdir(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	move(filepath.Join(original, ".git"), filepath.Join(f.root, ".git"))
	if _, err := review(); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("同路径、同仓库的新目录仍可预览 %v", err)
	}
	input := domain.WorktreeApplyInput{Revision: before.Revision, Author: domain.WorktreeAuthor{Name: "Test", Email: "test@example.invalid"}}
	if _, err := f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, run.identity.AttemptID, input, key("apply replaced")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("沿用旧预览向替换后的目录合回 %v", err)
	}
	move(filepath.Join(f.root, ".git"), filepath.Join(original, ".git"))
	move(f.root, filepath.Join(parent, "replacement"))
	move(original, f.root)
	after, err := review()
	if err != nil || !after.ApplyAllowed || after.Revision != before.Revision {
		t.Fatalf("恢复原目录后未找回原差异 %+v，%v", after, err)
	}
}
