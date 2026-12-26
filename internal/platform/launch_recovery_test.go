package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

type interruptedLaunch struct {
	Scope    domain.Scope
	TurnID   domain.ID
	MemberID domain.ID
	Process  domain.ProcessIdentity
}

const launchTestTimeout = 45 * time.Second
const launchStubBoot = "test-launch-boot"
const fallbackLaunchWindow = "after-fallback-start"

type crashLaunchProvider struct {
	*testProvider
	native          *provider.DriverRegistry
	stubBoot        string
	replacementBoot string
}

func (p *crashLaunchProvider) LaunchBootID() (string, error) {
	if p.replacementBoot != "" {
		return p.replacementBoot, nil
	}
	if p.stubBoot != "" {
		return p.stubBoot, nil
	}
	return p.native.LaunchBootID()
}

func (*crashLaunchProvider) GatesLaunch(id string) bool { return id == "test" }

func (p *crashLaunchProvider) Inspect(ctx context.Context, _ string, identity domain.ProcessIdentity) (domain.ProcessState, error) {
	if p.replacementBoot != "" && identity.BootID != p.replacementBoot {
		return domain.ProcessMismatch, nil
	}
	if p.stubBoot != "" {
		err := syscall.Kill(-identity.PGID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return domain.ProcessAbsent, nil
		}
		return domain.ProcessMatching, err
	}
	return p.native.Inspect(ctx, "", identity)
}

type registryWithBootID struct {
	*provider.DriverRegistry
	bootID string
}

func (p registryWithBootID) LaunchBootID() (string, error) { return p.bootID, nil }

func launchRecoveryRegistry(t *testing.T, base *testProvider, registeredID string) *provider.DriverRegistry {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return fixtureRegistry(t, base, provider.AdapterDescriptor{
		ID: registeredID, Path: path, Version: "1.0.0", NoAccount: true, Transport: provider.TransportNonInteractive,
		Args: []string{"-test.run=^$"}, Timeout: 5 * time.Second,
	})
}

func runLaunchGateStub(dir, bin, boot string, bind func(domain.ProviderEvent) error) error {
	root := filepath.Join(dir, "provider")
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(root, "codex-")
	if err != nil {
		return err
	}
	gate, permit, err := os.Pipe()
	if err != nil {
		return err
	}
	defer gate.Close()
	defer permit.Close()
	cmd := exec.Command(os.Args[0], "agent-workspace-provider-launch-gate", "3", bin, bin)
	cmd.Dir = filepath.Join(dir, "files")
	cmd.Env = append(os.Environ(), "TMPDIR="+tmp)
	cmd.ExtraFiles = []*os.File{gate}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	gate.Close()
	id := domain.ProcessIdentity{PID: cmd.Process.Pid, PGID: cmd.Process.Pid, BootID: boot, StartedAt: "fixture-start"}
	err = bind(domain.ProviderEvent{Process: &id})
	if err == nil {
		_, err = permit.Write([]byte{1})
	}
	permit.Close()
	return errors.Join(err, cmd.Wait())
}

