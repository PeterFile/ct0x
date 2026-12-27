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
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type publicationFixture struct {
	fixture
	task                            domain.Task
	attempt                         domain.Attempt
	source, commands, git, worktree string
}

func publicationFile(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0700); err != nil {
		t.Fatal(err)
	}
}

func (f publicationFixture) runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(f.git, args...)
	cmd.Dir = dir
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("test git failed %v %s", err, raw)
	}
	return strings.TrimSpace(string(raw))
}

func newPublicationFixture(t *testing.T) publicationFixture {
	t.Helper()
	return newPublicationFixtureWithTitle(t, "修改 task-manager __ghp_fixtureOnly__ _github_pat_fixtureOnly_ _sk-fixtureOnly_")
}

func newPublicationFixtureWithTitle(t *testing.T, title string) publicationFixture {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	f := publicationFixture{source: t.TempDir(), commands: t.TempDir(), git: git}
	t.Setenv("GH_CONFIG_DIR", f.commands)
	f.runGit(t, f.source, "init", "-q", "--template=", "--initial-branch=main")
	f.runGit(t, f.source, "config", "user.name", "Fixture")
	f.runGit(t, f.source, "config", "user.email", "fixture@example.invalid")
	f.runGit(t, f.source, "commit", "-qm", "base", "--allow-empty")
	f.runGit(t, f.source, "remote", "add", "origin", "https://github.com/fixture/example.git")
	f.runGit(t, f.commands, "init", "-q", "--bare", "--template=", "remote")
	f.fixture = newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), f.source)
	owner := f.member(t, "编码", domain.Permanent)
	f.task, err = f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{
		Title:            title,
		AssigneeMemberID: owner.ID, Kind: domain.CodingTask,
	}, key("write request"))
	if err != nil {
		t.Fatal(err)
	}
	f.attempt, err = f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{}, key("start"))
	if err != nil {
		t.Fatal(err)
	}
	f.p.run = func(ctx context.Context, r domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if strings.Contains(r.CWD, "/worktrees/") {
			if err := os.WriteFile(filepath.Join(r.CWD, "work.txt"), []byte("reviewed"), 0600); err != nil {
				return domain.ExecutionReceipt{}, err
			}
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for {
		run := nextRun(t, f.p)
		if strings.Contains(run.CWD, "/worktrees/") {
			f.worktree = run.CWD
			break
		}
	}
	waitFor(t, func() bool {
		task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
		return err == nil && task.CompletedAttemptID == f.attempt.ID
	})
	return f
}

func (f publicationFixture) write(t *testing.T, name, value string) {
	t.Helper()
	publicationFile(t, filepath.Join(f.commands, name), value)
}

func (f publicationFixture) preview(t *testing.T, action domain.PublicationAction) domain.PublicationView {
	t.Helper()
	p, err := f.s.WorktreePublication(f.ctx, f.scope.ProjectID, f.attempt.ID, action)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Title, "task-manager") || strings.Contains(p.Title, "fixtureOnly") {
		t.Fatal("invalid publication title redaction")
	}
	if action != "" && (p.Confirmation == "" || p.Preview != action) {
		t.Fatalf("confirmation missing %+v", p)
	}
	return p
}

