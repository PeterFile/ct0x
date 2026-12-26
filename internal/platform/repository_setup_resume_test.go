package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func setupResumeAttempt(t *testing.T, f fixture, previous domain.Attempt) domain.ID {
	t.Helper()
	var id domain.ID
	waitFor(t, func() bool {
		task, err := f.s.Task(f.ctx, f.scope, previous.TaskID)
		id = task.ActiveAttemptID
		return err == nil && id != "" && id != previous.ID
	})
	return id
}

func TestRepositorySetupFreshContinuation(t *testing.T) {
	requireRepositorySandbox(t)
	for _, change := range []string{"ignored", "stale", "mixed"} {
		t.Run(change, func(t *testing.T) {
			script := "cp .env.example .env\n"
			if change == "mixed" {
				script += "[ ! -e generated ]\nprintf setup >> generated\nprintf setup >> tracked\n"
			}
			base, f, a := newSetupTask(t, script, true)
			f.fixture, f.task.ID = base, a.TaskID
			write := func(root, name, data string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			check := func(root, name, want string) {
				t.Helper()
				if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
					t.Fatalf("工作树内容不匹配 %s %v", name, err)
				}
			}
			write(f.root, ".gitignore", ".env\n")
			write(f.root, ".env.example", "isolated")
			write(f.root, "tracked", "original")
			write(f.root, "removed", "original")
			f.git(t, "add", ".")
			f.git(t, "commit", "-qm", "inputs")
			f.startAnswerRuns(t)
			first := f.next(t)
			<-f.p.runs
			old := first.request.CWD
			check(old, ".env", "isolated")
			write(old, ".env", "ignored private change")
			if change == "mixed" {
				write(old, "tracked", "member edits")
				write(old, "generated", "setup and member edits")
				write(old, "additional", "member file")
				write(old, domain.DefaultRepositorySetupPath, "printf changed > unexpected\n")
				if err := os.Remove(filepath.Join(old, "removed")); err != nil {
					t.Fatal(err)
				}
			}
			q := f.ask(t, first, "继续吗")
			f.complete(t, first)
			if change == "stale" {
				write(f.root, domain.DefaultRepositorySetupPath, "printf changed > unexpected\n")
				f.git(t, "commit", "-qam", "changed setup")
			}
			f.answer(t, q)
			id := setupResumeAttempt(t, base, a)
			if change == "stale" {
				turn := failedSetupTurn(t, base, id)
				if !strings.Contains(turn.Reason, "重新预览") {
					t.Fatalf("过期确认未提示 %s", turn.Reason)
				}
				return
			}
			next := f.next(t)
			current := next.request.CWD
			if current == old || current == f.root {
				t.Fatal("续做使用了原工作树")
			}
			check(current, ".env", "isolated")
			check(old, ".env", "ignored private change")
			if change == "mixed" {
				for name, want := range map[string]string{"tracked": "member edits", "generated": "setup and member edits", "additional": "member file", domain.DefaultRepositorySetupPath: "printf changed > unexpected\n"} {
					check(current, name, want)
					check(old, name, want)
				}
				for _, name := range []string{"removed", "unexpected"} {
					if _, err := os.Stat(filepath.Join(current, name)); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("续做意外写入 %s", name)
					}
				}
			}
			checkSetupAudit(t, base, id, "setup_succeeded")
			check(f.root, "tracked", "original")
			check(f.root, "removed", "original")
			f.complete(t, next)
		})
	}
}