func TestProviderLaunchCrashFixture(t *testing.T) {
	dir := os.Getenv("AW_LAUNCH_CRASH_FIXTURE")
	if dir == "" {
		return
	}
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex-home"))
	window := os.Getenv("AW_LAUNCH_CRASH_WINDOW")
	db, err := store.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	p := &testProvider{runs: make(chan domain.RunRequest, 8)}
	pkgRoot := filepath.Join(dir, "node_modules", "@openai", "codex")
	bin := filepath.Join(pkgRoot, "bin", "codex")
	native := testBuiltinRegistry(t, map[string]string{"codex": bin}, filepath.Join(dir, "provider"))
	launcher := &crashLaunchProvider{testProvider: p, native: native, stubBoot: os.Getenv("AW_LAUNCH_CRASH_STUB_BOOT")}
	var adapter domain.Provider = launcher
	if window == fallbackLaunchWindow {
		adapter = launchRecoveryRegistry(t, p, "offline-fixture")
	}
	s, err := platform.New(platform.Config{MessageRouter: testMessageRouter(fixtureDiscussion), DataDir: filepath.Join(dir, "data")}, db, adapter)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root := filepath.Join(dir, "files")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("AW_LAUNCH_CRASH_WORKTREE") == "1" {
		for _, args := range [][]string{
			{"init", "-q"},
			{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base", "--allow-empty"},
		} {
			command := exec.Command("git", args...)
			command.Dir = root
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("prepare worktree crash fixture: %v %s", err, output)
			}
		}
	}
	pr, err := s.CreateProject(ctx, domain.ProjectInput{Name: "启动恢复", RootPath: root}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := s.CreateChannel(ctx, pr.ID, domain.ChannelInput{Name: "恢复测试"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: pr.ID, ChannelID: ch.ID}
	f := fixture{ctx: ctx, s: s, db: db, p: p, scope: scope}
	member := f.member(t, "执行成员", domain.Permanent)
	f.startCodingTask(t, member)
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	const manifest = `{"name":"@openai/codex","version":"0.172.0","bin":"bin/codex"}`
	if err := os.WriteFile(filepath.Join(pkgRoot, "package.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n: > codex.started\nexec /bin/sleep 120\n"), 0700); err != nil {
		t.Fatal(err)
	}
	block := func(identity domain.ProcessIdentity) error {
		marker := interruptedLaunch{Scope: scope, MemberID: member.ID, Process: identity}
		err := db.View(ctx, func(r domain.Reader) error {
			turns, err := r.ActiveTurns()
			if err != nil {
				return err
			}
			if len(turns) != 1 {
				return fmt.Errorf("expected one active turn, got %d", len(turns))
			}
			marker.TurnID = turns[0].ID
			claims, err := r.Claims(marker.TurnID)
			if err != nil {
				return err
			}
			if len(claims) != 1 {
				return fmt.Errorf("expected write claim before provider, got %d", len(claims))
			}
			return nil
		})
		if err != nil {
			panic(err)
		}
		if os.Getenv("AW_LAUNCH_CRASH_CANCEL") == "1" {
			run, err := s.AgentRun(ctx, marker.TurnID)
			if err != nil || run.Attempt == nil {
				panic(fmt.Sprintf("missing attempt before cancel: %v", err))
			}
			if _, err := s.CancelAttempt(ctx, scope.ProjectID, run.Attempt.ID, key("cancel before launch")); err != nil {
				panic(err)
			}
		}
		data, err := json.Marshal(marker)
		if err != nil {
			panic(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "window"), data, 0600); err != nil {
			panic(err)
		}
		<-ctx.Done()
		return ctx.Err()
	}
	p.run = func(ctx context.Context, req domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		var writing bool
		if err := db.View(ctx, func(r domain.Reader) error {
			turns, err := r.ActiveTurns()
			if err != nil {
				return err
			}
			for _, turn := range turns {
				if turn.SessionID != req.SessionID {
					continue
				}
				claims, err := r.Claims(turn.ID)
				if err != nil {
					return err
				}
				writing = len(claims) > 0
			}
			return nil
		}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if !writing {
			return (&testProvider{runs: make(chan domain.RunRequest, 1)}).Run(ctx, req, events)
		}
		if window == fallbackLaunchWindow {
			if err := os.WriteFile(filepath.Join(dir, "fallback-started"), []byte("started"), 0600); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			return domain.ExecutionReceipt{}, block(domain.ProcessIdentity{})
		}
		if window == "before-provider" {
			return domain.ExecutionReceipt{}, block(domain.ProcessIdentity{})
		}
		bind := func(e domain.ProviderEvent) error {
			if e.Process == nil {
				return events(e)
			}
			if window == "after-identity" {
				if err := events(e); err != nil {
					return err
				}
				return nil
			}
			return block(*e.Process)
		}
		if launcher.stubBoot != "" {
			return domain.ExecutionReceipt{}, runLaunchGateStub(dir, bin, launcher.stubBoot, bind)
		}
		req.ProviderID = "codex"
		return native.Run(ctx, req, bind)
	}
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if window == "after-identity" {
		waitForLaunchTest(t, func() bool { return nativeLaunchMarker(dir) })
		turns, err := s.AgentRuns(ctx, scope, member.ID, domain.PageQuery{})
		if err != nil || len(turns.Items) == 0 {
			t.Fatalf("turns %+v %v", turns, err)
		}
		for _, turn := range turns.Items {
			if turn.Attempt != nil {
				_ = block(turn.Process)
			}
		}
	}
	select {}
}

func nativeLaunchMarker(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "files", "codex.started"))
	return err == nil
}

func TestProviderLaunchCrashRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, window string
		changedBoot  bool
		cancel       bool
		legacy       bool
		worktree     bool
	}{
		{name: "before-provider", window: "before-provider"},
		{name: "worktree-before-provider", window: "before-provider", worktree: true},
		{name: "before-identity", window: "before-identity"},
		{name: "after-identity", window: "after-identity"},
		{name: "cross-boot-before-identity", window: "before-identity", changedBoot: true},
		{name: "cross-boot-cancel-before-identity", window: "before-identity", changedBoot: true, cancel: true},
		{name: "cross-boot-after-identity", window: "after-identity", changedBoot: true},
		{name: "fallback-same-boot", window: fallbackLaunchWindow},
		{name: "fallback-cross-boot", window: fallbackLaunchWindow, changedBoot: true},
		{name: "fallback-cancel-cross-boot", window: fallbackLaunchWindow, changedBoot: true, cancel: true},
		{name: "legacy-fallback-changed-route", window: fallbackLaunchWindow, changedBoot: true, legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			var crash interruptedLaunch
			native := testBuiltinRegistry(t, nil, filepath.Join(dir, "provider"))
			watcher := crashLaunchProvider{native: native}
			if _, err := native.LaunchBootID(); err != nil {
				watcher.stubBoot = launchStubBoot
				t.Log("host boot identity unavailable; using synthetic boot identity with the production launch gate")
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestProviderLaunchCrashFixture$")
			cmd.Env = append(os.Environ(), "AW_LAUNCH_CRASH_FIXTURE="+dir, "AW_LAUNCH_CRASH_WINDOW="+tc.window,
				"AW_LAUNCH_CRASH_STUB_BOOT="+watcher.stubBoot)
			if tc.cancel {
				cmd.Env = append(cmd.Env, "AW_LAUNCH_CRASH_CANCEL=1")
			}
			if tc.worktree {
				cmd.Env = append(cmd.Env, "AW_LAUNCH_CRASH_WORKTREE=1")
			}
			log, err := os.Create(filepath.Join(dir, "child.log"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			cmd.Stdout, cmd.Stderr = log, log
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan struct{})
			var waitErr error
			go func() {
				waitErr = cmd.Wait()
				close(exited)
			}()
			defer func() {
				_ = cmd.Process.Kill()
				<-exited
				if crash.Process.PGID > 1 {
					if state, err := watcher.Inspect(context.Background(), "", crash.Process); err == nil && state == domain.ProcessMatching {
						_ = syscall.Kill(-crash.Process.PGID, syscall.SIGKILL)
					}
				}
			}()
			for deadline := time.Now().Add(launchTestTimeout); time.Now().Before(deadline); {
				data, _ := os.ReadFile(filepath.Join(dir, "window"))
				if json.Unmarshal(data, &crash) == nil && crash.TurnID != "" {
					break
				}
				select {
				case <-exited:
					output, _ := os.ReadFile(log.Name())
					t.Fatalf("launch fixture exited before the boundary: %v\n%s", waitErr, output)
				case <-time.After(15 * time.Millisecond):
				}
			}
			if crash.TurnID == "" {
				output, _ := os.ReadFile(log.Name())
				t.Fatalf("launch boundary not reached: %s", output)
			}
			if tc.window == "before-identity" {
				if crash.Process.PID <= 1 || crash.Process.BootID == "" {
					t.Fatal("fixture did not reach a launch gate with a process identity")
				}
				deadline := time.Now().Add(750 * time.Millisecond)
				for time.Now().Before(deadline) && !nativeLaunchMarker(dir) {
					time.Sleep(10 * time.Millisecond)
				}
			}
			t.Logf("forced exit at %s (changed boot=%v); native executable started=%v", tc.window, tc.changedBoot, nativeLaunchMarker(dir))
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			<-exited
			db, err := store.Open(filepath.Join(dir, "workspace.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			p := &testProvider{runs: make(chan domain.RunRequest, 3)}
			launcher := &crashLaunchProvider{testProvider: p, native: native, stubBoot: watcher.stubBoot}
			if tc.changedBoot {
				launcher.replacementBoot = "simulated-new-host-boot"
			}
			ctx := context.Background()
			var adapter domain.Provider = launcher
			if tc.window == fallbackLaunchWindow {
				registeredID := "offline-fixture"
				if tc.legacy {
					registeredID = "test"
					if err := db.Update(ctx, func(tx domain.Transaction) error {
						turn, err := tx.Turn(crash.TurnID)
						if err != nil {
							return err
						}
						turn.Process.BootID = "legacy-host-boot"
						return tx.UpdateTurn(turn, turn.ClaimToken)
					}); err != nil {
						t.Fatal(err)
					}
				}
				registry := launchRecoveryRegistry(t, p, registeredID)
				adapter = registry
				if tc.changedBoot {
					adapter = registryWithBootID{DriverRegistry: registry, bootID: launcher.replacementBoot}
				}
			}
			s, err := platform.New(platform.Config{MessageRouter: testMessageRouter(fixtureDiscussion), DataDir: filepath.Join(dir, "data")}, db, adapter)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			stored, err := s.AgentRun(ctx, crash.TurnID)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("restart input persisted state=%s process found=%v ledger boot found=%v receipt found=%v",
				stored.State, stored.Process.PID > 1, stored.Process.BootID != "", stored.Receipt != nil)
			if tc.window == "after-identity" {
				if stored.Process != crash.Process || !nativeLaunchMarker(dir) {
					t.Fatal("fixture did not persist the launched process identity")
				}
			} else if tc.window == fallbackLaunchWindow {
				effect, err := os.ReadFile(filepath.Join(dir, "fallback-started"))
				if err != nil || string(effect) != "started" || stored.Process.PID != 0 || stored.AcceptedAt != nil || stored.Receipt != nil {
					t.Fatalf("fallback start was not interrupted before its identity callback: %v", err)
				}
			} else if stored.Process.BootID == "" || stored.Process != (domain.ProcessIdentity{BootID: stored.Process.BootID}) ||
				stored.Receipt != nil || stored.AcceptedAt != nil || nativeLaunchMarker(dir) {
				t.Fatal("fixture did not stop before process identity, acceptance and receipt")
			}
			if tc.cancel && stored.State != domain.RunCancelRequested {
				t.Fatal("fixture did not persist the cancellation request")
			}
			if err := s.Start(ctx); err != nil {
				t.Fatal(err)
			}
			first, err := s.AgentRun(ctx, crash.TurnID)
			if err != nil {
				t.Fatal(err)
			}
			if first.State == domain.RunUnknown {
				frames := s.Events().(domain.LiveActivityBus).LiveActivityFrames(first.Scope, nil)
				if len(frames) != 1 || frames[0].TurnID != first.ID || frames[0].State != domain.RunUnknown ||
					!frames[0].Closed || frames[0].Text != "" {
					t.Fatalf("restart lost the pending reconciliation status: %+v", frames)
				}
			}
			if tc.window == fallbackLaunchWindow {
				assertFallbackLaunchFrozen(t, db, first, stored)
				if _, err := s.StartAttempt(ctx, first.Scope, first.Attempt.TaskID, domain.AttemptInput{}, key("retry unknown work")); !errors.Is(err, domain.Conflict) {
					t.Fatalf("starting a replacement attempt for unknown work returned %v, want conflict", err)
				}
				return
			}
			if tc.window != "after-identity" {
				want := domain.RunNotStarted
				if tc.cancel {
					want = domain.RunAbortedAfterCrash
				}
				if first.State != want || nativeLaunchMarker(dir) {
					t.Fatalf("original status=%s, want %s; native executable started=%v", first.State, want, nativeLaunchMarker(dir))
				}
				if err := db.View(ctx, func(r domain.Reader) error {
					claims, err := r.Claims(first.ID)
					if err == nil && len(claims) != 0 {
						return fmt.Errorf("unstarted run still holds its directory claim")
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if tc.cancel {
					if first.Attempt == nil || first.Attempt.State != domain.RunAbortedAfterCrash {
						t.Fatal("cancelled attempt was not aborted")
					}
					if raw, err := json.Marshal(first); err != nil {
						t.Fatal(err)
					} else if strings.Contains(string(raw), `"reconciliation"`) {
						t.Fatalf("unstarted cancelled run must not expose reconciliation evidence: %s", raw)
					}
					if err := db.View(ctx, func(r domain.Reader) error {
						w, err := r.Wakeup(first.WakeupID)
						if err == nil && w.State != domain.WakeupSuppressed {
							return fmt.Errorf("cancelled wakeup state=%s", w.State)
						}
						return err
					}); err != nil {
						t.Fatal(err)
					}
					t.Log("cancelled launch aborted and wakeup suppressed; old claim released")
					return
				}
				replayed := assertRecoveredProviderRun(t, s, crash)
				if replayed.DeliveryID != stored.DeliveryID {
					t.Fatal("restart created a new delivery instead of replaying the original")
				}
				if tc.worktree {
					if first.Attempt == nil || first.Attempt.Worktree == nil || replayed.Attempt == nil || replayed.Attempt.Worktree == nil ||
						first.Attempt.ID == replayed.Attempt.ID || first.Attempt.Worktree.Path == replayed.Attempt.Worktree.Path ||
						first.Attempt.Worktree.BaseCommit != replayed.Attempt.Worktree.BaseCommit {
						t.Fatalf("unstarted worktree was not preserved and replayed from its pinned base: %+v %+v", first.Attempt, replayed.Attempt)
					}
					if _, err := s.ReleaseWorktree(ctx, first.Scope.ProjectID, first.Attempt.ID, key("release unstarted worktree")); err != nil {
						t.Fatal(err)
					}
				}
				t.Log("unstarted launch closed; original delivery received a new successful receipt")
				return
			}
			if first.State != domain.RunUnknown || first.Process != stored.Process || first.Attempt == nil {
				t.Fatalf("restart lost genuine process evidence: state=%s, process=%+v", first.State, first.Process)
			}
			if err := db.View(ctx, func(r domain.Reader) error {
				claims, err := r.Claims(crash.TurnID)
				if err == nil && len(claims) != 1 {
					return fmt.Errorf("unknown run lost its directory claim")
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			m := key("one reconciliation")
			if tc.changedBoot {
				in := domain.ReconcileInput{Process: first.Process, Mode: domain.ReconcileNoWriteOps}
				if _, err := s.ReconcileAttempt(ctx, crash.Scope.ProjectID, first.Attempt.ID, in, m); !errors.Is(err, domain.PreconditionFailed) {
					t.Fatalf("changed boot reconciliation with a mismatched boot identity: %v", err)
				}
				t.Log("identity-bearing launch remains unknown with its claim; mismatched boot rejected")
				return
			}
			in := domain.ReconcileInput{Process: crash.Process, Mode: domain.ReconcileNoWriteOps}
			if _, err := s.ReconcileAttempt(ctx, crash.Scope.ProjectID, first.Attempt.ID, in, m); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("live provider reconciliation: %v", err)
			}
			if err := syscall.Kill(-crash.Process.PGID, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			waitForLaunchTest(t, func() bool {
				state, err := launcher.Inspect(ctx, "", crash.Process)
				return err == nil && state == domain.ProcessAbsent
			})
			result, err := s.ReconcileAttempt(ctx, crash.Scope.ProjectID, first.Attempt.ID, in, m)
			if err != nil || result.AuditID == "" || result.Attempt.State != domain.RunFailedReconciled {
				t.Fatalf("proved reconciliation: %+v %v", result, err)
			}
			reconciledRun, err := s.AgentRun(ctx, crash.TurnID)
			if err != nil {
				t.Fatal(err)
			}
			var decoded struct {
				Reconciliation *struct {
					AuditID domain.ID              `json:"audit_id"`
					Mode    domain.ReconcileMode   `json:"mode"`
					Process domain.ProcessIdentity `json:"process"`
				} `json:"reconciliation"`
			}
			raw, err := json.Marshal(reconciledRun)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.Reconciliation == nil || decoded.Reconciliation.AuditID != result.AuditID ||
				decoded.Reconciliation.Mode != domain.ReconcileNoWriteOps || decoded.Reconciliation.Process != crash.Process {
				t.Fatalf("reconciled run missing reconciliation audit evidence: %s", raw)
			}
			repeated, err := s.ReconcileAttempt(ctx, crash.Scope.ProjectID, first.Attempt.ID, in, m)
			if err != nil || repeated.AuditID != result.AuditID {
				t.Fatalf("repeated reconciliation: %+v %v", repeated, err)
			}
			crash.Process = domain.ProcessIdentity{}
			if _, err := s.StartAttempt(ctx, first.Scope, first.Attempt.TaskID, domain.AttemptInput{}, key("resume original work")); err != nil {
				t.Fatal(err)
			}
			assertRecoveredProviderRun(t, s, crash)
		})
	}
}

func assertFallbackLaunchFrozen(t *testing.T, db *store.Store, after, before domain.AgentRun) {
	t.Helper()
	var claims []domain.ResourceClaim
	var wake domain.Wakeup
	if err := db.View(t.Context(), func(r domain.Reader) error {
		var err error
		claims, err = r.Claims(after.ID)
		if err != nil {
			return err
		}
		wake, err = r.Wakeup(after.WakeupID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("recovered fallback status=%s wakeup=%s claims=%d", after.State, wake.State, len(claims))
	if after.State != domain.RunUnknown || after.Attempt == nil || after.Attempt.State != domain.RunUnknown ||
		wake.State != domain.WakeupClaimed || len(claims) != 1 {
		t.Fatalf("fallback work started before its process receipt: status=%s wakeup=%s claims=%d; want unknown, claimed and 1",
			after.State, wake.State, len(claims))
	}
	if after.Process != before.Process || before.Attempt == nil ||
		(after.Attempt.CancelRequestedAt == nil) != (before.Attempt.CancelRequestedAt == nil) {
		t.Fatal("recovery did not preserve recorded process and cancellation evidence")
	}
}

func assertRecoveredProviderRun(t *testing.T, s *platform.Service, crash interruptedLaunch) domain.AgentRun {
	t.Helper()
	var recovered domain.AgentRun
	waitForLaunchTest(t, func() bool {
		runs, err := s.AgentRuns(context.Background(), crash.Scope, crash.MemberID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range runs.Items {
			if run.ID != crash.TurnID && run.State == domain.RunSucceeded && run.Attempt != nil && run.Receipt != nil && run.Receipt.AcceptedAt != nil {
				recovered = run
				return true
			}
		}
		return false
	})
	return recovered
}

func waitForLaunchTest(t *testing.T, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(launchTestTimeout); time.Now().Before(deadline); {
		if ready() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("launch recovery state not reached")
}
