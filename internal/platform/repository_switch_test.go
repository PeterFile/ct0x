package platform_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestSelectedTaskSwitchCarriesAllTrees(t *testing.T) {
	for _, mode := range []string{"wait", "force", "retry"} {
		t.Run(mode, func(t *testing.T) {
			f, _ := simulatedRepositoryTask(t, domain.BoundaryEnforced)
			provider := f.executor.(*simulatedRepositoryProvider)
			first := f.next(t)
			before := selectedTrees(t, f, first)
			for _, tree := range before {
				writeProjectFile(t, tree.Worktree.Path, "draft", tree.Name)
			}
			action := domain.SwitchForce
			if mode == "wait" {
				action = domain.SwitchWait
			}
			if mode == "retry" {
				provider.refuseNext.Store(true)
			}
			x := requestSwitch(t, f, first, action)
			if mode == "wait" {
				f.complete(t, first)
			} else {
				first.outcome <- domain.RunAborted
			}
			var retry domain.Attempt
			if mode == "retry" {
				var blocked domain.TaskDetails
				waitFor(t, func() bool {
					if provider.refuseNext.Load() {
						return false
					}
					var err error
					blocked, err = f.s.Task(f.ctx, f.scope, f.task.ID)
					return err == nil && blocked.Status == domain.TaskFailed && blocked.RetryExecutorSwitch != nil
				})
				page, err := f.s.Attempts(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
				if err != nil || len(page.Items) != 2 || len(page.Items[0].RepositoryWorktrees) != 2 || page.Items[0].ID != blocked.ActiveAttemptID {
					t.Fatalf("missing unaccepted inventory: %v %v", page, err)
				}
				writeProjectFile(t, page.Items[0].RepositoryWorktrees[1].Worktree.Path, "draft", "unaccepted")
				in := domain.AttemptInput{SwitchID: x.ID, ActiveAttemptID: blocked.ActiveAttemptID}
				retry, err = f.s.StartAttempt(f.ctx, f.scope, f.task.ID, in, key("retry"))
				if err != nil {
					t.Fatal(err)
				}
			}
			next := f.next(t)
			after := selectedTrees(t, f, next)
			if next.request.ProviderID != "other" || next.request.SessionID == first.request.SessionID || len(after) != 2 || len(before) != 2 || retry.ID != "" && retry.ID != next.identity.AttemptID {
				t.Fatal("switch used a different task or inventory")
			}
			for i, tree := range after {
				if tree.ID == before[i].ID || tree.RepositoryID != before[i].RepositoryID || tree.Worktree.Path == before[i].Worktree.Path {
					t.Fatal("switched tree identity mismatch")
				}
				for _, root := range []string{tree.Worktree.Path, before[i].Worktree.Path} {
					content, err := os.ReadFile(filepath.Join(root, "draft"))
					if err != nil || string(content) != before[i].Name {
						t.Fatalf("lost or misattributed draft: %q %v", content, err)
					}
				}
			}
			f.complete(t, next)
			task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
			if err != nil || task.CompletedAttemptID != next.identity.AttemptID {
				t.Fatalf("not completed with selected owner %s %v", task.Status, err)
			}
			for _, tree := range after {
				review, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, tree.ID, domain.WorktreeReviewQuery{})
				if err != nil || !review.ApplyAllowed || len(review.Files) != 1 {
					t.Fatalf("missing switched review: %v %v", review, err)
				}
			}
		})
	}
}

func TestSelectedTaskSwitchRequiresCurrentAuthority(t *testing.T) {
	f, _ := simulatedRepositoryTask(t, domain.BoundaryEnforced)
	first := f.next(t)
	input := domain.ExecutorSwitchInput{TurnID: first.identity.TurnID, Action: domain.SwitchForce, Target: &domain.BotModel{ProviderID: "other", Model: "pro", ThinkingLevel: "high"}}
	other, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "其他任务"}, key("other task"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, other.ID, input, key("other turn")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("crossed task scope: %v", err)
	}
	input.Target.ProviderID = "unsafe"
	if _, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, f.task.ID, input, key("weak target")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("accepted unsafe executor: %v", err)
	}
	trees := selectedTrees(t, f, first)
	path := trees[1].Worktree.Path
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	input.Target.ProviderID = "other"
	_, switchErr := f.s.SwitchTaskExecutor(f.ctx, f.scope, f.task.ID, input, key("changed root"))
	if err := os.Rename(path+".moved", path); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(switchErr, domain.PreconditionFailed) {
		t.Fatalf("missing secondary tree: %v", switchErr)
	}
	run, err := f.s.AgentRun(f.ctx, first.identity.TurnID)
	if err != nil || run.State != domain.RunRunning {
		t.Fatalf("target rejected after interrupt: %s %v", run.State, err)
	}
	f.complete(t, first)
}

