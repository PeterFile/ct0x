package workspacefs

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func branchGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := pinnedVerificationGit(t.Context(), dir, append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
	out, err := worktreeGitResult(cmd)
	must(t, err)
	return strings.TrimSuffix(out, "\n")
}

func branchFixture(t *testing.T, format string) (domain.ProjectRepository, string, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	parent, path := filepath.Join(dir, "work"), filepath.Join(dir, "source")
	must(t, os.Mkdir(parent, 0700))
	branchGit(t, dir, "init", "--template=", "--object-format="+format, "-b", "source", path)
	must(t, os.WriteFile(filepath.Join(path, "report.txt"), []byte("base"), 0600))
	branchGit(t, path, "add", "report.txt")
	branchGit(t, path, "commit", "-qm", "base")
	repo := domain.ProjectRepository{RootPath: path, GitCommonPath: filepath.Join(path, ".git")}
	_, repo.ResourceKey, _, err = ResolveRoot(repo.RootPath)
	must(t, err)
	_, repo.GitCommonKey, _, err = ResolveRoot(repo.GitCommonPath)
	must(t, err)
	return repo, parent, branchGit(t, path, "rev-parse", "HEAD")
}

func TestBranchWorktreePreservesEdits(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			repo, parent, base := branchFixture(t, format)
			work, err := CreateBranchWorktree(t.Context(), parent, repo, base)
			must(t, err)
			if work.Path != filepath.Join(parent, "code", "checkout") || work.GitDir != filepath.Join(parent, "code", "repository.git") ||
				!nativeSHA256(work.Identity) || branchGit(t, work.Path, "rev-parse", "HEAD") != base ||
				branchGit(t, work.Path, "status", "--porcelain") != "" {
				t.Fatalf("unexpected checkout: %+v", work)
			}
			index := filepath.Join(work.GitDir, "worktrees", "checkout", "index")
			before := trustedInfo(t, index)
			must(t, os.WriteFile(filepath.Join(work.Path, "report.txt"), []byte("edited"), 0600))
			must(t, os.WriteFile(filepath.Join(work.Path, "draft.txt"), []byte("draft"), 0600))
			if _, err := CreateBranchWorktree(t.Context(), parent, repo, base); err == nil {
				t.Fatal("recreated existing checkout")
			}
			got, err := InspectBranchWorktree(t.Context(), parent, base, work.Identity)
			must(t, err)
			if got != work || !sameFileState(before, trustedInfo(t, index)) || branchGit(t, got.Path, "status", "--porcelain") != " M report.txt\n?? draft.txt" {
				t.Fatalf("lost work: %+v", got)
			}
			writeWorktreeFile(t, work.GitDir, "worktrees/checkout/HEAD", strings.Repeat("a", len(base))+"\n")
			if _, err := InspectBranchWorktree(t.Context(), parent, base, work.Identity); err == nil {
				t.Fatal("accepted substituted HEAD")
			}
		})
	}
}

