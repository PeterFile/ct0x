package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func trustSelectedSetup(t *testing.T, f fixture, id domain.ID) {
	t.Helper()
	p, err := f.s.RepositorySetup(f.ctx, f.scope.ProjectID, id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.TrustRepositorySetup(f.ctx, f.scope.ProjectID, id, domain.RepositorySetupConfirmation{
		Confirm: true, PreviewID: p.PreviewID, ExpiresAt: p.ExpiresAt,
	}, key("trust-"+string(id)+"-"+p.SHA256))
	if err != nil {
		t.Fatal(err)
	}
}

func selectedSetupTask(t *testing.T, scripts ...string) (*answerWorkspace, []answerWorkspace) {
	t.Helper()
	requireRepositorySandbox(t)
	var repos []answerWorkspace
	for i, script := range scripts {
		repo := repositoryFixture(t, directProjectRoot(t), script)
		writeProjectFile(t, repo.root, ".gitignore", ".env\n")
		writeProjectFile(t, repo.root, ".env.example", fmt.Sprint(i))
		repo.git(t, "add", ".gitignore", ".env.example")
		repo.git(t, "commit", "-qm", "inputs")
		repos = append(repos, repo)
	}
	f := &repos[0]
	f.fixture = newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), f.root)
	f.executor = &simulatedRepositoryProvider{testProvider: f.p, receipt: domain.BoundaryEnforced, holdLaunch: make(chan chan struct{}, 1)}
	reopenFixture(t, &f.fixture)
	f.owner = f.member(t, "负责人", domain.Permanent)
	ids := []domain.ID{f.scope.ProjectID}
	for i, repo := range repos[1:] {
		extra, err := f.s.AddProjectRepository(f.ctx, f.scope.ProjectID, domain.ProjectRepositoryInput{Name: fmt.Sprintf("附仓%d", i+1), RootPath: repo.root}, key(fmt.Sprintf("bind%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, extra.ID)
	}
	for i, id := range ids {
		if scripts[i] != "" {
			trustSelectedSetup(t, f.fixture, id)
		}
	}
	var err error
	f.task, err = f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核对选仓初始化", Kind: domain.CodingTask,
		AssigneeMemberID: f.owner.ID, RepositoryIDs: ids}, key("task"))
	if err != nil {
		t.Fatal(err)
	}
	return f, repos
}