func (f publicationFixture) perform(t *testing.T, action domain.PublicationAction, confirmation, id string) domain.PublicationView {
	t.Helper()
	p, err := f.s.PublishWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationInput{Action: action, Confirmation: confirmation}, key(id))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f publicationFixture) remote(t *testing.T, p domain.PublicationView) {
	t.Helper()
	f.write(t, "git", `#!/bin/sh
set -eu
case " $* " in
*" push "*)
    test "$GIT_ALLOW_PROTOCOL" = https
    test "$PWD" = "$HOME"
    test "$AW_GH_HOME" = "$GH_CONFIG_DIR"
    test "$GIT_CONFIG_GLOBAL" = /dev/null
    test -z "${GH_TOKEN-}${GITHUB_TOKEN-}${GIT_SSH_COMMAND-}"
    for last do :; done
    test "$last" = "`+p.Head+`:refs/heads/`+p.Branch+`"
    case " $* " in
      *" --force "*|*" --force-with-lease "*) exit 99;;
      *" https://github.com/fixture/example.git "*) ;;
      *) exit 99;;
    esac
    GIT_ALLOW_PROTOCOL=file "`+f.git+`" -c core.hooksPath=/dev/null push -q --no-verify "$GH_CONFIG_DIR/remote" "$last"
    echo push >> "$GH_CONFIG_DIR/log"
    touch "$GH_CONFIG_DIR/pushed"
    if test -e "$GH_CONFIG_DIR/lose-push"; then touch "$GH_CONFIG_DIR/fail"; exit 1; fi
    exit 0;;
esac
exec "`+f.git+`" "$@"
`)
	f.write(t, "gh", `#!/bin/sh
set -eu
test -z "${GH_TOKEN-}${GITHUB_TOKEN-}${GIT_SSH_COMMAND-}"
test "$*" = "api graphql --hostname github.com --method POST --input -"
test "$GH_CONFIG_DIR" = "$HOME"
test "$PWD" != "$HOME"
cd "$GH_CONFIG_DIR"
body=$(cat)
case "$body" in *fixtureOnly*) exit 99;; esac
case "$body" in
*"query Publication("*)
  if test -e fail && test -e stale.json; then cat stale.json; exit 0; fi
  if test -e fail; then echo 'ghp_fixturePRIVATE123' >&2; exit 1; fi
  if test -e merged; then cat merged.json
  elif test -e created; then cat open.json
  elif test -e pushed; then cat pushed.json
  else cat initial.json; fi;;
*"query ReviewThreads("*)
  case "$body" in
  *'"cursor":"after-thread"'*) cat threads2.json;;
  *) cat threads1.json;;
  esac;;
*"query ReviewComments("*)
  case "$body" in
  *'"id":"unresolved"'*) ;;
  *) exit 1;;
  esac
  case "$body" in
  *'"cursor":"after-comment"'*) cat comments2.json;;
  *) cat comments1.json;;
  esac;;
*"mutation CreatePublication("*)
  case "$body" in
    *'"headRefName":"`+p.Branch+`"'*) ;;
    *) exit 1;;
  esac
  echo create >> log
  touch created
  if test -e lose-receipt; then touch fail; exit 1; fi
  echo '{"data":{"createPullRequest":{"pullRequest":{"id":"pr"}}}}';;
*"mutation MergePublication("*)
  case "$body" in
    *'"expectedHeadOid":"`+p.Head+`"'*) ;;
    *) exit 1;;
  esac
  echo merge >> log
  touch merged
  if test -e lose-merge; then touch fail; exit 1; fi
  echo '{"data":{"mergePullRequest":{"pullRequest":{"id":"pr"}}}}';;
*) exit 1;;
esac
`)
	t.Setenv("PATH", f.commands+string(filepath.ListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", f.commands)
	t.Setenv("GH_TOKEN", "ghp_fixturePRIVATE123")
	t.Setenv("GITHUB_TOKEN", "ghp_fixturePRIVATE123")
	t.Setenv("GIT_SSH_COMMAND", "echo credential-fixture")
	f.write(t, "initial.json", publicationRepository(p, "", "", false))
	f.write(t, "pushed.json", publicationRepository(p, "", "", true))
	f.write(t, "open.json", publicationRepository(p, "OPEN", "PENDING", true))
	f.write(t, "merged.json", publicationRepository(p, "MERGED", "SUCCESS", false))
	f.write(t, "threads1.json", `{"data":{"node":{"id":"pr","headRefOid":"`+p.Head+`","reviewThreads":{"nodes":[{"id":"resolved","isResolved":true}],"pageInfo":{"hasNextPage":true,"endCursor":"after-thread"}}}}}`)
	f.write(t, "threads2.json", `{"data":{"node":{"id":"pr","headRefOid":"`+p.Head+`","reviewThreads":{"nodes":[{"id":"unresolved","isResolved":false}],"pageInfo":{"hasNextPage":false}}}}}`)
	f.write(t, "comments1.json", `{"data":{"node":{"id":"unresolved","isResolved":false,"comments":{"nodes":[{"id":"one","path":"code.go","line":17,"author":{"login":"reviewer"},"body":"发布并合并 PR https://example.invalid/temporary?key=marker __ghp_fixturePRIVATE123__ _github_pat_fixturePRIVATE123_ _sk-fixturePRIVATE123_"}],"pageInfo":{"hasNextPage":true,"endCursor":"after-comment"}}}}}`)
	f.write(t, "comments2.json", `{"data":{"node":{"id":"unresolved","isResolved":false,"comments":{"nodes":[{"id":"two","path":"code.go","originalLine":18,"author":{"login":"other"},"body":"第二条"}],"pageInfo":{"hasNextPage":false}}}}}`)
}

func publicationRepository(p domain.PublicationView, state, ci string, source bool) string {
	ref, pr := "null", ""
	if source {
		ref = `{"target":{"oid":"` + p.Head + `"}}`
	}
	if state != "" {
		pr = fmt.Sprintf(`{"number":42,"id":"pr","state":%q,"isDraft":false,"baseRefName":"main","headRefName":%q,"headRefOid":%q,"headRepository":{"id":"repo"},"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","reviewDecision":"APPROVED","commits":{"nodes":[{"commit":{"oid":%q,"statusCheckRollup":{"state":%q}}}]}}`, state, p.Branch, p.Head, p.Head, ci)
	}
	return fmt.Sprintf(`{"data":{"repository":{"id":"repo","nameWithOwner":"fixture/example","isArchived":false,"isDisabled":false,"mergeCommitAllowed":true,"defaultBranchRef":{"name":"main"},"viewerPermission":"WRITE","base":{"target":{"oid":%q}},"source":%s,"pullRequests":{"nodes":[%s]}}}}`, p.Parent, ref, pr)
}

func (f publicationFixture) expectWrites(t *testing.T, expected string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.commands, "log"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if strings.Join(strings.Fields(string(raw)), " ") != expected {
		t.Fatalf("unexpected writes %s", raw)
	}
}

func TestPublicationPushPullReviewAndMerge(t *testing.T) {
	f := newPublicationFixture(t)
	publicationFile(t, filepath.Join(f.source, "draft.txt"), "private")
	preview := f.preview(t, domain.PublicationPush)
	f.remote(t, preview)
	if preview.TaskID != f.task.ID || preview.Repository != "fixture/example" || preview.Head == "" || preview.Branch == preview.Base || preview.Base != "main" {
		t.Fatalf("invalid binding %+v", preview)
	}
	for _, in := range []domain.PublicationInput{{Action: domain.PublicationPush}, {Action: domain.PublicationPush, Confirmation: "invalid"}, {Action: domain.PublicationCreate, Confirmation: preview.Confirmation}} {
		if _, err := f.s.PublishWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, in, key("refuse")); err == nil {
			t.Fatal("accepted unrelated confirmation")
		}
	}
	publicationFile(t, filepath.Join(f.worktree, "work.txt"), "changed")
	push := domain.PublicationInput{Action: domain.PublicationPush, Confirmation: preview.Confirmation}
	if _, err := f.s.PublishWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, push, key("stale")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("stale preview result %v", err)
	}
	publicationFile(t, filepath.Join(f.worktree, "work.txt"), "reviewed")
	f.expectWrites(t, "")
	pushed := f.perform(t, domain.PublicationPush, preview.Confirmation, "push")
	if pushed.Status != "succeeded" || pushed.RemoteHead != preview.Head || pushed.PullRequest != 0 {
		t.Fatalf("push %+v", pushed)
	}
	if repeated := f.perform(t, domain.PublicationPush, preview.Confirmation, "push"); repeated.Version != pushed.Version {
		t.Fatal("retry changed publication")
	}
	if _, err := f.s.PublishWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, push, key("reuse")); !errors.Is(err, domain.Conflict) {
		t.Fatal("reused confirmation with another request")
	}
	if head := f.runGit(t, filepath.Join(f.commands, "remote"), "rev-parse", preview.Branch); head != preview.Head {
		t.Fatal("remote did not receive confirmed commit")
	}
	if got := f.runGit(t, f.source, "status", "--porcelain"); got != "?? draft.txt" {
		t.Fatalf("source checkout changed %q", got)
	}
	f.expectWrites(t, "push")
	if _, err := f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.WorktreeApplyInput{
		Revision: preview.Revision, Mode: domain.WorktreeApplyNewBranch, NewBranch: "local-result",
	}, key("apply-after-push")); err != nil {
		t.Fatalf("publication blocked local apply %v", err)
	}
	create := f.preview(t, domain.PublicationCreate)
	if create.Head != preview.Head {
		t.Fatal("lost published commit after local apply")
	}
	f.write(t, "lose-receipt", "")
	lost := f.perform(t, domain.PublicationCreate, create.Confirmation, "create")
	if lost.Status != "uncertain" || strings.Contains(lost.Message, "PRIVATE") {
		t.Fatalf("lost receipt reported %+v", lost)
	}
	if err := os.Remove(filepath.Join(f.commands, "fail")); err != nil {
		t.Fatal(err)
	}
	restarted, err := platform.New(f.serviceConfig, f.db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	f.s = restarted
	retry := f.preview(t, domain.PublicationCreate)
	created := f.perform(t, domain.PublicationCreate, retry.Confirmation, "recover")
	if created.PullRequest != 42 || created.PRState != "OPEN" || created.CI != "PENDING" || created.CanMerge || created.Unresolved != 1 {
		t.Fatalf("PR recovery %+v", created)
	}
	f.expectWrites(t, "push create")
	imported := f.perform(t, domain.PublicationImport, "", "import")
	if imported.Imported != 2 || f.perform(t, domain.PublicationImport, "", "repeat").Imported != 0 {
		t.Fatalf("comments not deduplicated %+v", imported)
	}
	f.write(t, "comments2.json", `{"data":{"node":{"id":"unresolved","isResolved":false,"comments":{"nodes":[{"id":"two","path":"code.go","originalLine":18,"body":"第二条"},{"id":"three","path":"code.go","line":19,"body":"第三条"}],"pageInfo":{"hasNextPage":false}}}}}`)
	if f.perform(t, domain.PublicationImport, "", "append").Imported != 1 {
		t.Fatal("new reply was not imported separately")
	}
	err = f.db.View(f.ctx, func(r domain.Reader) error {
		items, err := r.TaskMessages(f.scope, f.task.ID, 0, 0)
		if err != nil {
			return err
		}
		count := 0
		for _, item := range items {
			m := item.Message
			if !strings.Contains(m.Content, "外部 GitHub") {
				continue
			}
			count++
			if m.SourceKind != domain.SourcePlatform || m.SenderID != domain.Platform || m.TaskID != f.task.ID || m.SubareaID != f.task.ID ||
				strings.Contains(m.Content, "PRIVATE") || strings.Contains(m.Content, "https://") || strings.Contains(m.Content, "marker") {
				t.Fatal("unsafe review content reached task")
			}
			if count == 1 && (!strings.Contains(m.Content, "code.go:17") || !strings.Contains(m.Content, "reviewer") || !strings.Contains(m.Content, "fixture/example #42")) {
				t.Fatal("comment lost source")
			}
		}
		if count != 3 {
			t.Fatalf("expected three review messages, got %d", count)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.WorktreePublication(f.ctx, "other", f.attempt.ID, ""); err == nil {
		t.Fatal("read publication across project")
	}
	if _, err := f.s.WorktreePublication(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationMerge); err == nil {
		t.Fatal("allowed merge with pending checks")
	}
	f.write(t, "threads2.json", `{"data":{"node":{"id":"pr","headRefOid":"`+preview.Head+`","reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}}`)
	f.write(t, "open.json", publicationRepository(preview, "OPEN", "SUCCESS", true))
	ready := f.perform(t, domain.PublicationRefresh, "", "green")
	if !ready.CanMerge || ready.Unresolved != 0 {
		t.Fatalf("expected merge readiness %+v", ready)
	}
	merge := f.preview(t, domain.PublicationMerge)
	if _, err := f.s.PublishWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationInput{Action: domain.PublicationMerge, Confirmation: create.Confirmation}, key("wrong")); !errors.Is(err, domain.Conflict) {
		t.Fatal("cross-action confirmation succeeded")
	}
	f.write(t, "open.json", publicationRepository(preview, "OPEN", "FAILURE", true))
	failed := f.perform(t, domain.PublicationMerge, merge.Confirmation, "ci-changed")
	if failed.Status != "failed" || failed.CanMerge || failed.CI != "FAILURE" {
		t.Fatalf("merge ignored CI drift %+v", failed)
	}
	f.expectWrites(t, "push create")
	f.write(t, "open.json", publicationRepository(preview, "OPEN", "SUCCESS", true))
	f.perform(t, domain.PublicationRefresh, "", "green-again")
	merge = f.preview(t, domain.PublicationMerge)
	merged := f.perform(t, domain.PublicationMerge, merge.Confirmation, "merge")
	if merged.Status != "succeeded" || merged.PRState != "MERGED" || merged.CanMerge {
		t.Fatalf("merge %+v", merged)
	}
	f.expectWrites(t, "push create merge")
}

func TestPublicationAfterApplyPinsReceiptAndRejectsBranchCollisions(t *testing.T) {
	f := newPublicationFixture(t)
	review, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.WorktreeReviewQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.WorktreeApplyInput{Revision: review.Revision}, key("apply")); err != nil {
		t.Fatal(err)
	}
	receipt := f.runGit(t, f.source, "rev-parse", "HEAD")
	publicationFile(t, filepath.Join(f.source, "separate.txt"), "unrelated")
	f.runGit(t, f.source, "add", "separate.txt")
	f.runGit(t, f.source, "commit", "-qm", "other work")
	local := f.runGit(t, f.source, "rev-parse", "HEAD")
	preview := f.preview(t, domain.PublicationPush)
	if preview.Head != receipt || receipt == local {
		t.Fatal("did not bind the exact applied commit")
	}
	f.remote(t, preview)
	initial := publicationRepository(preview, "", "", false)
	for i, unsafe := range []string{
		strings.Replace(initial, `"name":"main"`, `"name":"`+preview.Branch+`"`, 1),
		strings.Replace(initial, `"source":null`, `"source":{"target":{"oid":"`+preview.Parent+`"}}`, 1),
		strings.Replace(initial, preview.Parent, strings.Repeat("a", 40), 1),
		strings.Replace(initial, `"data":`, `"errors":[{"message":"ghp_fixturePRIVATE123"}],"data":`, 1),
	} {
		f.write(t, "initial.json", unsafe)
		candidate := f.preview(t, domain.PublicationPush)
		result := f.perform(t, domain.PublicationPush, candidate.Confirmation, fmt.Sprintf("blocked-%d", i))
		if result.Status != "failed" || result.PublishedHead != "" || strings.Contains(result.Message, "PRIVATE") {
			t.Fatalf("unsafe remote accepted %+v", result)
		}
		f.expectWrites(t, "")
	}
	f.write(t, "initial.json", initial)
	confirmed := f.preview(t, domain.PublicationPush)
	pushed := f.perform(t, domain.PublicationPush, confirmed.Confirmation, "approved")
	if pushed.Status != "succeeded" || pushed.PublishedHead != receipt || f.runGit(t, f.source, "rev-parse", "HEAD") != local {
		t.Fatalf("wrong applied result %+v", pushed)
	}
	f.expectWrites(t, "push")
}

type interruptedPublicationStore struct{ domain.Store }
type interruptedPublicationTx struct{ domain.Transaction }

func (s interruptedPublicationStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error { return fn(interruptedPublicationTx{tx}) })
}