func TestBranchWorktreeIsolatesHistoryAndParallelEdits(t *testing.T) {
	repo, first, _ := branchFixture(t, "sha1")
	dir := filepath.Dir(first)
	src := func(args ...string) string { return branchGit(t, repo.RootPath, args...) }
	write := func(path, text string) { must(t, os.WriteFile(filepath.Join(repo.RootPath, path), []byte(text), 0600)) }
	read := func(root, path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, path))
		must(t, err)
		return string(data)
	}
	write("gone.txt", "private history")
	src("add", "gone.txt")
	src("commit", "-qm", "old")
	old, gone := src("rev-parse", "HEAD"), src("rev-parse", "HEAD:gone.txt")
	src("tag", "source-only", old)
	src("rm", "-q", "gone.txt")
	write("report.txt", "selected")
	write(".gitattributes", "report.txt filter=fixture\n")
	must(t, os.Mkdir(filepath.Join(repo.RootPath, ".agent-workspace"), 0700))
	probe := filepath.Join(dir, "unexpected")
	script := "#!/bin/sh\ntouch '" + probe + "'\n"
	must(t, os.WriteFile(filepath.Join(repo.RootPath, domain.DefaultRepositorySetupPath), []byte(script), 0700))
	src("add", "-A")
	src("commit", "-qm", "selected")
	base := src("rev-parse", "HEAD")
	write("later.txt", "after")
	src("add", "later.txt")
	src("commit", "-qm", "after")
	after, later := src("rev-parse", "HEAD"), src("rev-parse", "HEAD:later.txt")
	src("replace", base, after)
	src("repack", "-ad")
	write("report.txt", "staged")
	src("add", "report.txt")
	write("report.txt", "dirty")
	write("draft.txt", "source draft")
	src("config", "filter.fixture.smudge", "touch '"+probe+"'")
	src("config", "filter.fixture.clean", "touch '"+probe+"'")
	src("config", "remote.origin.url", "fixture-only")
	src("config", "credential.helper", "fixture-only")
	src("config", "core.hooksPath", dir)
	must(t, os.WriteFile(filepath.Join(dir, "post-checkout"), []byte(script), 0700))
	refs, index, config := src("show-ref"), src("ls-files", "-s"), read(repo.GitCommonPath, "config")
	second := filepath.Join(dir, "second")
	must(t, os.Mkdir(second, 0700))
	works := make([]BranchCheckout, 2)
	parents := []string{first, second}
	for i, parent := range parents {
		work, err := CreateBranchWorktree(t.Context(), parent, repo, base)
		must(t, err)
		works[i] = work
		run := func(args ...string) string { return branchGit(t, work.Path, args...) }
		if run("rev-parse", "--path-format=absolute", "--git-common-dir") != work.GitDir ||
			run("rev-parse", "--absolute-git-dir") != filepath.Join(work.GitDir, "worktrees", "checkout") ||
			run("rev-parse", "--abbrev-ref", "HEAD") != "HEAD" || run("rev-list", "HEAD") != base ||
			run("rev-parse", "--is-shallow-repository") != "true" || run("for-each-ref") != "" || run("remote") != "" ||
			strings.Contains(read(work.GitDir, "config"), "fixture-only") || read(work.Path, "report.txt") != "selected" {
			t.Fatalf("unexpected branch history or checkout: %+v", work)
		}
		for _, oid := range []string{old, gone, after, later} {
			if err := pinnedVerificationGit(t.Context(), work.Path, "cat-file", "-e", oid).Run(); err == nil {
				t.Fatalf("imported unrelated object %s", oid)
			}
		}
		for _, path := range []string{"gone.txt", "later.txt", "draft.txt"} {
			if _, err := os.Lstat(filepath.Join(work.Path, path)); !os.IsNotExist(err) {
				t.Fatalf("imported %s", path)
			}
		}
		must(t, os.WriteFile(filepath.Join(work.Path, "report.txt"), []byte("in progress"), 0600))
		must(t, os.WriteFile(filepath.Join(work.Path, "draft.txt"), []byte("new draft"), 0600))
	}
	if works[0].Identity == works[1].Identity {
		t.Fatal("branches share a physical identity")
	}
	names := []string{"parent", "child"}
	t.Run("parallel", func(t *testing.T) {
		for i, work := range works {
			t.Run(names[i], func(t *testing.T) {
				t.Parallel()
				for _, path := range []string{"report.txt", "draft.txt"} {
					must(t, os.WriteFile(filepath.Join(work.Path, path), []byte(names[i]), 0600))
				}
				branchGit(t, work.Path, "branch", names[i], base)
			})
		}
	})
	for i, work := range works {
		got, err := InspectBranchWorktree(t.Context(), parents[i], base, work.Identity)
		must(t, err)
		if got != work || read(got.Path, "report.txt") != names[i] || read(got.Path, "draft.txt") != names[i] ||
			branchGit(t, got.Path, "for-each-ref", "--format=%(refname)") != "refs/heads/"+names[i] {
			t.Fatalf("branches affected each other: %+v", got)
		}
	}
	if src("show-ref") != refs || src("ls-files", "-s") != index || src("rev-parse", "HEAD") != after ||
		read(repo.GitCommonPath, "config") != config || read(repo.RootPath, "report.txt") != "dirty" || read(repo.RootPath, "draft.txt") != "source draft" {
		t.Fatal("changed source repository")
	}
	if _, err := os.Lstat(probe); !os.IsNotExist(err) {
		t.Fatal("executed repository code")
	}
}