func readSetupAttempt(t *testing.T, f fixture, id domain.ID) domain.Attempt {
	t.Helper()
	var a domain.Attempt
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		var err error
		a, err = r.Attempt(f.scope.ProjectID, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return a
}

func checkSelectedSetupAudit(t *testing.T, f fixture, a domain.Attempt, last string) {
	t.Helper()
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		events, err := r.RepositorySetupEvents(f.scope, a.TurnID)
		if err != nil {
			return err
		}
		if len(events) != 2*len(a.RepositoryWorktrees) || len(events) == 0 {
			return fmt.Errorf("每棵已授权工作树应有一对回执，收到 %d 条", len(events))
		}
		for i, tree := range a.RepositoryWorktrees {
			start, end := events[2*i], events[2*i+1]
			want := "setup_succeeded"
			if i == len(a.RepositoryWorktrees)-1 {
				want = last
			}
			var record map[string]any
			if start.Type != "setup_started" || end.Type != want || string(start.Payload) != string(end.Payload) ||
				json.Unmarshal(start.Payload, &record) != nil || record["tree_id"] != string(tree.ID) ||
				record["repository_id"] != string(tree.RepositoryID) || record["commit"] != tree.Worktree.BaseCommit {
				return fmt.Errorf("第 %d 棵工作树的初始化回执与仓库或基线不符", i+1)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

const selectedSetup = "cat .env.example >> .env\n"

func TestSelectedSetupGrant(t *testing.T) {
	for _, mode := range []string{"stale", "untrusted", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			first := selectedSetup
			if mode == "untrusted" {
				first = ""
			}
			f, repos := selectedSetupTask(t, first, selectedSetup)
			project, second := f.scope.ProjectID, f.task.RepositoryIDs[1]
			switch mode {
			case "stale":
				writeProjectFile(t, repos[1].root, domain.DefaultRepositorySetupPath, "printf changed > .env\n")
				repos[1].git(t, "commit", "-qam", "setup changed")
			case "untrusted":
				if err := os.Mkdir(filepath.Join(repos[0].root, ".agent-workspace"), 0700); err != nil {
					t.Fatal(err)
				}
				writeProjectFile(t, repos[0].root, domain.DefaultRepositorySetupPath, "exit 1\n")
				repos[0].git(t, "add", ".")
				repos[0].git(t, "commit", "-qm", "not approved")
			case "revoked":
				if _, err := f.s.RevokeRepositorySetup(f.ctx, project, project, key("revoke first")); err != nil {
					t.Fatal(err)
				}
			}
			startAnswerWorkspace(t, f)
			var blocked domain.Attempt
			if mode == "stale" {
				id := setupResumeAttempt(t, f.fixture, domain.Attempt{TaskID: f.task.ID})
				turn := failedSetupTurn(t, f.fixture, id)
				blocked = readSetupAttempt(t, f.fixture, id)
				if len(blocked.RepositoryWorktrees) != 2 || !strings.Contains(turn.Reason, "重新预览") || turn.AcceptedAt != nil {
					t.Fatalf("过期的附仓授权未阻止任务 %s", turn.Reason)
				}
				if _, err := os.Stat(filepath.Join(blocked.RepositoryWorktrees[1].Worktree.Path, ".env")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("未获重新授权就运行了附仓脚本")
				}
				trustSelectedSetup(t, f.fixture, second)
				if _, err := f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{}, key("retry")); err != nil {
					t.Fatal(err)
				}
			}
			run := f.next(t)
			trees := selectedTrees(t, f, run)
			if len(trees) != 2 || trees[0].ID != run.identity.AttemptID || trees[1].RepositoryID != second {
				t.Fatal("选仓清单发生变化")
			}
			if mode == "stale" {
				if trees[0].ID == blocked.ID || trees[1].ID == blocked.RepositoryWorktrees[1].ID ||
					projectFileText(t, trees[0].Worktree.Path, ".env") != "0" || projectFileText(t, trees[1].Worktree.Path, ".env") != "changed" {
					t.Fatal("重新信任后复用了失败目录或执行了错误的脚本")
				}
				checkSelectedSetupAudit(t, f.fixture, readSetupAttempt(t, f.fixture, run.identity.AttemptID), "setup_succeeded")
			} else if _, err := os.Stat(filepath.Join(trees[0].Worktree.Path, ".env")); !errors.Is(err, os.ErrNotExist) ||
				projectFileText(t, trees[1].Worktree.Path, ".env") != "1" {
				t.Fatal("未授权仓与已授权仓的处理相互影响")
			}
			f.complete(t, run)
		})
	}
}

func TestSelectedSetupSwitchRestart(t *testing.T) {
	f, _ := selectedSetupTask(t, selectedSetup, selectedSetup)
	startAnswerWorkspace(t, f)
	checkSelectedSwitchRestart(t, f)
	page, err := f.s.Attempts(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("切换和重试次数不符 %v", err)
	}
	for _, a := range page.Items {
		checkSelectedSetupAudit(t, f.fixture, a, "setup_succeeded")
		for i, tree := range a.RepositoryWorktrees {
			if projectFileText(t, tree.Worktree.Path, ".env") != fmt.Sprint(i) {
				t.Fatal("切换时遗漏或重复了初始化")
			}
		}
	}
}

type betweenSetupStore struct {
	domain.Store
	repository     domain.ID
	ready, proceed chan struct{}
	used           atomic.Bool
}

type betweenSetupReader struct {
	domain.Reader
	target domain.ID
	seen   bool
}

func (r *betweenSetupReader) ProjectRepository(project, id domain.ID) (domain.ProjectRepository, error) {
	r.seen = r.seen || id == r.target
	return r.Reader.ProjectRepository(project, id)
}

func (s *betweenSetupStore) View(ctx context.Context, fn func(domain.Reader) error) error {
	probe := &betweenSetupReader{target: s.repository}
	err := s.Store.View(ctx, func(r domain.Reader) error {
		probe.Reader = r
		return fn(probe)
	})
	if err == nil && probe.seen && s.used.CompareAndSwap(false, true) {
		close(s.ready)
		select {
		case <-s.proceed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

func TestSelectedSetupPauseResume(t *testing.T) {
	const slow = "printf partial > partial\nsleep 60\n"
	for _, mode := range []string{"first", "between", "third", "unknown", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			scripts := []string{slow, selectedSetup}
			index := 0
			if mode == "third" {
				scripts, index = []string{selectedSetup, selectedSetup, slow}, 2
			}
			if mode == "between" {
				scripts[0] = selectedSetup
			}
			f, _ := selectedSetupTask(t, scripts...)
			var barrier *betweenSetupStore
			if mode == "between" || mode == "third" {
				ids := f.task.RepositoryIDs
				barrier = &betweenSetupStore{Store: f.db, repository: ids[len(ids)-1], ready: make(chan struct{}), proceed: make(chan struct{})}
				if err := f.s.Close(); err != nil {
					t.Fatal(err)
				}
				s, err := platform.New(f.serviceConfig, barrier, f.executor)
				if err != nil {
					t.Fatal(err)
				}
				f.s = s
				defer s.Close()
			}
			startAnswerWorkspace(t, f)
			if barrier != nil {
				select {
				case <-barrier.ready:
					if mode == "third" {
						close(barrier.proceed)
					}
				case <-time.After(f.wait):
					t.Fatal("未到达最后一个仓库初始化前的检查")
				}
			}
			id := setupResumeAttempt(t, f.fixture, domain.Attempt{TaskID: f.task.ID})
			if mode != "between" {
				waitFor(t, func() bool {
					a := readSetupAttempt(t, f.fixture, id)
					if len(a.RepositoryWorktrees) != index+1 {
						return false
					}
					b, err := os.ReadFile(filepath.Join(a.RepositoryWorktrees[index].Worktree.Path, "partial"))
					return err == nil && string(b) == "partial"
				})
			}
			if mode == "cancelled" {
				if _, err := f.s.CancelAttempt(f.ctx, f.scope.ProjectID, id, key("cancel")); err != nil {
					t.Fatal(err)
				}
			} else {
				_, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, true, key("pause"))
				if mode == "between" {
					close(barrier.proceed)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			stopped := failedSetupTurn(t, f.fixture, id)
			old := readSetupAttempt(t, f.fixture, id)
			if len(old.RepositoryWorktrees) != index+1 || stopped.State != domain.RunNotStarted || stopped.AcceptedAt != nil {
				t.Fatal("中断前的登记清单或接收状态不符")
			}
			if mode == "between" {
				checkSelectedSetupAudit(t, f.fixture, old, "setup_succeeded")
			} else {
				checkSelectedSetupAudit(t, f.fixture, old, "setup_failed")
			}
			if mode != "cancelled" {
				waitFor(t, func() bool {
					task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
					return err == nil && task.PauseState == domain.TaskPaused
				})
			}
			if mode == "unknown" {
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
					return tx.InsertAudit(domain.AuditEvent{ID: "unknown", Scope: f.scope, ActorID: domain.Platform, Type: "setup_unknown",
						EntityType: "repository_setup", EntityID: stopped.ID, Payload: []byte("{}"), CreatedAt: stopped.UpdatedAt})
				}); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "between" {
				if _, err := f.s.RevokeRepositorySetup(f.ctx, f.scope.ProjectID, f.task.RepositoryIDs[index], key("revoke")); err != nil {
					t.Fatal(err)
				}
			}
			input, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "按补充说明继续"}, key("input"))
			if err != nil {
				t.Fatal(err)
			}
			if mode != "cancelled" {
				if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, false, key("resume")); err != nil {
					t.Fatal(err)
				}
			}
			next := setupResumeAttempt(t, f.fixture, old)
			if mode == "unknown" || mode == "cancelled" {
				if turn := failedSetupTurn(t, f.fixture, next); !strings.Contains(turn.Reason, "上一轮") {
					t.Fatalf("中止原因不符 %s", turn.Reason)
				}
				return
			}
			run := f.next(t)
			trees := selectedTrees(t, f, run)
			if run.identity.AttemptID != next || len(trees) != len(scripts) || !strings.Contains(run.request.Prompt, input.Content) ||
				!strings.Contains(run.request.Prompt, string(input.SourceMessageID)) || run.identity.MemberID != f.owner.ID {
				t.Fatal("恢复时仓库清单、负责人或补充消息丢失")
			}
			for i, tree := range trees {
				if tree.RepositoryID != f.task.RepositoryIDs[i] || i < len(old.RepositoryWorktrees) && tree.ID == old.RepositoryWorktrees[i].ID {
					t.Fatal("复用了中断的工作树或改变了选仓顺序")
				}
				if _, err := os.Stat(filepath.Join(tree.Worktree.Path, "partial")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("半成品进入新工作树")
				}
				if i == index && mode != "between" {
					if projectFileText(t, old.RepositoryWorktrees[i].Worktree.Path, "partial") != "partial" {
						t.Fatal("原半成品未保留")
					}
				} else if projectFileText(t, tree.Worktree.Path, ".env") != fmt.Sprint(i) {
					t.Fatal("新目录没有执行对应的初始化")
				}
			}
			f.complete(t, run)
		})
	}
}