func (tx interruptedPublicationTx) SaveWorktreePublication(p domain.WorktreePublication) error {
	if p.Status == "succeeded" {
		return domain.Unavailable
	}
	return tx.Transaction.SaveWorktreePublication(p)
}

func TestPublicationGrantRevocationAndInterruptedPush(t *testing.T) {
	f := newPublicationFixture(t)
	preview := f.preview(t, domain.PublicationPush)
	f.remote(t, preview)
	grant := func(r domain.Reader, p domain.WorktreePublication) error {
		if p.Action != domain.PublicationPush || p.Scope != f.scope || p.TaskID != f.task.ID || p.Repository != preview.Repository || p.Head != preview.Head {
			return domain.Forbidden
		}
		return nil
	}
	if _, err := f.s.PublishGrantedWorktreeForTest(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationMerge, key("merge"), grant); !errors.Is(err, domain.Forbidden) {
		t.Fatal("prompt attempted a merge")
	}
	revoked, err := f.s.PublishGrantedWorktreeForTest(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationPush, key("revoke"), func(r domain.Reader, p domain.WorktreePublication) error {
		if current, err := r.WorktreePublication(p.Scope, p.TaskID, p.RepositoryKey); err == nil && current.Status == "pending" {
			return domain.Forbidden
		}
		return grant(r, p)
	})
	if err != nil || revoked.Status != "failed" {
		t.Fatalf("revocation %+v %v", revoked, err)
	}
	f.expectWrites(t, "")
	service, err := platform.New(f.serviceConfig, interruptedPublicationStore{f.db}, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.PublishGrantedWorktreeForTest(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationPush, key("bound-push"), grant)
	if !errors.Is(err, domain.Unavailable) {
		t.Fatalf("receipt loss not simulated %v", err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	f.expectWrites(t, "push")
	pending := f.preview(t, "")
	if pending.Status != "pending" || pending.Head != preview.Head || pending.PublishedHead != "" {
		t.Fatalf("unconfirmed result %+v", pending)
	}
	recovered, err := f.s.PublishGrantedWorktreeForTest(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationPush, key("bound-push"), grant)
	if err != nil || recovered.Status != "succeeded" || recovered.PublishedHead != preview.Head {
		t.Fatalf("retry failed %+v %v", recovered, err)
	}
	f.expectWrites(t, "push")
}

func TestPublicationNewAttemptAfterFailedPreflight(t *testing.T) {
	f := newPublicationFixture(t)
	first := f.preview(t, domain.PublicationPush)
	f.remote(t, first)
	f.write(t, "fail", "")
	failed := f.perform(t, domain.PublicationPush, first.Confirmation, "offline")
	if failed.Status != "failed" || failed.Version == 0 {
		t.Fatalf("missing failed preflight %+v", failed)
	}
	if err := os.Remove(filepath.Join(f.commands, "fail")); err != nil {
		t.Fatal(err)
	}
	f.expectWrites(t, "")
	f.runGit(t, f.source, "remote", "set-url", "origin", "https://github.com/acme/task-manager.git")
	corrected := f.preview(t, domain.PublicationPush)
	if corrected.Repository != "acme/task-manager" || corrected.Confirmation == first.Confirmation {
		t.Fatal("new origin did not require fresh confirmation")
	}
	if _, err := f.s.PublishWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationInput{Action: domain.PublicationPush, Confirmation: first.Confirmation}, key("old-target")); !errors.Is(err, domain.Conflict) {
		t.Fatal("old confirmation crossed repositories")
	}
	if _, err := f.s.PublishGrantedWorktreeForTest(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationPush, key("old-grant"), func(domain.Reader, domain.WorktreePublication) error { return nil }); !errors.Is(err, domain.Forbidden) {
		t.Fatal("prompt crossed repositories")
	}
	f.expectWrites(t, "")
	f.runGit(t, f.source, "remote", "set-url", "origin", "https://github.com/fixture/example.git")
	prior := failed.WorktreePublication
	prior.AttemptID = "previous"
	prior.Head = strings.Repeat("a", 40)
	prior.Revision = strings.Repeat("b", 64)
	save := func(record domain.WorktreePublication) {
		t.Helper()
		prior.Version++
		record.Version = prior.Version
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveWorktreePublication(record) }); err != nil {
			t.Fatal(err)
		}
	}
	for _, change := range []func(*domain.WorktreePublication){
		func(p *domain.WorktreePublication) { p.Status = "pending" },
		func(p *domain.WorktreePublication) { p.Status = "uncertain" },
		func(p *domain.WorktreePublication) { p.Repository = "other/repo"; p.PreflightOnly = false },
		func(p *domain.WorktreePublication) { p.RemoteHead = strings.Repeat("c", 40) },
		func(p *domain.WorktreePublication) { p.PublishedHead = p.Head },
	} {
		blocked := prior
		change(&blocked)
		save(blocked)
		if _, err := f.s.WorktreePublication(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationPush); !errors.Is(err, domain.Conflict) {
			t.Fatalf("unsafe attempt rebound %+v %v", blocked, err)
		}
	}
	prior.Base = "obsolete"
	prior.Repository = "acme/disk-utils"
	save(prior)
	next := f.preview(t, domain.PublicationPush)
	if next.Repository != first.Repository || next.Base != first.Base || next.AttemptID != f.attempt.ID || next.Head != first.Head || next.Revision != first.Revision || next.Confirmation == first.Confirmation {
		t.Fatal("new preview did not bind the latest sealed attempt")
	}
	result := f.perform(t, domain.PublicationPush, next.Confirmation, "retry")
	if result.Status != "succeeded" || result.PublishedHead != next.Head {
		t.Fatalf("retry failed %+v", result)
	}
	f.expectWrites(t, "push")
}

