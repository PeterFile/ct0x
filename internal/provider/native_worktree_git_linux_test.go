package provider

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func nativeLinkedGitFixture(t *testing.T, source, format string) (string, *domain.NativeWorktreeGit, string) {
	t.Helper()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "core.hooksPath=/dev/null", "-C", source}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + source, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_OPTIONAL_LOCKS=0", "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
			"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("could not create the linked Git fixture: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	const file = "git-fixture.txt"
	fixtureFile := filepath.Join(source, file)
	if err := os.WriteFile(fixtureFile, []byte("baseline\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("init", "--template=", "--object-format="+format, "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(source, "old-fixture.txt"), []byte("synthetic historical content\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", ".")
	git("commit", "-qm", "Historical fixture")
	older := git("rev-parse", "HEAD")
	git("rm", "-q", "--", "old-fixture.txt")
	git("commit", "-qm", "Authorized fixture base")
	git("remote", "add", "origin", "https://fixture:host-git-canary@example.invalid/source.git")
	base := git("rev-parse", "HEAD")
	config := filepath.Join(source, ".git", "config")
	configBytes, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	privateParent := filepath.Join(filepath.Dir(source), "linked-worktrees")
	if err := os.Mkdir(privateParent, 0700); err != nil {
		t.Fatal(err)
	}
	worktree, err := workspacefs.CreateWorktree(t.Context(), source, privateParent, "native-git-fixture", base)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(worktree.Path, ".git")
	markerBytes, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for path, want := range map[string][]byte{config: configBytes, marker: markerBytes, fixtureFile: []byte("baseline\n")} {
			if contents, err := os.ReadFile(path); err != nil || !bytes.Equal(contents, want) {
				t.Errorf("native Git fixture changed host state at %s: %v", path, err)
			}
		}
	})
	return worktree.Path, &domain.NativeWorktreeGit{SourceRoot: source, BaseCommit: base}, older
}

func nativeWorktreeGitChecks(binding *domain.NativeWorktreeGit, older string) string {
	if binding == nil {
		return ""
	}
	return fmt.Sprintf(`(
		test "$(git rev-parse HEAD)" = %q &&
		test "$(git rev-parse --is-shallow-repository)" = true &&
		! git cat-file -e %q &&
		gitdir="$(git rev-parse --absolute-git-dir)" &&
		test -r "$gitdir/config" &&
		test ! -r %q &&
		! git config --local --get remote.origin.url &&
		printf 'native-worktree-edit\n' >> git-fixture.txt &&
		git status --short | grep -Fx ' M git-fixture.txt' &&
		git diff HEAD -- git-fixture.txt | grep -Fx '+native-worktree-edit' &&
		! git add -- git-fixture.txt &&
		! (printf 'unexpected\n' >> .git) &&
		! mv -- .git .git-replaced &&
		! (printf 'unexpected\n' >> "$gitdir/config")
	) >/dev/null 2>&1 && `, binding.BaseCommit, older, filepath.Join(binding.SourceRoot, ".git", "config"))
}