func TestRepositorySetupPauseResume(t *testing.T) {
	requireRepositorySandbox(t)
	for _, change := range []string{"revoke", "correct", "unknown", "revoke-input", "unknown-input", "cancel-input"} {
		t.Run(change, func(t *testing.T) {
			f, repo, a := newSetupTask(t, "printf partial > partial\nsleep 60\n", true)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(f.serviceConfig.DataDir, "worktrees", string(a.ID))
			waitFor(t, func() bool {
				_, err := os.Stat(filepath.Join(old, "partial"))
				return err == nil
			})
			paused := change != "cancel-input"
			if paused {
				if _, err := f.s.SetTaskPause(f.ctx, f.scope, a.TaskID, true, key("pause setup")); err != nil {
					t.Fatal(err)
				}
			} else if _, err := f.s.CancelAttempt(f.ctx, f.scope.ProjectID, a.ID, key("cancel setup")); err != nil {
				t.Fatal(err)
			}
			stopped := failedSetupTurn(t, f, a.ID)
			if stopped.State != domain.RunNotStarted || stopped.AcceptedAt != nil {
				t.Fatalf("初始化中断状态 %s", stopped.State)
			}
			checkSetupAudit(t, f, a.ID, "setup_failed")
			if paused {
				waitFor(t, func() bool {
					task, err := f.s.Task(f.ctx, f.scope, a.TaskID)
					return err == nil && task.PauseState == domain.TaskPaused
				})
			}
			project := f.scope.ProjectID
			if change == "correct" {
				if err := os.WriteFile(filepath.Join(repo.root, domain.DefaultRepositorySetupPath), []byte("printf ready > ready\n"), 0600); err != nil {
					t.Fatal(err)
				}
				repo.git(t, "commit", "-qam", "correct")
				p, err := f.s.RepositorySetup(f.ctx, project, project)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.s.TrustRepositorySetup(f.ctx, project, project, domain.RepositorySetupConfirmation{Confirm: true, PreviewID: p.PreviewID, ExpiresAt: p.ExpiresAt}, key("correct setup")); err != nil {
					t.Fatal(err)
				}
			} else if _, err := f.s.RevokeRepositorySetup(f.ctx, project, project, key("revoke paused")); err != nil {
				t.Fatal(err)
			}
			unknown := change == "unknown" || change == "unknown-input"
			if unknown {
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
					return tx.InsertAudit(domain.AuditEvent{ID: "uncertain-setup", Scope: f.scope, ActorID: domain.Platform, Type: "setup_unknown", EntityType: "repository_setup", EntityID: stopped.ID, Payload: []byte("{}"), CreatedAt: stopped.UpdatedAt})
				}); err != nil {
					t.Fatal(err)
				}
			}
			var input domain.TaskWorkInput
			if strings.HasSuffix(change, "-input") {
				var err error
				input, err = f.s.AddWorkInput(f.ctx, f.scope, a.TaskID, domain.WorkInput{Content: "按补充说明继续"}, key("supplement setup"))
				if err != nil || input.Status != "pending" || input.SourceMessageID == "" || input.AssignmentID != a.AssignmentID ||
					input.TaskRevision != a.TaskRevision || input.WorkerMemberID != stopped.MemberID {
					t.Fatalf("补充说明没有绑定原任务和负责人 %v", err)
				}
			}
			if paused {
				if _, err := f.s.SetTaskPause(f.ctx, f.scope, a.TaskID, false, key("resume setup")); err != nil {
					t.Fatal(err)
				}
			}
			id := setupResumeAttempt(t, f, a)
			if unknown || !paused {
				if turn := failedSetupTurn(t, f, id); !strings.Contains(turn.Reason, "上一轮") {
					t.Fatalf("续做未因原执行证据不足停止 %s", turn.Reason)
				}
				return
			}
			req := nextSetupRun(t, f, id)
			if input.ID != "" {
				if !strings.Contains(req.Prompt, input.Content) || !strings.Contains(req.Prompt, string(input.SourceMessageID)) {
					t.Fatal("恢复后没有收到原补充消息")
				}
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					current, err := r.Attempt(project, id)
					if err != nil {
						return err
					}
					turn, err := r.Turn(current.TurnID)
					if err != nil {
						return err
					}
					wake, err := r.Wakeup(turn.WakeupID)
					if err != nil {
						return err
					}
					if wake.Reason != "task_input" || wake.AttemptID != id || wake.MemberID != input.WorkerMemberID {
						return errors.New("恢复没有沿用负责人的 task_input")
					}
					t.Log("暂停期间的补充说明通过 task_input 送达原负责人")
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if req.CWD == old || req.CWD == repo.root {
				t.Fatal("复用了已中断的目录")
			}
			if _, err := os.Stat(filepath.Join(req.CWD, "partial")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("恢复时引入半成品")
			}
			if got, err := os.ReadFile(filepath.Join(old, "partial")); err != nil || string(got) != "partial" {
				t.Fatal("原来的工作树未保留")
			}
			if change == "correct" {
				if got, err := os.ReadFile(filepath.Join(req.CWD, "ready")); err != nil || string(got) != "ready" {
					t.Fatal("没有核对并应用新授权")
				}
			}
		})
	}
}

func TestRepositorySetupExternalTools(t *testing.T) {
	requireRepositorySandbox(t)
	const script = `probe() {
    if "$@"; then code=0; else code=$?; fi
    printf '%s %s\n' "$1" "$code" >> status
}
probe mkdir generated
probe touch example
probe cp example copy
probe sed -n 1p example
probe sleep 0
`
	f, _, a := newSetupTask(t, script, true)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	req := nextSetupRun(t, f, a.ID)
	data, err := os.ReadFile(filepath.Join(req.CWD, "status"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	tools := []string{"mkdir", "touch", "cp", "sed", "sleep"}
	if len(lines) != len(tools) {
		t.Fatal("缺少命令回执")
	}
	for i, tool := range tools {
		if lines[i] != tool+" 0" {
			full := "/usr/bin/" + tool
			canonical, resolveErr := filepath.EvalSymlinks(full)
			t.Errorf("受限命令 %s 执行结果 %q，宿主别名 %t，解析成功 %t", tool, lines[i], canonical != full, resolveErr == nil)
		}
	}
}
