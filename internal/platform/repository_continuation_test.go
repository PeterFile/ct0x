package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type simulatedRepositoryProvider struct {
	*testProvider
	receipt    domain.BoundaryEnforcement
	refuseNext atomic.Bool
	holdLaunch chan chan struct{}
}

func (p *simulatedRepositoryProvider) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	statuses, err := (switchProvider{p.testProvider}).Probe(ctx)
	for i := range statuses {
		statuses[i].Capabilities.Workspace = true
		statuses[i].BoundaryEnforcement = domain.BoundaryEnforced
	}
	unsafe := statuses[1]
	unsafe.ID, unsafe.BoundaryEnforcement = "unsafe", domain.BoundaryUnavailable
	return append(statuses, unsafe), err
}

func (*simulatedRepositoryProvider) LaunchBootID() (string, error)      { return process.BootID, nil }
func (*simulatedRepositoryProvider) GatesLaunch(providerID string) bool { return providerID == "other" }

func (p *simulatedRepositoryProvider) Run(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	if req.ProviderID == "other" {
		select {
		case ready := <-p.holdLaunch:
			close(ready)
			<-ctx.Done()
			return domain.ExecutionReceipt{State: domain.RunNotStarted, WriteEvidence: domain.WriteInputNotSent}, ctx.Err()
		default:
		}
	}
	if req.ProviderID == "other" && p.refuseNext.Swap(false) {
		return domain.ExecutionReceipt{State: domain.RunNotStarted, WriteEvidence: domain.WriteInputNotSent}, nil
	}
	out, err := p.testProvider.Run(ctx, req, emit)
	out.BoundaryEnforcement = p.receipt
	return out, err
}

func simulatedRepositoryTask(t *testing.T, receipt domain.BoundaryEnforcement) (*answerWorkspace, domain.ProjectRepository) {
	t.Helper()
	first := repositoryFixture(t, directProjectRoot(t), "")
	second := repositoryFixture(t, directProjectRoot(t), "")
	f := &first
	f.fixture = newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), first.root)
	f.executor = &simulatedRepositoryProvider{testProvider: f.p, receipt: receipt, holdLaunch: make(chan chan struct{}, 1)}
	reopenFixture(t, &f.fixture)
	member := f.member(t, "开发", domain.Permanent)
	extra, err := f.s.AddProjectRepository(f.ctx, f.scope.ProjectID, domain.ProjectRepositoryInput{Name: "附仓", RootPath: second.root}, key("bind"))
	if err != nil {
		t.Fatal(err)
	}
	f.owner = member
	f.task, err = f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "多仓任务", AssigneeMemberID: member.ID, RepositoryIDs: []domain.ID{f.scope.ProjectID, extra.ID}}, key("task"))
	if err != nil {
		t.Fatal(err)
	}
	f.running = make(chan taskRun, 1)
	f.wait = 20 * time.Second
	startAnswerWorkspace(t, f)
	return f, extra
}

func selectedTrees(t *testing.T, f *answerWorkspace, run taskRun) []domain.RepositoryWorktree {
	t.Helper()
	got, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
	if err != nil || got.Attempt == nil || got.Attempt.ID != run.identity.AttemptID || len(got.Attempt.RepositoryWorktrees) == 0 {
		t.Fatalf("missing tree registry: %+v %v", got.Attempt, err)
	}
	trees := got.Attempt.RepositoryWorktrees
	var prompt struct {
		Worktree struct {
			Repositories []struct{ Path string }
		}
	}
	if err := json.Unmarshal([]byte(run.request.Prompt), &prompt); err != nil || len(prompt.Worktree.Repositories) != len(trees) {
		t.Fatalf("target inventory: %v", err)
	}
	for i, tree := range trees {
		if tree.Worktree.Path != prompt.Worktree.Repositories[i].Path {
			t.Fatal("wrong prompt root")
		}
	}
	return trees
}

