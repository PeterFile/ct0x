package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestPublicationGitIsolatesCommitAndPreservesReview(t *testing.T) {
	ctx := t.Context()
	source, private := reviewRepository(t)
	reviewGit(t, source, "remote", "add", "origin", "git@github.com:example/repo.git")
	base := reviewGit(t, source, "rev-parse", "HEAD")
	worktree, err := CreateWorktree(ctx, source, private, "attempt", base)
	must(t, err)
	writeWorktreeFile(t, worktree.Path, "feature.txt", "new")
	writeWorktreeFile(t, source, "draft.txt", "unrelated")
	trace := filepath.Join(private, "trace")
	hooks := filepath.Join(private, "hooks")
	must(t, os.Mkdir(hooks, 0700))
	for _, hook := range []string{"pre-push", "reference-transaction", "post-index-change"} {
		must(t, os.WriteFile(filepath.Join(hooks, hook), []byte("#!/bin/sh\ntouch "+trace+"\nexit 1\n"), 0700))
	}
	reviewGit(t, source, "config", "core.hooksPath", hooks)
	reviewGit(t, source, "config", "credential.helper", "!touch "+trace)
	at := time.Now()
	p := domain.WorktreePublication{TaskID: "task", Branch: "worktree/task", Base: "source", Parent: base}
	for n := range 2 {
		g, err := OpenPublicationGit(ctx, private, source)
		must(t, err)
		defer g.Close()
		if g.Repository != "example/repo" || g.Key == "" {
			t.Fatal("missing remote binding")
		}
		p.Repository, p.RepositoryKey = g.Repository, g.Key
		var head string
		preview, err := VisitWorktreeDiff(g.LocalContext(ctx), source, private, "attempt", worktree, func(preview WorktreePreview, diff WorktreeDiff) error {
			var err error
			head, err = g.Prepare(ctx, diff, at, "测试发布")
			return err
		})
		must(t, err)
		if n == 0 {
			p.Head, p.Tree = head, preview.Tree
			assertMissingWorktreeObject(t, source, p.Head)
			continue
		}
		if head != p.Head || preview.Tree != p.Tree {
			t.Fatal("repeated preview drifted")
		}
		must(t, g.Pin(ctx, p))
		must(t, g.Pin(ctx, p))
		if got := reviewGit(t, source, "rev-parse", "refs/agent-workspace/publications/task/"+p.Head); got != p.Head {
			t.Fatalf("wrong publication ref %s", got)
		}
		if text := reviewGit(t, source, "show", p.Head+":feature.txt"); text != "new" {
			t.Fatal("lost worktree edits")
		}
		if text := reviewGit(t, source, "ls-tree", "--name-only", p.Head); strings.Contains(text, "draft") {
			t.Fatal("included local draft")
		}
		if reviewGit(t, source, "rev-parse", "HEAD") != base || reviewGit(t, source, "status", "--porcelain") != "?? draft.txt" {
			t.Fatal("modified source checkout")
		}
		if value := reviewGit(t, source, "for-each-ref", "--format=%(refname)", "refs/agent-workspace/worktree-review/"); value != "" {
			t.Fatalf("reserved local merge ref %s", value)
		}
		reviewGit(t, source, "config", "remote.origin.pushurl", "https://github.com/other/untrusted")
		if !errors.Is(g.CheckOrigin(ctx), ErrPublicationOrigin) {
			t.Fatal("ignored separate pushurl")
		}
	}
	if _, err := os.Stat(trace); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("executed a repository command")
	}
}

func TestPublicationOriginValidation(t *testing.T) {
	for _, value := range []string{"https://github.com/group/repo.git", "ssh://git@github.com/group/repo", "git@github.com:group/repo.git"} {
		if got, err := githubOrigin(value); err != nil || got != "group/repo" {
			t.Errorf("rejected supported origin %s", value)
		}
	}
	for _, value := range []string{"https://user:fixture@github.com/group/repo", "https://github.com.evil.invalid/group/repo", "https://github.com/group/..", "https://github.com/group/repo?token=fixture", "git@evil.invalid:group/repo", "https://github.com/group/repo\x00https://github.com/group/other", "https://github.com/group/repo#frag", "ext::touch fixture", "file:///tmp/repo"} {
		if _, err := githubOrigin(value); err == nil {
			t.Fatal("accepted untrusted origin")
		}
	}
}

func TestPublicationGitHubHelperKeepsHostHomeOutOfGit(t *testing.T) {
	source, private := reviewRepository(t)
	reviewGit(t, source, "remote", "add", "origin", "https://github.com/example/repo.git")
	g, err := OpenPublicationGit(t.Context(), private, source)
	must(t, err)
	defer g.Close()
	home := filepath.Join(private, "host home")
	bin := filepath.Join(private, "tools ' env")
	must(t, os.Mkdir(home, 0700))
	must(t, os.Mkdir(bin, 0700))
	t.Setenv("HOME", home)
	t.Setenv("GH_CONFIG_DIR", home)
	t.Setenv("GH_TOKEN", "untrusted")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	must(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(`#!/bin/sh
set -eu
test "$HOME" = "$GH_CONFIG_DIR"
test -z "${GH_TOKEN-}"
case "$*" in
"auth git-credential get") touch "$HOME/helper"; printf 'username=fixture\npassword=fixture\n';;
"api graphql --hostname github.com --method POST --input -") touch "$HOME/graphql"; printf '{}';;
*) exit 1;;
esac
`), 0700))
	cli, err := g.githubEnv()
	must(t, err)
	if cli.binary != filepath.Join(bin, "gh") {
		t.Fatal("helper resolved outside fixture")
	}
	_, err = g.GraphQL(t.Context(), strings.NewReader("{}"))
	must(t, err)
	t.Setenv("PATH", "/bin:/usr/bin")
	cmd := g.authenticatedGit(t.Context(), cli, "credential", "fill")
	cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\n\n")
	if !strings.Contains(strings.Join(cmd.Env, "\n"), "\nHOME="+g.stage+"\n") {
		t.Fatal("Git must use private HOME")
	}
	must(t, cmd.Run())
	for _, name := range []string{"helper", "graphql"} {
		if _, err := os.Stat(filepath.Join(home, name)); err != nil {
			t.Fatal("gh did not receive host HOME", err)
		}
	}
}
