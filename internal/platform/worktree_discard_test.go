package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/webassets"
)

type discardReceiptStore struct {
	domain.Store
	fail atomic.Bool
}

type discardReceiptTransaction struct {
	domain.Transaction
	fail *atomic.Bool
}

func (s *discardReceiptStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return fn(discardReceiptTransaction{Transaction: tx, fail: &s.fail})
	})
}

func (tx discardReceiptTransaction) InsertAudit(a domain.AuditEvent) error {
	if a.Type == "worktree_discard" && tx.fail.Load() {
		var record domain.WorktreeDiscardRecord
		if err := json.Unmarshal(a.Payload, &record); err != nil {
			return err
		}
		if record.Ready && !record.Pending && tx.fail.CompareAndSwap(true, false) {
			return domain.Unavailable
		}
	}
	return tx.Transaction.InsertAudit(a)
}

func installDiscardReceiptStore(t *testing.T, f *fixture) *discardReceiptStore {
	t.Helper()
	store := &discardReceiptStore{Store: f.db}
	service, err := platform.New(f.serviceConfig, store, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service
	return store
}

func verifyProductWorktreeDiscard(t *testing.T, f fixture, receipts *discardReceiptStore, project domain.Project, channel domain.Channel,
	task domain.Task, attempt domain.Attempt, repo, head string, git func(string, ...string) string,
) {
	t.Helper()
	worktree := attempt.Worktree.Path
	ignored := filepath.Join(worktree, "unsubmitted.txt")
	outside := filepath.Join(t.TempDir(), "untouched.txt")
	draft := filepath.Join(repo, "original-draft.txt")
	for _, path := range []string{outside, draft} {
		if err := os.WriteFile(path, []byte("leave alone"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(worktree, "linked.txt")); err != nil {
		t.Fatal(err)
	}
	baseStatus := git(repo, "status", "--porcelain")
	preview, err := f.s.WorktreeDiscardPreview(f.ctx, project.ID, attempt.ID)
	if err != nil || preview.TaskTitle != task.Title || !slices.Contains(preview.Paths, "unsubmitted.txt") ||
		!slices.Contains(preview.Paths, "linked.txt") || preview.FileCount < 3 || preview.Pending {
		t.Fatalf("discard scope does not include ignored files and links: %+v %v", preview, err)
	}
	input := domain.WorktreeDiscardInput{Revision: preview.Revision, Confirmation: preview.Confirmation}
	bad := input
	bad.Confirmation = "取消"
	if _, err := f.s.DiscardWorktree(f.ctx, project.ID, attempt.ID, bad, key("wrong confirmation")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("incorrect confirmation was accepted: %v", err)
	}
	if _, err := f.s.DiscardWorktree(f.ctx, "another-project", attempt.ID, input, key("another project")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("cross-project discard returned %v", err)
	}
	info, err := os.Stat(ignored)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ignored, []byte("changed one"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(ignored, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DiscardWorktree(f.ctx, project.ID, attempt.ID, input, key("stale confirmation")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("same-size change did not invalidate confirmation: %v", err)
	}
	preview, err = f.s.WorktreeDiscardPreview(f.ctx, project.ID, attempt.ID)
	if err != nil || preview.Revision == input.Revision || preview.Pending {
		t.Fatalf("changed target could not be confirmed again: %+v %v", preview, err)
	}
	input.Revision = preview.Revision
	if os.Getenv("AW_RUN_WORKTREE_DISCARD_E2E") == "1" {
		verifyWorktreeDiscardBrowser(t, f.s, project.Name, channel.Name, task.Title+" · 进行中")
	} else {
		archived, restored := true, false
		if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive before discard")); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.WorktreeDiscardPreview(f.ctx, project.ID, attempt.ID); !errors.Is(err, domain.Conflict) {
			t.Fatalf("archived scope allowed fresh discard preview: %v", err)
		}
		if _, err := f.s.DiscardWorktree(f.ctx, project.ID, attempt.ID, input, key("archived fresh discard")); !errors.Is(err, domain.Conflict) {
			t.Fatalf("archived scope allowed fresh discard: %v", err)
		}
		if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &restored}, key("restore before discard")); err != nil {
			t.Fatal(err)
		}
		receipts.fail.Store(true)
		mutation := key("confirmed discard")
		if _, err := f.s.DiscardWorktree(f.ctx, project.ID, attempt.ID, input, mutation); !errors.Is(err, domain.Unavailable) {
			t.Fatalf("simulated loss of discard receipt: %v", err)
		}
		if _, err := f.s.UpdateProject(f.ctx, project.ID, domain.ScopeUpdate{Archived: &archived}, key("archive pending discard project")); !errors.Is(err, domain.Conflict) {
			t.Fatalf("pending discard allowed archiving project: %v", err)
		}
		if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive pending discard channel")); !errors.Is(err, domain.Conflict) {
			t.Fatalf("pending discard allowed archiving channel: %v", err)
		}
		pending, err := f.s.WorktreeDiscardPreview(f.ctx, project.ID, attempt.ID)
		if err != nil || !pending.Pending || pending.Revision != input.Revision {
			t.Fatalf("original discard confirmation is not resumable: %+v %v", pending, err)
		}
		if _, err := f.s.ReleaseWorktree(f.ctx, project.ID, attempt.ID, key("competing release")); !errors.Is(err, domain.PreconditionRequired) {
			t.Fatalf("release raced a pending discard: %v", err)
		}
		for i := 0; i < 2; i++ {
			receipt, err := f.s.DiscardWorktree(f.ctx, project.ID, attempt.ID, input, mutation)
			if err != nil || receipt.Worktree == nil || receipt.Worktree.State != domain.WorktreeReleased {
				t.Fatalf("discard replay %d did not return its receipt: %+v %v", i, receipt, err)
			}
		}
		if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive released discard channel")); err != nil {
			t.Fatal(err)
		}
		if receipt, err := f.s.DiscardWorktree(f.ctx, project.ID, attempt.ID, input, mutation); err != nil || receipt.Worktree == nil || receipt.Worktree.State != domain.WorktreeReleased {
			t.Fatalf("archived discard replay did not return receipt: %+v %v", receipt, err)
		}
		if _, err := f.s.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: channel.Name}, key("purge discard channel")); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.UpdateProject(f.ctx, project.ID, domain.ScopeUpdate{Archived: &archived}, key("archive project after purged discard")); err != nil {
			t.Fatal(err)
		}
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			prior, err := r.Idempotency(domain.IdempotencyRecord{
				Operation: "discard_worktree:" + string(attempt.ID), ActorID: domain.LocalUser, ScopeID: project.ID,
				Key: mutation.Key, PayloadSHA256: mutation.PayloadSHA256,
			})
			if prior != nil || !errors.Is(err, domain.NotFound) {
				t.Fatalf("purged channel retained discard replay: %+v %v", prior, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(worktree); !errors.Is(err, os.ErrNotExist) ||
		strings.Contains(git(repo, "worktree", "list", "--porcelain"), worktree) ||
		git(repo, "rev-parse", "HEAD") != head || git(repo, "status", "--porcelain") != baseStatus {
		t.Fatalf("discard did not remove only the registered attempt: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(worktree), ".discard-"+string(attempt.ID))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discard left its quarantine: %v", err)
	}
	for _, path := range []string{outside, draft} {
		content, err := os.ReadFile(path)
		if err != nil || string(content) != "leave alone" {
			t.Fatalf("discard modified the source checkout or an external link target: %q %v", content, err)
		}
	}
}

func verifyWorktreeDiscardBrowser(t *testing.T, service *platform.Service, project, channel, task string) {
	t.Helper()
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = assets.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, service, assets)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	evidence := os.Getenv("AW_WORKTREE_DISCARD_E2E_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	evidence, err = filepath.Abs(evidence)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../web/e2e/worktree-discard.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", script, "http://"+listener.Addr().String(), project, channel, task, evidence, "unsubmitted.txt")
	cmd.Dir = evidence
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Chromium 丢弃验收失败：%v\n%s", err, output)
	}
	t.Logf("Chromium 丢弃验收通过，证据目录 %s", evidence)
}