func TestBranchWorktreeRejectsSourceChangesAndExternalObjects(t *testing.T) {
	repo, parent, base := branchFixture(t, "sha1")
	check := func(t *testing.T, source domain.ProjectRepository, commit string) {
		t.Helper()
		if work, err := CreateBranchWorktree(t.Context(), parent, source, commit); err == nil || work != (BranchCheckout{}) {
			t.Fatalf("accepted invalid source: %+v, %v", work, err)
		}
		if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
			t.Fatalf("failed export left files: %v, %v", entries, err)
		}
	}
	for _, commit := range []string{"HEAD", base[:12], strings.Repeat("0", 40), branchGit(t, repo.RootPath, "rev-parse", "HEAD^{tree}")} {
		check(t, repo, commit)
	}
	mismatch := repo
	mismatch.ResourceKey = repo.GitCommonKey
	check(t, mismatch, base)
	mismatch = repo
	mismatch.GitCommonKey = repo.ResourceKey
	check(t, mismatch, base)
	objects := filepath.Join(repo.GitCommonPath, "objects")
	for _, name := range []string{"info/alternates", "info/http-alternates", "pack/source.promisor", "pack/external.idx"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(objects, name)
			if name == "pack/external.idx" {
				must(t, os.Symlink(objects, path))
			} else {
				must(t, os.WriteFile(path, []byte("fixture"), 0600))
			}
			check(t, repo, base)
			must(t, os.Remove(path))
		})
	}
	t.Run("no git", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		check(t, repo, base)
	})
	original := repo.GitCommonPath + "-moved"
	must(t, os.Rename(repo.GitCommonPath, original))
	must(t, os.CopyFS(repo.GitCommonPath, os.DirFS(original)))
	check(t, repo, base)
}

func TestBranchWorktreeChecksLinkedSource(t *testing.T) {
	repo, parent, base := branchFixture(t, "sha1")
	linked := filepath.Join(filepath.Dir(parent), "linked")
	branchGit(t, repo.RootPath, "worktree", "add", "--relative-paths", "--detach", "--", linked, base)
	repo.RootPath = linked
	_, key, _, err := ResolveRoot(linked)
	must(t, err)
	repo.ResourceKey = key
	_, err = CreateBranchWorktree(t.Context(), parent, repo, base)
	must(t, err)
	admin := branchGit(t, linked, "rev-parse", "--absolute-git-dir")
	other := filepath.Join(filepath.Dir(parent), "another")
	must(t, os.Mkdir(other, 0700))
	for _, target := range []string{filepath.Join(parent, ".git"), linked + "/missing/../.git"} {
		writeWorktreeFile(t, admin, "gitdir", target+"\n")
		if _, err := CreateBranchWorktree(t.Context(), other, repo, base); err == nil {
			t.Fatalf("accepted wrong reverse pointer %q", target)
		}
	}
}

func TestBranchWorktreeRejectsReplacedMetadata(t *testing.T) {
	repo, parent, base := branchFixture(t, "sha1")
	work, err := CreateBranchWorktree(t.Context(), parent, repo, base)
	must(t, err)
	check := func(t *testing.T, commit, identity string) {
		t.Helper()
		if got, err := InspectBranchWorktree(t.Context(), parent, commit, identity); err == nil || got != (BranchCheckout{}) {
			t.Fatalf("accepted replaced checkout: %+v, %v", got, err)
		}
	}
	check(t, base, "")
	check(t, base, strings.Repeat("0", 64))
	check(t, strings.Repeat("0", 40), work.Identity)
	draft := filepath.Join(work.Path, "draft.txt")
	must(t, os.WriteFile(draft, []byte("user draft"), 0600))
	for _, name := range []string{"checkout", "repository.git", "repository.git/worktrees/checkout", "repository.git/objects"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(parent, "code", name)
			moved := filepath.Join(parent, "moved")
			must(t, os.Rename(path, moved))
			must(t, os.CopyFS(path, os.DirFS(moved)))
			must(t, os.Chmod(path, 0700))
			check(t, base, work.Identity)
			must(t, os.RemoveAll(path))
			must(t, os.Rename(moved, path))
		})
	}
	for _, name := range []string{"hooks/post-checkout", "objects/info/alternates", "config.worktree", "refs/replace/" + base} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(work.GitDir, name)
			must(t, os.MkdirAll(filepath.Dir(path), 0700))
			must(t, os.WriteFile(path, []byte(base+"\n"), 0600))
			check(t, base, work.Identity)
			must(t, os.Remove(path))
			if name == "hooks/post-checkout" || strings.HasPrefix(name, "refs/replace/") {
				must(t, os.Remove(filepath.Dir(path)))
			}
		})
	}
	_, err = InspectBranchWorktree(t.Context(), parent, base, work.Identity)
	must(t, err)
	marker := filepath.Join(work.Path, ".git")
	data, err := os.ReadFile(marker)
	must(t, err)
	mode := trustedInfo(t, marker).Mode().Perm()
	must(t, os.Rename(marker, filepath.Join(parent, "saved")))
	must(t, os.WriteFile(marker, data, mode))
	check(t, base, work.Identity)
	if got, err := os.ReadFile(draft); err != nil || string(got) != "user draft" {
		t.Fatalf("inspect disturbed draft: %q, %v", got, err)
	}
}

