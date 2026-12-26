package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type answerWorkspace struct {
	collaborationFixture
	root string
}

func (f answerWorkspace) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", f.root, "-c", "core.hooksPath=/dev/null", "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newAnswerWorkspace(t *testing.T, manual bool) *answerWorkspace {
	t.Helper()
	f := &answerWorkspace{root: t.TempDir()}
	f.git(t, "init", "-q")
	f.git(t, "commit", "--allow-empty", "-qm", "base")
	f.fixture = newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), f.root)
	f.running = make(chan taskRun, 1)
	f.wait = 20 * time.Second
	f.owner = f.member(t, "负责人", domain.Permanent)
	f.task, _ = f.startCodingTask(t, f.owner)
	if manual {
		if _, err := f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{}, key("start")); err != nil {
			t.Fatal(err)
		}
	}
	startAnswerWorkspace(t, f)
	return f
}

func startAnswerWorkspace(t *testing.T, f *answerWorkspace) {
	t.Helper()
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		run := taskRun{request: req, identity: identity, release: make(chan struct{}), outcome: make(chan domain.RunState)}
		select {
		case f.running <- run:
		case <-ctx.Done():
			return receipt, ctx.Err()
		}
		select {
		case <-run.release:
		case receipt.State = <-run.outcome:
		case <-ctx.Done():
			return receipt, ctx.Err()
		}
		end := time.Now().UTC()
		receipt.FinishedAt = &end
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
}

func (f answerWorkspace) ask(t *testing.T, run taskRun, text string) domain.Decision {
	t.Helper()
	in := domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: text}, TaskID: f.task.ID, Question: text}
	d, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolProposeTaskDecision, Input: in, PayloadSHA256: key(text).PayloadSHA256})
	if err != nil {
		t.Fatal(err)
	}
	return d.(domain.Decision)
}

func (f answerWorkspace) answer(t *testing.T, d domain.Decision) {
	t.Helper()
	_, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, Text: "是"}, key("answer-"+string(d.ID)))
	if err != nil {
		t.Fatal(err)
	}
}

func (f answerWorkspace) complete(t *testing.T, run taskRun) {
	t.Helper()
	close(run.release)
	waitFor(t, func() bool {
		got, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
		return err == nil && got.State == domain.RunSucceeded
	})
}

func TestWorktreeAnswerContinuation(t *testing.T) {
	f := newAnswerWorkspace(t, true)
	first := f.next(t)
	write := func(root, name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(root, name, value string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(b) != value {
			t.Fatalf("%s got %q: %v", name, b, err)
		}
	}
	write(f.root, "draft", "user")
	write(first.request.CWD, "preparation", "first")
	q1, q2 := f.ask(t, first, "需要表格吗"), f.ask(t, first, "需要附录吗")
	f.answer(t, q1)
	f.complete(t, first)
	second := f.next(t)
	if first.request.CWD == second.request.CWD || second.request.CWD == f.root {
		t.Fatal("没有分配独立工作树")
	}
	read(second.request.CWD, "preparation", "first")
	if _, err := os.Stat(filepath.Join(second.request.CWD, "draft")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("源目录草稿进入工作树")
	}
	write(second.request.CWD, "format", "csv")
	f.complete(t, second)
	review, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, second.identity.AttemptID, domain.WorktreeReviewQuery{})
	if err != nil || len(review.Files) != 2 {
		t.Fatalf("累计预览 %+v %v", review, err)
	}
	reopenFixture(t, &f.fixture)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.answer(t, q2)
	third := f.next(t)
	read(third.request.CWD, "format", "csv")
	read(third.request.CWD, "preparation", "first")
	q3 := f.ask(t, third, "还原吗")
	f.complete(t, third)
	f.answer(t, q3)
	last := f.next(t)
	for _, file := range []string{"preparation", "format"} {
		if err := os.Remove(filepath.Join(last.request.CWD, file)); err != nil {
			t.Fatal(err)
		}
	}
	f.complete(t, last)
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status != domain.TaskCompleted || task.CompletedAttemptID != last.identity.AttemptID || task.Assignment != nil {
		t.Fatalf("答复续办未按最后一次负责人尝试完成 %v", err)
	}
	changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{TaskID: f.task.ID})
	if err != nil || len(changes.Items) != 3 {
		t.Fatalf("增量记录 %+v %v", changes, err)
	}
	rows := changes.Items
	if rows[0].AttemptID != last.identity.AttemptID || len(rows[0].Files) != 2 || rows[0].Files[0].Deletions != 1 || rows[0].Files[1].Deletions != 1 ||
		rows[1].AttemptID != second.identity.AttemptID || len(rows[1].Files) != 1 || rows[1].Files[0].Path != "format" ||
		rows[2].AttemptID != first.identity.AttemptID || len(rows[2].Files) != 1 || rows[2].Files[0].Path != "preparation" {
		t.Fatalf("本轮差异 %+v", rows)
	}
	review, err = f.s.WorktreeReview(f.ctx, f.scope.ProjectID, last.identity.AttemptID, domain.WorktreeReviewQuery{})
	if err != nil || len(review.Files) != 0 {
		t.Fatalf("还原后仍有累计差异 %+v %v", review, err)
	}
	read(first.request.CWD, "preparation", "first")
	read(f.root, "draft", "user")
	if f.git(t, "status", "--porcelain") != "?? draft" {
		t.Fatal("未经手动确认不应合入")
	}
}