func TestSelectedTaskSwitchPreservesUnverifiedTrees(t *testing.T) {
	for _, mode := range []string{"unknown", "unsealed", "discarded"} {
		t.Run(mode, func(t *testing.T) {
			f, _ := simulatedRepositoryTask(t, domain.BoundaryEnforced)
			first := f.next(t)
			trees := selectedTrees(t, f, first)
			for _, tree := range trees {
				writeProjectFile(t, tree.Worktree.Path, "draft", tree.Name)
			}
			if mode == "discarded" {
				q := f.ask(t, first, "继续吗")
				requestSwitch(t, f, first, domain.SwitchWait)
				f.complete(t, first)
				preview, err := f.s.WorktreeDiscardPreview(f.ctx, f.scope.ProjectID, trees[1].ID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.s.DiscardWorktree(f.ctx, f.scope.ProjectID, trees[1].ID, domain.WorktreeDiscardInput{Revision: preview.Revision, Confirmation: preview.Confirmation}, key("discard")); err != nil {
					t.Fatal(err)
				}
				f.answer(t, q)
				waitFor(t, func() bool {
					page, err := f.s.Attempts(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
					return err == nil && len(page.Items) == 2 && page.Items[0].State == domain.RunNotStarted
				})
			} else {
				state := domain.RunUnknown
				if mode == "unsealed" {
					writeProjectFile(t, trees[1].Worktree.Path, ".gitattributes", "*.bin filter=lfs\n")
					writeProjectFile(t, trees[1].Worktree.Path, "sample.bin", "sample")
					state = domain.RunAborted
				}
				requestSwitch(t, f, first, domain.SwitchForce)
				first.outcome <- state
				waitFor(t, func() bool {
					got, err := f.s.AgentRun(f.ctx, first.identity.TurnID)
					return err == nil && got.State == state
				})
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					owner, err := r.TurnAttempt(first.identity.TurnID)
					if err != nil {
						return err
					}
					current, err := r.CurrentExecutorSwitch(owner.AssignmentID)
					if err != nil || current.ID != "" {
						t.Fatalf("unexpected switch readiness: %v %v", current.Status, err)
					}
					claims, err := r.Claims(first.identity.TurnID)
					if err != nil || mode == "unknown" && len(claims) != 2 || mode == "unsealed" && len(claims) != 0 {
						t.Fatalf("unexpected held roots: %v %v", claims, err)
					}
					if mode == "unsealed" {
						for i, tree := range trees {
							seal, err := r.WorktreeSeal(f.scope.ProjectID, tree.ID)
							if err != nil || (i == 0) != (seal.Revision != "") {
								t.Fatalf("wrong partial seal %d %v", i, err)
							}
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if len(f.running) != 0 {
				t.Fatal("started a new executor without all retained trees")
			}
			for i, tree := range trees {
				if i == 1 && mode == "discarded" {
					continue
				}
				content, err := os.ReadFile(filepath.Join(tree.Worktree.Path, "draft"))
				if err != nil || string(content) != tree.Name {
					t.Fatalf("lost prior work: %q %v", content, err)
				}
			}
		})
	}
}

func TestSelectedTaskSwitchRestartsBeforeTargetAccepts(t *testing.T) {
	f, _ := simulatedRepositoryTask(t, domain.BoundaryEnforced)
	checkSelectedSwitchRestart(t, f)
}

func checkSelectedSwitchRestart(t *testing.T, f *answerWorkspace) {
	t.Helper()
	first := f.next(t)
	original := selectedTrees(t, f, first)
	for _, tree := range original {
		writeProjectFile(t, tree.Worktree.Path, "draft", tree.Name)
	}
	ready := make(chan struct{})
	f.executor.(*simulatedRepositoryProvider).holdLaunch <- ready
	x := requestSwitch(t, f, first, domain.SwitchForce)
	first.outcome <- domain.RunAborted
	select {
	case <-ready:
	case <-time.After(f.wait):
		t.Fatal("switch target did not reach launch gate")
	}
	interrupted, err := f.s.Attempts(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(interrupted.Items) != 2 || interrupted.Items[0].State != domain.RunStarting || len(interrupted.Items[0].RepositoryWorktrees) != 2 {
		t.Fatalf("incorrect gate state: %+v %v", interrupted, err)
	}
	target := interrupted.Items[0]
	snapshot := filepath.Join(t.TempDir(), "interrupted.sqlite")
	db, err := sql.Open("sqlite", f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(f.ctx, "VACUUM INTO ?", snapshot)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	f.databasePath = snapshot
	reopenFixture(t, &f.fixture)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	current, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || current.ActiveAttemptID != target.ID || current.RetryExecutorSwitch == nil || current.RetryExecutorSwitch.ID != x.ID || !current.Startable {
		t.Fatalf("missing switch retry after gated restart: state=%s retry=%v err=%v", current.Status, current.RetryExecutorSwitch, err)
	}
	writeProjectFile(t, target.RepositoryWorktrees[1].Worktree.Path, "draft", "unfinished target")
	_, err = f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{SwitchID: x.ID, ActiveAttemptID: target.ID}, key("retry after restart"))
	if err != nil {
		t.Fatal(err)
	}
	next := f.next(t)
	for i, tree := range selectedTrees(t, f, next) {
		body, err := os.ReadFile(filepath.Join(tree.Worktree.Path, "draft"))
		if err != nil || string(body) != original[i].Name || tree.ID == target.RepositoryWorktrees[i].ID || tree.ID == original[i].ID {
			t.Fatalf("retry used incorrect source: %q %v", body, err)
		}
	}
	f.complete(t, next)
}