func TestBranchWorktreeNeverReplacesDestination(t *testing.T) {
	repo, parent, base := branchFixture(t, "sha1")
	code := filepath.Join(parent, "code")
	must(t, os.Mkdir(code, 0700))
	before := trustedInfo(t, code)
	if _, err := CreateBranchWorktree(t.Context(), parent, repo, base); err == nil || !os.SameFile(before, trustedInfo(t, code)) {
		t.Fatal("replaced existing empty directory")
	}
	must(t, os.Remove(code))
	type result struct {
		work BranchCheckout
		err  error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			work, err := CreateBranchWorktree(t.Context(), parent, repo, base)
			results <- result{work, err}
		}()
	}
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || b.err == nil {
		t.Fatalf("concurrent publishers: %+v, %+v", a, b)
	}
	got, err := InspectBranchWorktree(t.Context(), parent, base, a.work.Identity)
	must(t, err)
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 1 || got != a.work {
		t.Fatalf("unexpected published tree: %v, %v, %+v", entries, err, got)
	}
}

func TestBranchWorktreeRejectsUnsafeTrees(t *testing.T) {
	repo, parent, base := branchFixture(t, "sha1")
	src := func(args ...string) string { return branchGit(t, repo.RootPath, args...) }
	tree := func(mode, name, oid string) string {
		t.Helper()
		data, err := hex.DecodeString(oid)
		must(t, err)
		cmd := pinnedVerificationGit(t.Context(), repo.RootPath, "hash-object", "-w", "-t", "tree", "--stdin", "--literally")
		cmd.Stdin = strings.NewReader(mode + " " + name + "\x00" + string(data))
		out, err := worktreeGitResult(cmd)
		must(t, err)
		return strings.TrimSpace(out)
	}
	blob := src("rev-parse", "HEAD:report.txt")
	must(t, os.Symlink("../source/report.txt", filepath.Join(repo.RootPath, "escape")))
	src("add", "escape")
	for name, oid := range map[string]string{
		"embedded marker":  tree("40000", "nested", tree("100644", ".GiT", blob)),
		"gitlink":          tree("160000", "module", base),
		"escaping symlink": src("write-tree"),
	} {
		t.Run(name, func(t *testing.T) {
			commit := src("commit-tree", oid, "-m", "fixture")
			if _, err := CreateBranchWorktree(t.Context(), parent, repo, commit); err == nil {
				t.Fatal("accepted unsafe tree")
			}
			if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
				t.Fatalf("left files after rejected checkout: %v, %v", entries, err)
			}
		})
	}
}

func TestBranchWorktreeRejectsHiddenEdits(t *testing.T) {
	for _, flag := range []string{"assume-unchanged", "skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			repo, parent, base := branchFixture(t, "sha1")
			work, err := CreateBranchWorktree(t.Context(), parent, repo, base)
			must(t, err)
			run := func(args ...string) string { return branchGit(t, work.Path, args...) }
			inspect := func() (BranchCheckout, error) {
				return InspectBranchWorktree(t.Context(), parent, base, work.Identity)
			}
			run("update-index", "--refresh")
			writeWorktreeFile(t, work.Path, "report.txt", "my changes")
			writeWorktreeFile(t, work.Path, "draft.txt", "draft")
			if status := run("status", "--porcelain"); status != " M report.txt\n?? draft.txt" {
				t.Fatalf("edits not visible before setting flag: %q", status)
			}
			if got, err := inspect(); err != nil || got != work {
				t.Fatalf("rejected normal edits after index refresh: %+v, %v", got, err)
			}
			run("update-index", "--"+flag, "report.txt")
			if status := run("status", "--porcelain"); status != "?? draft.txt" {
				t.Fatalf("flag did not hide tracked changes: %q", status)
			}
			if got, err := inspect(); err == nil || got != (BranchCheckout{}) {
				t.Fatalf("accepted tracked edits hidden by %s", flag)
			}
			for name, want := range map[string]string{"report.txt": "my changes", "draft.txt": "draft"} {
				if data, err := os.ReadFile(filepath.Join(work.Path, name)); err != nil || string(data) != want {
					t.Fatalf("lost %s after rejecting checkout: %q, %v", name, data, err)
				}
			}
			run("update-index", "--no-"+flag, "report.txt")
			if got, err := inspect(); err != nil || got != work {
				t.Fatalf("could not resume after clearing flag: %+v, %v", got, err)
			}
			run("add", "report.txt")
			if got, err := inspect(); err == nil || got != (BranchCheckout{}) {
				t.Fatal("accepted index with staged changes")
			}
		})
	}
}
