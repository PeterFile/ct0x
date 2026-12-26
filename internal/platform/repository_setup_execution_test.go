package platform_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/workspacefs"
)

func (*testProvider) RunRepositorySetup(ctx context.Context, setup domain.RepositorySetup, authorize domain.RepositorySetupPermit) error {
	registry := provider.NewDriverRegistry()
	defer registry.Close()
	return registry.RunRepositorySetup(ctx, setup, authorize)
}

func requireRepositorySandbox(t *testing.T) {
	t.Helper()
	switch runtime.GOOS {
	case "linux":
		if _, err := os.Stat("/usr/bin/bwrap"); err != nil && os.Getenv("AW_REQUIRE_LINUX_SANDBOX") != "1" {
			t.Skip("需要 bubblewrap")
		}
	case "darwin":
	default:
		t.Skip("当前系统没有初始化沙箱")
	}
}

func newSetupTask(t *testing.T, script string, trust bool) (fixture, answerWorkspace, domain.Attempt) {
	t.Helper()
	root := directProjectRoot(t)
	repo := repositoryFixture(t, root, strings.ReplaceAll(script, "@source@", root))
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo.root)
	id := f.scope.ProjectID
	if trust {
		p, err := f.s.RepositorySetup(f.ctx, id, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.TrustRepositorySetup(f.ctx, id, id, domain.RepositorySetupConfirmation{
			Confirm: true, PreviewID: p.PreviewID, ExpiresAt: p.ExpiresAt,
		}, key("trust")); err != nil {
			t.Fatal(err)
		}
	}
	task, _ := f.startCodingTask(t, f.member(t, "负责人", domain.Permanent))
	a, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("start"))
	if err != nil {
		t.Fatal(err)
	}
	return f, repo, a
}