type gatedSetupProvider struct{ *simulatedRepositoryProvider }

func (*gatedSetupProvider) GatesLaunch(string) bool { return true }

func TestSelectedSetupInterrupted(t *testing.T) {
	f, _ := selectedSetupTask(t, selectedSetup, selectedSetup)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	f.executor = &gatedSetupProvider{f.executor.(*simulatedRepositoryProvider)}
	stopped := make(chan struct{})
	var starts atomic.Int32
	fault := setupFaultStore{f.db, func(domain.Transaction) error {
		if starts.Add(1) == 2 {
			close(stopped)
		}
		return nil
	}}
	s, err := platform.New(f.serviceConfig, interruptedSetupStore{fault, stopped}, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f.s = s
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	id := setupResumeAttempt(t, f.fixture, domain.Attempt{TaskID: f.task.ID})
	waitFor(t, func() bool {
		a := readSetupAttempt(t, f.fixture, id)
		if len(a.RepositoryWorktrees) != 2 {
			return false
		}
		b, err := os.ReadFile(filepath.Join(a.RepositoryWorktrees[1].Worktree.Path, ".env"))
		return err == nil && string(b) == "1"
	})
	reopenFixture(t, &f.fixture)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	a := readSetupAttempt(t, f.fixture, id)
	if a.State != domain.RunUnknown || len(f.p.runs) != 0 || len(a.RepositoryWorktrees) != 2 {
		t.Fatalf("未确认附仓停止就继续执行 %s", a.State)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		claims, err := r.Claims(a.TurnID)
		if err != nil || len(claims) != 2 {
			return errors.New("重启后未保留两仓的执行锁")
		}
		turn, err := r.Turn(a.TurnID)
		if err != nil || turn.Process.PID <= 1 {
			return errors.New("附仓初始化进程身份丢失")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i, tree := range a.RepositoryWorktrees {
		if projectFileText(t, tree.Worktree.Path, ".env") != fmt.Sprint(i) {
			t.Fatal("重启后发生重复初始化")
		}
	}
}

func TestSelectedSetupPublishedContinuation(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	w, repos := selectedSetupTask(t, selectedSetup, selectedSetup)
	startAnswerWorkspace(t, w)
	first := w.next(t)
	original := selectedTrees(t, w, first)
	writeProjectFile(t, first.request.CWD, ".env.example", "published")
	writeProjectFile(t, original[1].Worktree.Path, "draft", "private")
	f, _ := pushTaskRun(t, w, first, false)
	p := openTaskReview(t, w, f)
	next := continueReview(t, w, p, "核对选仓评审")
	trees := selectedTrees(t, w, next)
	if len(trees) != 2 || trees[0].Worktree.BaseCommit != p.Head || p.Head == p.Parent ||
		trees[1].Worktree.BaseCommit != repos[1].git(t, "rev-parse", "HEAD") || trees[1].Worktree.BaseCommit == p.Head ||
		projectFileText(t, trees[0].Worktree.Path, ".env") != "published" ||
		projectFileText(t, trees[1].Worktree.Path, ".env") != "1" || projectFileText(t, trees[1].Worktree.Path, "draft") != "private" {
		t.Fatal("两仓没有分别使用已发布和未推送的续做基线")
	}
	checkSelectedSetupAudit(t, w.fixture, readSetupAttempt(t, w.fixture, next.identity.AttemptID), "setup_succeeded")
	w.complete(t, next)
	f.expectWrites(t, "push create")
}