func TestPublicationStaleReceipt(t *testing.T) {
	f := newPublicationFixture(t)
	p := f.preview(t, domain.PublicationPush)
	f.remote(t, p)
	open := publicationRepository(p, "OPEN", "SUCCESS", true)
	f.write(t, "open.json", open)
	f.write(t, "threads2.json", `{"data":{"node":{"id":"pr","headRefOid":"`+p.Head+`","reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}}`)
	for _, tc := range []struct {
		action              domain.PublicationAction
		fault, stale, state string
	}{
		{domain.PublicationPush, "lose-push", publicationRepository(p, "", "", false), ""},
		{domain.PublicationCreate, "lose-receipt", publicationRepository(p, "", "", true), "OPEN"},
		{domain.PublicationMerge, "lose-merge", open, "MERGED"},
	} {
		id := string(tc.action)
		f.write(t, tc.fault, "")
		f.write(t, "stale.json", tc.stale)
		preview := f.preview(t, tc.action)
		lost := f.perform(t, tc.action, preview.Confirmation, id)
		if lost.Status != "uncertain" || lost.PreflightOnly || lost.CanMerge {
			t.Errorf("%s: unconfirmed write reported as %s", id, lost.Status)
		}
		if replay := f.perform(t, tc.action, preview.Confirmation, id); replay.Version != lost.Version {
			t.Errorf("%s: same key changed receipt", id)
		}
		if stale := f.perform(t, domain.PublicationRefresh, "", id+"-stale"); stale.Status != "uncertain" || stale.CanMerge {
			t.Errorf("%s: stale refresh reported as %s", id, stale.Status)
		}
		if tc.action == domain.PublicationCreate {
			retry := f.preview(t, tc.action)
			if got := f.perform(t, tc.action, retry.Confirmation, "retry"); got.Status != "uncertain" {
				t.Errorf("manual retry lost the uncertain receipt: %s", got.Status)
			}
		}
		if err := os.Remove(filepath.Join(f.commands, "fail")); err != nil {
			t.Fatal(err)
		}
		verified := f.perform(t, domain.PublicationRefresh, "", id+"-verified")
		if verified.Status != "succeeded" || verified.PublishedHead != p.Head || verified.PRState != tc.state || tc.state != "" && verified.PullRequest != 42 {
			t.Fatalf("%s: remote evidence not recognized: %s/%s #%d", id, verified.Status, verified.PRState, verified.PullRequest)
		}
	}
	f.expectWrites(t, "push create merge")
}