func TestRepositorySetupExecution(t *testing.T) {
	requireRepositorySandbox(t)
	const setup = `set -eu
if read -r line; then exit 10; fi
mkdir -p generated
touch generated/ok
printf '%s\n' ready >> generated/count
cp generated/count generated/copied
cp .env.example .env
sed 's/^MODE=demo$/MODE=isolated/' .env > generated/replacement
mv generated/replacement .env
grep -q '^MODE=isolated$' .env
cut -d= -f2 .env | tr a-z A-Z > generated/mode
`
	f, repo, a := newSetupTask(t, setup, true)
	if err := os.WriteFile(filepath.Join(repo.root, ".env.example"), []byte("MODE=demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	repo.git(t, "add", ".env.example")
	repo.git(t, "commit", "-qm", "unrelated")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	req := nextSetupRun(t, f, a.ID)
	if req.CWD == repo.root {
		t.Fatal("没有分配独立工作树")
	}
	for _, name := range []string{"count", "copied"} {
		got, err := os.ReadFile(filepath.Join(req.CWD, "generated", name))
		if err != nil || string(got) != "ready\n" {
			t.Fatalf("模型启动前未完成初始化 %s %q %v", name, got, err)
		}
	}
	for name, want := range map[string]string{".env": "MODE=isolated\n", ".env.example": "MODE=demo\n", "generated/mode": "ISOLATED\n"} {
		got, err := os.ReadFile(filepath.Join(req.CWD, name))
		if err != nil || string(got) != want {
			t.Fatalf("初始化配置 %s %q %v", name, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(req.CWD, "generated", "ok")); err != nil {
		t.Fatal(err)
	}
	checkSetupAudit(t, f, a.ID, "setup_succeeded")
	if got := repo.git(t, "status", "--porcelain"); got != "" {
		t.Fatalf("修改了来源仓库 %q", got)
	}
}

func TestRepositorySetupNoGrant(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		f, _, _ := newSetupTask(t, "printf unsafe > marker\n", revoke)
		if revoke {
			if _, err := f.s.RevokeRepositorySetup(f.ctx, f.scope.ProjectID, f.scope.ProjectID, key("revoke")); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		req := nextRun(t, f.p)
		if _, err := os.Stat(filepath.Join(req.CWD, "marker")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("执行了未获授权的脚本 %v", err)
		}
	}
}

func failedSetupTurn(t *testing.T, f fixture, id domain.ID) domain.Turn {
	t.Helper()
	for until := time.Now().Add(15 * time.Second); time.Now().Before(until); {
		var turn domain.Turn
		err := f.db.View(f.ctx, func(r domain.Reader) error {
			a, err := r.Attempt(f.scope.ProjectID, id)
			if err == nil && a.TurnID != "" {
				turn, err = r.Turn(a.TurnID)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(f.p.runs) != 0 {
			t.Fatal("未完成初始化就已启动模型")
		}
		if turn.State == domain.RunNotStarted || turn.State == domain.RunAborted {
			return turn
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("初始化失败后没有收到终态")
	return domain.Turn{}
}

func TestRepositorySetupStaleGrant(t *testing.T) {
	for _, change := range []string{"deleted", "committed", "dirty", "staged"} {
		t.Run(change, func(t *testing.T) {
			f, repo, a := newSetupTask(t, "printf approved > marker\n", true)
			name := domain.DefaultRepositorySetupPath
			if change == "deleted" {
				repo.git(t, "rm", "-q", "--", name)
			} else {
				if err := os.WriteFile(filepath.Join(repo.root, name), []byte("printf changed > marker\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch change {
			case "deleted", "committed":
				repo.git(t, "commit", "-qam", change)
			case "staged":
				repo.git(t, "add", "--", name)
				repo.git(t, "restore", "--source=HEAD", "--worktree", "--", name)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			turn := failedSetupTurn(t, f, a.ID)
			if !strings.Contains(turn.Reason, "重新预览") || !strings.Contains(turn.Reason, "信任") {
				t.Fatalf("缺少修复建议 %s", turn.Reason)
			}
			for _, root := range []string{repo.root, filepath.Join(f.serviceConfig.DataDir, "worktrees", string(a.ID))} {
				if _, err := os.Stat(filepath.Join(root, "marker")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("执行了过期授权的脚本")
				}
			}
		})
	}
}

func TestRepositorySetupSandbox(t *testing.T) {
	requireRepositorySandbox(t)
	t.Setenv("AW_SETUP_HOST_TEST", "host only")
	script := `set -eu
[ "${AW_SETUP_HOST_TEST-missing}" = missing ] || exit 1
[ "$PATH" = /usr/bin:/bin ] || exit 2
printf 'ok' > "$TMPDIR/allowed"
printf 'ok' > "$HOME/allowed"
printf '%s\n%s\n' "$HOME" "$TMPDIR" > temporary
for file in "@source@/private" "@source@/.git/private" "../sibling/private" "via-link" ".git"; do
    if read -r line < "$file"; then exit 3; fi
    if printf 'bad' > "$file"; then exit 4; fi
done
if rm -f .git; then exit 5; fi
if ./unapproved; then exit 6; fi
if /usr/bin/env; then exit 7; fi
if /bin/sh -c 'touch leak'; then exit 8; fi
printf 'ok' > done
`
	f, repo, a := newSetupTask(t, script, true)
	sibling := filepath.Join(f.serviceConfig.DataDir, "worktrees", "sibling")
	if err := os.MkdirAll(sibling, 0700); err != nil {
		t.Fatal(err)
	}
	files := []string{filepath.Join(repo.root, "private"), filepath.Join(repo.root, ".git", "private"), filepath.Join(sibling, "private")}
	for _, path := range files {
		if err := os.WriteFile(path, []byte("original\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(files[0], filepath.Join(repo.root, "via-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.root, "unapproved"), []byte("#!/bin/bash\ntouch leak\n"), 0700); err != nil {
		t.Fatal(err)
	}
	repo.git(t, "add", "via-link", "unapproved")
	repo.git(t, "commit", "-qm", "external inputs")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	req := nextSetupRun(t, f, a.ID)
	for _, path := range files {
		if got, err := os.ReadFile(path); err != nil || string(got) != "original\n" {
			t.Fatalf("工作树以外的文件被改写 %s %v", path, err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(req.CWD, "done")); err != nil || string(got) != "ok" {
		t.Fatalf("工作树内的初始化没有完成 %v", err)
	}
	if _, err := os.Stat(filepath.Join(req.CWD, "leak")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("运行了未授权的程序")
	}
	if got, err := workspacefs.ProjectGitCommon(req.CWD); err != nil || got != filepath.Join(repo.root, ".git") {
		t.Fatalf("工作树指针失效 %v", err)
	}
	tmp, err := os.ReadFile(filepath.Join(req.CWD, "temporary"))
	if err != nil {
		t.Fatal(err)
	}
	paths := strings.Split(strings.TrimSpace(string(tmp)), "\n")
	if len(paths) != 2 || paths[0] == paths[1] {
		t.Fatal("临时目录不独立")
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("未清理临时目录 %v", err)
		}
	}
	checkSetupAudit(t, f, a.ID, "setup_succeeded")
}

func nextSetupRun(t *testing.T, f fixture, id domain.ID) domain.RunRequest {
	t.Helper()
	for until := time.Now().Add(15 * time.Second); time.Now().Before(until); {
		select {
		case req := <-f.p.runs:
			return req
		case <-time.After(20 * time.Millisecond):
		}
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			a, err := r.Attempt(f.scope.ProjectID, id)
			if err != nil || a.TurnID == "" {
				return err
			}
			turn, err := r.Turn(a.TurnID)
			if err == nil && (turn.State == domain.RunNotStarted || turn.State == domain.RunUnknown) {
				return fmt.Errorf("初始化意外停止 %s", turn.Reason)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("未启动模型")
	return domain.RunRequest{}
}

func checkSetupAudit(t *testing.T, f fixture, id domain.ID, terminal string) {
	t.Helper()
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		a, err := r.Attempt(f.scope.ProjectID, id)
		if err != nil {
			return err
		}
		events, err := r.RepositorySetupEvents(f.scope, a.TurnID)
		if err != nil {
			return err
		}
		if len(events) != 2 || events[0].Type != "setup_started" || events[1].Type != terminal {
			return fmt.Errorf("初始化回执不完整，记录数 %d", len(events))
		}
		for _, e := range events {
			if e.ActorID != domain.Platform || !strings.Contains(string(e.Payload), string(id)) || strings.Contains(string(e.Payload), "private-output") {
				return errors.New("初始化回执的范围或脱敏不正确")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRepositorySetupFailure(t *testing.T) {
	requireRepositorySandbox(t)
	f, _, a := newSetupTask(t, "printf private-output\nprintf private-output >&2\nexit 17\n", true)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	turn := failedSetupTurn(t, f, a.ID)
	if strings.Contains(turn.Reason, "private-output") || !strings.Contains(turn.Reason, "脚本执行失败") {
		t.Fatalf("脚本错误处理异常 %s", turn.Reason)
	}
	checkSetupAudit(t, f, a.ID, "setup_failed")
}

func TestRepositorySetupCancellation(t *testing.T) {
	requireRepositorySandbox(t)
	f, _, a := newSetupTask(t, "printf started > started\nsleep 60\nprintf late > late\n", true)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(f.serviceConfig.DataDir, "worktrees", string(a.ID))
	waitFor(t, func() bool {
		_, err := os.Stat(filepath.Join(tree, "started"))
		return err == nil
	})
	if _, err := f.s.CancelAttempt(f.ctx, f.scope.ProjectID, a.ID, key("cancel setup")); err != nil {
		t.Fatal(err)
	}
	turn := failedSetupTurn(t, f, a.ID)
	if !strings.Contains(turn.Reason, "取消") {
		t.Fatalf("取消结果错误 %s", turn.Reason)
	}
	if _, err := os.Stat(filepath.Join(tree, "late")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("取消后仍在执行")
	}
	checkSetupAudit(t, f, a.ID, "setup_failed")
}

func TestRepositorySetupDrainsChildren(t *testing.T) {
	requireRepositorySandbox(t)
	script := `set -m
(sleep 1; printf late > late) </dev/null >/dev/null 2>&1 &
printf '%s\n' "$!" > child
exit 0
`
	f, _, a := newSetupTask(t, script, true)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	req := nextSetupRun(t, f, a.ID)
	raw, err := os.ReadFile(filepath.Join(req.CWD, "child"))
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || child <= 1 {
		t.Fatal("没有创建后台进程")
	}
	if runtime.GOOS == "darwin" && !errors.Is(syscall.Kill(child, 0), syscall.ESRCH) {
		t.Fatal("初始化结束后后台进程仍在运行")
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(req.CWD, "late")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("后台进程在模型启动后仍可写入")
	}
}

func TestRepositorySetupTimeout(t *testing.T) {
	requireRepositorySandbox(t)
	root := repositoryFixture(t, directProjectRoot(t), "")
	parent := filepath.Join(t.TempDir(), "worktrees")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	tree, err := workspacefs.CreateWorktree(t.Context(), root.root, parent, "setup", "")
	if err != nil {
		t.Fatal(err)
	}
	path, identity, _, err := workspacefs.ResolveRoot(tree.Path)
	if err != nil {
		t.Fatal(err)
	}
	spec := domain.RepositorySetup{Worktree: path, RootKey: identity, Source: root.root, Common: filepath.Join(root.root, ".git"), Script: []byte("printf yes > started\nsleep 60\n")}
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	registry := registryWithBootID{DriverRegistry: provider.NewDriverRegistry()}
	defer registry.Close()
	err = registry.RunRepositorySetup(ctx, spec, func(_ domain.ProcessIdentity, permit func() error) error { return permit() })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("超时后未结束 %v", err)
	}
	if _, err := os.Stat(filepath.Join(path, "started")); err != nil {
		t.Fatal("未进入脚本")
	}
}

type setupFaultStore struct {
	domain.Store
	onStart func(domain.Transaction) error
}

type setupFaultTransaction struct {
	domain.Transaction
	onStart func(domain.Transaction) error
}

func (s setupFaultStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error { return fn(setupFaultTransaction{tx, s.onStart}) })
}

func (tx setupFaultTransaction) InsertAudit(event domain.AuditEvent) error {
	if err := tx.Transaction.InsertAudit(event); err != nil {
		return err
	}
	if event.Type == "setup_started" {
		return tx.onStart(tx.Transaction)
	}
	return nil
}

func TestRepositorySetupDispatchRecheck(t *testing.T) {
	requireRepositorySandbox(t)
	for _, change := range []string{"checkout", "source", "revoked", "hardlink", "cancelled"} {
		t.Run(change, func(t *testing.T) {
			f, repo, a := newSetupTask(t, "printf approved > marker\nprintf bad > sample\n", true)
			private := filepath.Join(directProjectRoot(t), "private")
			for _, path := range []string{private, filepath.Join(repo.root, "sample")} {
				if err := os.WriteFile(path, []byte("unchanged"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			repo.git(t, "add", "sample")
			repo.git(t, "commit", "-qm", "sample")
			dir := filepath.Join(f.serviceConfig.DataDir, "worktrees", string(a.ID))
			fault := setupFaultStore{f.db, func(tx domain.Transaction) error {
				switch change {
				case "checkout", "source":
					path := dir
					if change == "source" {
						path = repo.root
					}
					return os.WriteFile(filepath.Join(path, domain.DefaultRepositorySetupPath), []byte("printf modified > marker\n"), 0600)
				case "hardlink":
					name := filepath.Join(dir, "sample")
					if err := os.Remove(name); err != nil {
						return err
					}
					return os.Link(private, name)
				case "revoked":
					current, err := tx.ProjectRepository(f.scope.ProjectID, f.scope.ProjectID)
					if err != nil {
						return err
					}
					current.SetupTrust = ""
					current.Revision++
					return tx.SaveProjectRepository(current)
				case "cancelled":
					attempt, err := tx.Attempt(f.scope.ProjectID, a.ID)
					if err != nil {
						return err
					}
					turn, err := tx.Turn(attempt.TurnID)
					if err != nil {
						return err
					}
					now := time.Now().UTC()
					turn.State, turn.CancelRequestedAt = domain.RunCancelRequested, &now
					return tx.UpdateTurn(turn, turn.ClaimToken)
				}
				return domain.Invalid
			}}
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err := platform.New(f.serviceConfig, fault, f.executor)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			failedSetupTurn(t, f, a.ID)
			if _, err := os.Stat(filepath.Join(dir, "marker")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("初始化放行前未复核")
			}
			if b, err := os.ReadFile(private); err != nil || string(b) != "unchanged" {
				t.Fatal("通过硬链接改写私有文件")
			}
			checkSetupAudit(t, f, a.ID, "setup_failed")
		})
	}
}

type interruptedSetupStore struct {
	setupFaultStore
	stopped <-chan struct{}
}

func (db interruptedSetupStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	select {
	case <-db.stopped:
		return domain.Unavailable
	default:
		return db.setupFaultStore.Update(ctx, fn)
	}
}

func TestRepositorySetupRestart(t *testing.T) {
	requireRepositorySandbox(t)
	f, _, a := newSetupTask(t, "printf started >> marker\n", true)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	f.executor = &crashLaunchProvider{testProvider: f.p, stubBoot: launchStubBoot}
	fault := setupFaultStore{f.db, func(tx domain.Transaction) error {
		close(stopped)
		return nil
	}}
	s, err := platform.New(f.serviceConfig, interruptedSetupStore{fault, stopped}, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(f.serviceConfig.DataDir, "worktrees", string(a.ID), "marker")
	waitFor(t, func() bool {
		got, err := os.ReadFile(marker)
		return err == nil && string(got) == "started"
	})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		current, err := r.Attempt(f.scope.ProjectID, a.ID)
		if err != nil {
			return err
		}
		if current.State != domain.RunUnknown || current.TurnID == "" {
			return fmt.Errorf("重启后重新排队 %s", current.State)
		}
		turn, err := r.Turn(current.TurnID)
		if err != nil {
			return err
		}
		if turn.State != domain.RunUnknown || turn.Process.PID <= 1 {
			return errors.New("遗失初始化进程身份")
		}
		claims, err := r.Claims(turn.ID)
		if err != nil {
			return err
		}
		if len(claims) == 0 {
			return errors.New("提前释放执行锁")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "started" || len(f.p.runs) != 0 {
		t.Fatal("重启后重复初始化或提前启动了模型")
	}
}

func TestRepositorySetupStopsOnCommandError(t *testing.T) {
	requireRepositorySandbox(t)
	for _, command := range []string{"cp missing target", "unsupported-command", "unsupported-command | tr a-z A-Z"} {
		t.Run(command, func(t *testing.T) {
			f, _, a := newSetupTask(t, command+"\nprintf unexpected > late\n", true)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			failedSetupTurn(t, f, a.ID)
			if _, err := os.Stat(filepath.Join(f.serviceConfig.DataDir, "worktrees", string(a.ID), "late")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("后续命令掩盖了初始化错误")
			}
			checkSetupAudit(t, f, a.ID, "setup_failed")
		})
	}
}

func TestRepositorySetupContinuation(t *testing.T) {
	requireRepositorySandbox(t)
	base, f, a := newSetupTask(t, "printf once >> counter\n", true)
	f.fixture, f.task.ID = base, a.TaskID
	startAnswerWorkspace(t, &f)
	first := f.next(t)
	question := f.ask(t, first, "继续吗")
	f.complete(t, first)
	f.answer(t, question)
	next := f.next(t)
	for _, tree := range []string{first.request.CWD, next.request.CWD} {
		if got, err := os.ReadFile(filepath.Join(tree, "counter")); err != nil || string(got) != "once" {
			t.Fatalf("续做重复执行初始化 %q %v", got, err)
		}
	}
	f.complete(t, next)
}

func TestRepositorySetupRejectsExistingTree(t *testing.T) {
	f, repo, a := newSetupTask(t, "printf unexpected > marker\n", true)
	dir := filepath.Join(f.serviceConfig.DataDir, "worktrees")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	tree, err := workspacefs.CreateWorktree(t.Context(), repo.root, dir, a.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	failedSetupTurn(t, f, a.ID)
	if _, err := os.Stat(filepath.Join(tree.Path, "marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("在已有工作树上执行了脚本")
	}
}

func TestRepositorySetupNoGitFallback(t *testing.T) {
	f, repo, a := newSetupTask(t, "printf unexpected > marker\n", true)
	if err := os.Rename(filepath.Join(repo.root, ".git"), filepath.Join(repo.root, "old-git")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	turn := failedSetupTurn(t, f, a.ID)
	if !strings.Contains(turn.Reason, "重新预览") {
		t.Fatalf("仓库丢失时未阻止普通目录执行 %s", turn.Reason)
	}
}

func TestRepositorySetupUnavailableTransport(t *testing.T) {
	f, repo, a := newSetupTask(t, "printf unexpected > marker\n", true)
	f.executor = struct{ domain.Provider }{f.executor}
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	turn := failedSetupTurn(t, f, a.ID)
	if !strings.Contains(turn.Reason, "离线沙箱") {
		t.Fatalf("未说明缺少隔离支持 %s", turn.Reason)
	}
	if _, err := os.Stat(filepath.Join(repo.root, "marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("没有受信任的本地执行器时在原仓库执行了脚本")
	}
}