func TestWorktreeAnswerBoundary(t *testing.T) {
	for _, kind := range []string{"tamper", "head", "branch", "missing_native_receipt", "unrelated_attempt", "confirmed", "discard", "applied", "scope"} {
		t.Run(kind, func(t *testing.T) {
			f := newAnswerWorkspace(t, false)
			first := f.next(t)
			file := filepath.Join(first.request.CWD, "pending.txt")
			if err := os.WriteFile(file, []byte("first"), 0600); err != nil {
				t.Fatal(err)
			}
			q := f.ask(t, first, "保留改动吗")
			f.complete(t, first)
			switch kind {
			case "tamper":
				if err := os.WriteFile(file, []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
			case "head":
				f.git(t, "commit", "--allow-empty", "-qm", "changed")
			case "branch":
				f.git(t, "checkout", "-qb", "another")
			case "missing_native_receipt":
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
					return tx.InsertAudit(domain.AuditEvent{ID: "armed", Scope: f.scope, ActorID: domain.Platform,
						Type: "native_worker_armed", EntityType: "turn", EntityID: first.identity.TurnID, Payload: []byte("{}"), CreatedAt: time.Now().UTC()})
				}); err != nil {
					t.Fatal(err)
				}
			case "unrelated_attempt":
				if _, err := f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{}, key("another")); err != nil {
					t.Fatal(err)
				}
				other := f.next(t)
				f.complete(t, other)
			case "confirmed", "applied":
				payload, err := json.Marshal(domain.WorktreeApplication{State: domain.WorktreeApplicationState(kind)})
				if err != nil {
					t.Fatal(err)
				}
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
					return tx.InsertAudit(domain.AuditEvent{ID: "existing", Scope: f.scope, ActorID: domain.LocalUser,
						Type: "worktree_application", EntityType: "worktree", EntityID: first.identity.AttemptID, Payload: payload, CreatedAt: time.Now().UTC()})
				}); err != nil {
					t.Fatal(err)
				}
			case "discard":
				preview, err := f.s.WorktreeDiscardPreview(f.ctx, f.scope.ProjectID, first.identity.AttemptID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.s.DiscardWorktree(f.ctx, f.scope.ProjectID, first.identity.AttemptID, domain.WorktreeDiscardInput{
					Revision: preview.Revision, Confirmation: preview.Confirmation}, key("discard")); err != nil {
					t.Fatal(err)
				}
			case "scope":
				other := f.fixtureChannel(t, "另一个频道", "other")
				if _, err := f.s.AnswerDecision(f.ctx, q.ID, domain.AnswerInput{Version: q.Version, Text: "是", ChatSource: &domain.ChatAnswerSource{Scope: other, MessageID: q.SourceMessageID}}, key("other")); err == nil {
					t.Fatal("跨频道作答")
				}
				return
			}
			f.answer(t, q)
			if kind == "applied" || kind == "discard" {
				next := f.next(t)
				if _, err := os.Stat(filepath.Join(next.request.CWD, "pending.txt")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("重新引入已处理的文件")
				}
				f.complete(t, next)
				return
			}
			waitFor(t, func() bool {
				task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
				if err != nil || task.ActiveAttemptID == "" || task.ActiveAttemptID == first.identity.AttemptID {
					return false
				}
				rows, err := f.s.Attempts(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
				if err != nil {
					return false
				}
				for _, a := range rows.Items {
					if a.ID != task.ActiveAttemptID || a.State != domain.RunNotStarted {
						continue
					}
					run, err := f.s.AgentRun(f.ctx, a.TurnID)
					return err == nil && strings.Contains(run.Reason, "上一轮")
				}
				return false
			})
			if len(f.running) != 0 {
				t.Fatal("未核对封存就启动了运行器")
			}
			if _, err := os.Stat(file); err != nil {
				t.Fatal("原工作树丢失")
			}
		})
	}
}

func TestSubareaPausePreservesSealedChanges(t *testing.T) {
	f := newAnswerWorkspace(t, true)
	first := f.next(t)
	if err := os.WriteFile(filepath.Join(first.request.CWD, "draft"), []byte("part one"), 0600); err != nil {
		t.Fatal(err)
	}
	paused, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, true, key("pause-worktree"))
	if err != nil || paused.PauseState != domain.TaskPauseRequested {
		t.Fatalf("pause: %+v %v", paused, err)
	}
	current, err := f.s.AgentRun(f.ctx, first.identity.TurnID)
	if err != nil || current.State != domain.RunCancelRequested {
		t.Fatalf("missing cancellation: %s %v", current.State, err)
	}
	first.outcome <- domain.RunAborted
	waitFor(t, func() bool {
		task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
		return err == nil && task.PauseState == domain.TaskPaused
	})
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, false, key("resume-worktree")); err != nil {
		t.Fatal(err)
	}
	next := f.next(t)
	content, err := os.ReadFile(filepath.Join(next.request.CWD, "draft"))
	if err != nil || string(content) != "part one" || next.request.CWD == first.request.CWD {
		t.Fatalf("missing sealed progress: %q %v", content, err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "draft")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("暂停的工作不应自动合回项目")
	}
	f.complete(t, next)
}
