package platform_test

import (
	"bytes"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/webassets"
)

func TestWorktreeThreeWayAppliesOneReviewedCommit(t *testing.T) {
	testReviewedWorktreeApplication(t, "three_way")
}

func TestWorktreeThreeWayShowsConflictWithoutWritingSource(t *testing.T) {
	testReviewedWorktreeApplication(t, "three_way_conflict")
}

func verifyThreeWayApplication(t *testing.T, f fixture, receipts *worktreeReceiptStore, project domain.Project, channel domain.Channel,
	task domain.Task, attempt domain.Attempt, repo string, reviewed domain.WorktreeReview, git func(...string) string, accepted string, conflict bool,
) {
	t.Helper()
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) []byte {
		t.Helper()
		value, err := os.ReadFile(filepath.Join(repo, name))
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	base := git("rev-parse", "HEAD")
	write("upstream.txt", "committed upstream")
	write("local.txt", "keep local")
	if conflict {
		write("note.txt", "source conflict")
		git("add", "note.txt")
	}
	git("add", "upstream.txt")
	git("commit", "-qm", "advance source")
	target := git("rev-parse", "HEAD")
	plan := func(expected domain.WorktreeMergeState) domain.WorktreeMergePlan {
		t.Helper()
		got, err := f.s.WorktreeThreeWay(f.ctx, project.ID, attempt.ID, reviewed.Revision)
		if err != nil || got.State != expected || got.Version == "" || got.BaseCommit != base || got.TargetCommit != target {
			t.Fatalf("expected %s plan: %+v %v", expected, got, err)
		}
		return got
	}
	input := domain.WorktreeApplyInput{Revision: reviewed.Revision, Mode: domain.WorktreeApplyThreeWay,
		Message: "三方合并验收提交", Author: domain.WorktreeAuthor{Name: "三方提交作者", Email: "merge@example.invalid"}}
	apply := func(name string) (domain.WorktreeApplyResult, error) {
		return f.s.ApplyWorktree(f.ctx, project.ID, attempt.ID, input, key(name))
	}
	checkRejected := func(name string) {
		t.Helper()
		before := read(".git/index")
		if result, err := apply(name); !errors.Is(err, domain.Conflict) || result.Applied {
			t.Fatalf("blocked plan returned success: %+v %v", result, err)
		}
		if !bytes.Equal(before, read(".git/index")) || git("rev-parse", "HEAD") != target || string(read("local.txt")) != "keep local" {
			t.Fatal("rejected apply changed the source index, HEAD, or local file")
		}
	}
	if conflict {
		write("upstream.txt", "staged user content")
		git("add", "upstream.txt")
		write("upstream.txt", "unstaged user content")
		before := read(".git/index")
		merge := plan(domain.WorktreeMergeConflict)
		if len(merge.Paths) != 1 || merge.Paths[0].Path != "note.txt" || merge.Paths[0].Type != "content" {
			t.Fatalf("unexpected conflict paths: %+v", merge)
		}
		diff, err := f.s.WorktreeThreeWayDiff(f.ctx, project.ID, attempt.ID, reviewed.Revision, merge.Version, merge.Paths[0].Key, 0, "")
		if err != nil || !strings.Contains(diff.Patch, "\n@@ ") || !strings.Contains(diff.Patch, "<<<<<<<") ||
			!strings.Contains(diff.Patch, "+source conflict") || !strings.Contains(diff.Patch, "+"+accepted) {
			t.Fatalf("missing conflict hunk: %+v %v", diff, err)
		}
		if !bytes.Equal(before, read(".git/index")) {
			t.Fatal("preview modified the real index")
		}
		input.MergeVersion = merge.Version
		checkRejected("conflicting three-way")
		verifyThreeWayBrowser(t, f.s, project.Name, channel.Name, task.Title, "conflict", "note.txt")
		if git("show", ":upstream.txt") != "staged user content" || string(read("upstream.txt")) != "unstaged user content" ||
			string(read("note.txt")) != "source conflict" || !bytes.Equal(before, read(".git/index")) {
			t.Fatal("conflict changed staged, unstaged, or source content")
		}
		var patch strings.Builder
		if err := f.s.WriteWorktreePatch(f.ctx, project.ID, attempt.ID, reviewed.Revision, &patch); err != nil ||
			!strings.Contains(patch.String(), "+"+accepted) {
			t.Fatalf("conflict did not preserve the accepted patch: %v", err)
		}
		return
	}
	first := plan(domain.WorktreeMergeReady)
	git("commit", "--allow-empty", "-qm", "advance after preview")
	target = git("rev-parse", "HEAD")
	input.MergeVersion = first.Version
	checkRejected("advanced after three-way preview")
	ready := plan(domain.WorktreeMergeReady)
	if ready.Version == first.Version {
		t.Fatal("target HEAD did not invalidate the plan")
	}
	write("upstream.txt", "staged user content")
	git("add", "upstream.txt")
	write("upstream.txt", "unstaged user content")
	dirty := plan(domain.WorktreeMergeDirty)
	input.MergeVersion = dirty.Version
	checkRejected("dirty three-way")
	verifyThreeWayBrowser(t, f.s, project.Name, channel.Name, task.Title, "dirty", "")
	if git("show", ":upstream.txt") != "staged user content" || string(read("upstream.txt")) != "unstaged user content" {
		t.Fatal("dirty apply changed a staged or unstaged user edit")
	}
	git("restore", "--source=HEAD", "--staged", "--worktree", "--", "upstream.txt")
	input.MergeVersion = plan(domain.WorktreeMergeReady).Version
	if os.Getenv("AW_RUN_WORKTREE_THREE_WAY_E2E") == "1" {
		verifyThreeWayBrowser(t, f.s, project.Name, channel.Name, task.Title, "ready", "")
	} else {
		receipts.fail.Store(worktreeLostPreparedCommit)
		if result, err := apply("late source edit"); !errors.Is(err, domain.Unavailable) || result.Applied {
			t.Fatalf("expected prepared pin without source write: %+v %v", result, err)
		}
		write("upstream.txt", "late staged edit")
		git("add", "upstream.txt")
		checkRejected("late source edit")
		if git("show", ":upstream.txt") != "late staged edit" || string(read("upstream.txt")) != "late staged edit" {
			t.Fatal("locked apply overwrote an edit after durable approval")
		}
		git("restore", "--source=HEAD", "--staged", "--worktree", "--", "upstream.txt")
		input.MergeVersion = plan(domain.WorktreeMergeReady).Version
		receipts.fail.Store(worktreeLostPreparedCommit)
		if result, err := apply("apply three-way"); !errors.Is(err, domain.Unavailable) || result.Applied || git("rev-parse", "HEAD") != target {
			t.Fatalf("preparation failure changed source HEAD: %+v %v", result, err)
		}
		git("config", "i18n.logOutputEncoding", "UTF-16LE")
		receipts.fail.Store(worktreeLostAppliedReceipt)
		if result, err := apply("apply three-way"); !errors.Is(err, domain.Unavailable) {
			t.Fatalf("simulated applied receipt failure: %+v %v", result, err)
		}
		git("config", "--unset", "i18n.logOutputEncoding")
		head := git("rev-parse", "HEAD")
		for i := 0; i < 2; i++ {
			if result, err := apply("apply three-way"); err != nil || !result.Applied || git("rev-parse", "HEAD") != head {
				t.Fatalf("replay did not preserve applied result: %+v %v", result, err)
			}
		}
	}
	if parent := git("show", "--format=%P", "--no-patch", "HEAD"); parent != target ||
		git("log", "-1", "--format=%s") != input.Message || string(read("note.txt")) != accepted ||
		string(read("upstream.txt")) != "committed upstream" || string(read("local.txt")) != "keep local" ||
		git("status", "--porcelain") != "?? local.txt" {
		t.Fatal("three-way apply did not create one commit and preserve unaffected source files")
	}
	for i := 0; i < 2; i++ {
		if released, err := f.s.ReleaseWorktree(f.ctx, project.ID, attempt.ID, key("release merged review")); err != nil ||
			released.Worktree == nil || released.Worktree.State != domain.WorktreeReleased {
			t.Fatalf("release reviewed source independently of combined tree: %+v %v", released, err)
		}
	}
}

func verifyThreeWayBrowser(t *testing.T, service *platform.Service, project, channel, title, state, conflict string) {
	t.Helper()
	if os.Getenv("AW_RUN_WORKTREE_THREE_WAY_E2E") != "1" {
		return
	}
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	defer assets.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, service, assets)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() { _ = server.Serve(listener) }()
	evidence := os.Getenv("AW_WORKTREE_THREE_WAY_E2E_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	evidence = filepath.Join(evidence, state)
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../web/e2e/worktree-three-way.sh")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "bash", script, "http://"+listener.Addr().String(), project, channel,
		title+" · 已接纳", evidence, state, conflict)
	command.Dir = evidence
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("Chromium 三方合并验收失败：%v\n%s", err, output)
	}
	t.Logf("Chromium %s 合并验收通过，证据目录 %s", state, evidence)
}