func TestSelectedTaskPauseAndResume(t *testing.T) {
	f, extra := simulatedRepositoryTask(t, domain.BoundaryEnforced)
	a := f.next(t)
	first := selectedTrees(t, f, a)
	if len(first) != 2 {
		t.Fatalf("unexpected selection: %v", first)
	}
	for _, tree := range first {
		writeProjectFile(t, tree.Worktree.Path, "draft", tree.Name)
	}
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, true, key("pause")); err != nil {
		t.Fatal(err)
	}
	a.outcome <- domain.RunAborted
	waitFor(t, func() bool {
		task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
		return err == nil && task.PauseState == domain.TaskPaused
	})
	if _, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "独立任务", AssigneeMemberID: f.owner.ID, RepositoryIDs: []domain.ID{extra.ID}}, key("other")); err != nil {
		t.Fatal(err)
	}
	other := f.next(t)
	isolated := selectedTrees(t, f, other)
	if len(isolated) != 1 || isolated[0].RepositoryID != extra.ID || isolated[0].Worktree.Path == first[1].Worktree.Path {
		t.Fatal("shared another task's tree")
	}
	if _, err := os.Stat(filepath.Join(other.request.CWD, "draft")); !os.IsNotExist(err) {
		t.Fatal("shared another task's draft")
	}
	f.complete(t, other)
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, false, key("resume")); err != nil {
		t.Fatal(err)
	}
	b := f.next(t)
	second := selectedTrees(t, f, b)
	if len(second) != len(first) {
		t.Fatal("lost selected repositories")
	}
	for i, tree := range second {
		body, err := os.ReadFile(filepath.Join(tree.Worktree.Path, "draft"))
		if err != nil || string(body) != first[i].Name || tree.ID == first[i].ID || tree.Worktree.Path == first[i].Worktree.Path {
			t.Fatalf("lost draft: %s %q %v", tree.Name, body, err)
		}
		writeProjectFile(t, tree.Worktree.Path, "additional", "new")
	}
	f.complete(t, b)
	pid := f.scope.ProjectID
	results, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: b.identity.TurnID})
	if err != nil || len(results.Items) != 1 || len(results.Items[0].Files) != 2 {
		t.Fatalf("delta: %+v %v", results, err)
	}
	for _, file := range results.Items[0].Files {
		if file.Path != "additional" {
			t.Fatalf("old draft repeated: %+v", file)
		}
	}
	review, err := f.s.WorktreeReview(f.ctx, pid, second[1].ID, domain.WorktreeReviewQuery{})
	if err != nil || !review.ApplyAllowed || len(review.Files) != 2 {
		t.Fatalf("cumulative review: %+v %v", review, err)
	}
	in := domain.WorktreeApplyInput{Revision: review.Revision, Message: "合回附仓", Author: domain.WorktreeAuthor{Name: "Fixture", Email: "fixture@example.invalid"}}
	if _, err := f.s.ApplyWorktree(f.ctx, pid, second[1].ID, in, key("apply B")); err != nil {
		t.Fatal(err)
	}
	previous, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: a.identity.TurnID})
	if err != nil || len(previous.Items) != 1 || len(previous.Items[0].Files) != 2 || previous.Items[0].Continuation != nil {
		t.Fatalf("prior changes: %+v %v", previous, err)
	}
	for _, file := range previous.Items[0].Files {
		if file.RepositoryID == extra.ID {
			if file.Continuation == nil || file.Continuation.AttemptID != second[1].ID || file.Continuation.Application != domain.WorktreeApplicationApplied {
				t.Fatalf("missing applied successor: %+v", file)
			}
		} else if file.Continuation != nil {
			t.Fatal("wrong repository continuation")
		}
	}
}

func TestSelectedTaskCannotCompleteWithoutEverySeal(t *testing.T) {
	for _, mode := range []string{"seal", "receipt"} {
		t.Run(mode, func(t *testing.T) {
			enforcement := domain.BoundaryEnforced
			if mode == "receipt" {
				enforcement = domain.BoundaryUnavailable
			}
			f, _ := simulatedRepositoryTask(t, enforcement)
			run := f.next(t)
			trees := selectedTrees(t, f, run)
			writeProjectFile(t, trees[0].Worktree.Path, "first", "ready")
			if mode == "seal" {
				writeProjectFile(t, trees[1].Worktree.Path, ".gitattributes", "*.bin filter=lfs\n")
				writeProjectFile(t, trees[1].Worktree.Path, "sample.bin", "sample")
			}
			close(run.release)
			waitFor(t, func() bool {
				result, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
				return err == nil && result.State == domain.RunFailed
			})
			task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
			if err != nil || task.CompletedAttemptID != "" || task.Status == domain.TaskCompleted {
				t.Fatalf("early completion: %+v %v", task, err)
			}
			if _, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, trees[0].ID, domain.WorktreeReviewQuery{}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.ReleaseWorktree(f.ctx, f.scope.ProjectID, trees[0].ID, key("dirty")); !errors.Is(err, domain.Conflict) {
				t.Fatalf("lost unmerged changes: %v", err)
			}
		})
	}
}

func TestSelectedTaskStopsOnChangedSecondTree(t *testing.T) {
	f, _ := simulatedRepositoryTask(t, domain.BoundaryEnforced)
	first := f.next(t)
	trees := selectedTrees(t, f, first)
	for _, tree := range trees {
		writeProjectFile(t, tree.Worktree.Path, "draft", tree.Name)
	}
	question := f.ask(t, first, "继续吗")
	f.complete(t, first)
	writeProjectFile(t, trees[1].Worktree.Path, "draft", "externally changed")
	f.answer(t, question)
	waitFor(t, func() bool {
		page, err := f.s.Attempts(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
		return err == nil && len(page.Items) == 2 && page.Items[0].State == domain.RunNotStarted
	})
	if len(f.running) != 0 {
		t.Fatal("launched with a changed secondary tree")
	}
	for _, tree := range trees {
		if _, err := os.Stat(filepath.Join(tree.Worktree.Path, "draft")); err != nil {
			t.Fatal("previous tree lost")
		}
	}
}