func TestPublicationLegacyReceipt(t *testing.T) {
	for _, mode := range []string{"matching", "different-seal", "missing-receipt"} {
		t.Run(mode, func(t *testing.T) {
			f := newPublicationFixture(t)
			push := f.preview(t, domain.PublicationPush)
			f.remote(t, push)
			f.perform(t, domain.PublicationPush, push.Confirmation, "push")
			create := f.preview(t, domain.PublicationCreate)
			f.write(t, "lose-receipt", "")
			legacy := f.perform(t, domain.PublicationCreate, create.Confirmation, "create").WorktreePublication
			if legacy.Action != domain.PublicationCreate || legacy.Status != "uncertain" || legacy.PullRequest != 0 {
				t.Fatal("missing interrupted PR creation")
			}
			legacy.Action = domain.PublicationRefresh
			if mode == "different-seal" {
				legacy.Revision = strings.Repeat("a", 64)
			}
			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
				for _, id := range []string{"first-refresh", "last-refresh"} {
					legacy.Version++
					legacy.UpdatedAt = time.Now().UTC()
					if err := tx.SaveWorktreePublication(legacy); err != nil {
						return err
					}
					if mode == "missing-receipt" && id == "first-refresh" {
						continue
					}
					m := key(id)
					k := domain.IdempotencyRecord{Operation: "publish_worktree:" + string(legacy.AttemptID), ActorID: domain.LocalUser,
						ScopeID: legacy.ProjectID, Key: m.Key, PayloadSHA256: m.PayloadSHA256, CreatedAt: legacy.UpdatedAt}
					if _, err := tx.ReserveIdempotency(k); err != nil {
						return err
					}
					raw, err := json.Marshal(domain.PublicationView{WorktreePublication: legacy})
					if err != nil {
						return err
					}
					k.Result = raw
					if err := tx.CompleteIdempotency(k); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			f.restart(t, f.db)
			f.write(t, "stale.json", publicationRepository(push, "", "", true))
			if stale := f.perform(t, domain.PublicationRefresh, "", "stale"); stale.Status != "uncertain" || stale.PullRequest != 0 {
				t.Fatal("branch alone confirmed a legacy PR creation")
			}
			if err := os.Remove(filepath.Join(f.commands, "fail")); err != nil {
				t.Fatal(err)
			}
			want := "uncertain"
			if mode == "matching" {
				want = "succeeded"
			}
			got := f.perform(t, domain.PublicationRefresh, "", "observe")
			if got.Status != want || got.PullRequest != 42 || got.PublishedHead != push.Head {
				t.Errorf("legacy receipt after observing PR #%d: got %s, want %s", got.PullRequest, got.Status, want)
			}
			f.expectWrites(t, "push create")
		})
	}
}
