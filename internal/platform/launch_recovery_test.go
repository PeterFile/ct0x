package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

type crashLaunchProvider struct {
	*testProvider
	native          *provider.Provider
	replacementBoot string
}

func (p *crashLaunchProvider) LaunchBootID() (string, error) {
	if p.replacementBoot != "" {
		return p.replacementBoot, nil
	}
	return p.native.LaunchBootID()
}

func (p *crashLaunchProvider) Inspect(ctx context.Context, identity domain.ProcessIdentity) (domain.ProcessState, error) {
	return p.native.Inspect(ctx, identity)
}

func TestProviderLaunchCrashFixture(t *testing.T) {
	dir := os.Getenv("AW_LAUNCH_CRASH_FIXTURE")
	if dir == "" {
		return
	}
	window := os.Getenv("AW_LAUNCH_CRASH_WINDOW")
	db, err := store.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	p := &testProvider{runs: make(chan domain.RunRequest, 8)}
	bin := filepath.Join(dir, "codex")
	native := provider.New("", bin, filepath.Join(dir, "provider"))
	launcher := &crashLaunchProvider{testProvider: p, native: native}
	s, err := platform.New(platform.Config{DataDir: filepath.Join(dir, "data")}, db, launcher)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root := filepath.Join(dir, "files")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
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
	f.authorizeWrite(t, member, root)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n: > \"$TMPDIR/native-started\"\nexec /bin/sleep 120\n"), 0700); err != nil {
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
		if window == "before-provider" || window == "changed-boot" {
			return domain.ExecutionReceipt{}, block(domain.ProcessIdentity{})
		}
		req.ProviderID = "codex"
		return native.Run(ctx, req, func(e domain.ProviderEvent) error {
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
		})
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
	matches, _ := filepath.Glob(filepath.Join(dir, "provider", "codex-*", "native-started"))
	return len(matches) != 0
}

func TestProviderLaunchCrashRecovery(t *testing.T) {
	for _, window := range []string{"before-provider", "before-identity", "after-identity", "changed-boot"} {
		t.Run(window, func(t *testing.T) {
			dir := t.TempDir()
			var crash interruptedLaunch
			cmd := exec.Command(os.Args[0], "-test.run=^TestProviderLaunchCrashFixture$")
			cmd.Env = append(os.Environ(), "AW_LAUNCH_CRASH_FIXTURE="+dir, "AW_LAUNCH_CRASH_WINDOW="+window)
			log, err := os.Create(filepath.Join(dir, "child.log"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			cmd.Stdout, cmd.Stderr = log, log
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = cmd.Process.Kill()
				if cmd.ProcessState == nil {
					_ = cmd.Wait()
				}
				if crash.Process.PGID > 1 {
					native := provider.New("", "", filepath.Join(dir, "provider"))
					if state, err := native.Inspect(context.Background(), crash.Process); err == nil && state == domain.ProcessMatching {
						_ = syscall.Kill(-crash.Process.PGID, syscall.SIGKILL)
					}
				}
			}()
			for deadline := time.Now().Add(launchTestTimeout); time.Now().Before(deadline); {
				data, _ := os.ReadFile(filepath.Join(dir, "window"))
				if json.Unmarshal(data, &crash) == nil && crash.TurnID != "" {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			if crash.TurnID == "" {
				output, _ := os.ReadFile(log.Name())
				t.Fatalf("launch boundary not reached: %s", output)
			}
			if window == "before-identity" {
				deadline := time.Now().Add(750 * time.Millisecond)
				for time.Now().Before(deadline) && !nativeLaunchMarker(dir) {
					time.Sleep(10 * time.Millisecond)
				}
			}
			t.Logf("forced exit at %s; native executable started=%v", window, nativeLaunchMarker(dir))
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
			db, err := store.Open(filepath.Join(dir, "workspace.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			p := &testProvider{runs: make(chan domain.RunRequest, 3)}
			native := provider.New("", "", filepath.Join(dir, "provider"))
			launcher := &crashLaunchProvider{testProvider: p, native: native}
			if window == "changed-boot" {
				launcher.replacementBoot = "simulated-new-host-boot"
			}
			s, err := platform.New(platform.Config{DataDir: filepath.Join(dir, "data")}, db, launcher)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx := context.Background()
			stored, err := s.AgentRun(ctx, crash.TurnID)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("restart input persisted state=%s process found=%v ledger boot found=%v", stored.State, stored.Process.PID > 1, stored.Process.BootID != "")
			if window == "after-identity" && stored.Process != crash.Process || window != "after-identity" && stored.Process.PID != 0 {
				t.Fatalf("wrong persisted launch state: %+v", stored.Process)
			}
			if err := s.Start(ctx); err != nil {
				t.Fatal(err)
			}
			first, err := s.AgentRun(ctx, crash.TurnID)
			if err != nil {
				t.Fatal(err)
			}
			if window == "before-provider" || window == "before-identity" {
				if first.State != domain.RunNotStarted || nativeLaunchMarker(dir) {
					t.Fatalf("original status=%s, native executable started=%v, expected a proved unstarted run and safe replay", first.State, nativeLaunchMarker(dir))
				}
				replayed := assertRecoveredProviderRun(t, s, crash)
				if replayed.DeliveryID != stored.DeliveryID {
					t.Fatal("restart created a new delivery instead of replaying the original")
				}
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
			if window == "changed-boot" {
				in := domain.ReconcileInput{Process: first.Process, Mode: domain.ReconcileNoWriteOps}
				if _, err := s.ReconcileAttempt(ctx, crash.Scope.ProjectID, first.Attempt.ID, in, m); !errors.Is(err, domain.PreconditionFailed) {
					t.Fatalf("changed boot reconciliation without evidence: %v", err)
				}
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
				state, err := native.Inspect(ctx, crash.Process)
				return err == nil && state == domain.ProcessAbsent
			})
			result, err := s.ReconcileAttempt(ctx, crash.Scope.ProjectID, first.Attempt.ID, in, m)
			if err != nil || result.AuditID == "" || result.Attempt.State != domain.RunFailedReconciled {
				t.Fatalf("proved reconciliation: %+v %v", result, err)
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
