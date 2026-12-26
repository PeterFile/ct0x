package platform

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

func TestTrustedRepositorySetupReadsCurrentBytesAndGrant(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	git("commit", "--allow-empty", "-qm", "base")
	s := newSkillScanService(t, t.TempDir(), provider.NewDriverRegistry())
	mutation := func(name string) domain.Mutation { return domain.Mutation{Key: name, PayloadSHA256: hash(name)} }
	project, err := s.CreateProject(ctx, domain.ProjectInput{Name: "项目", RootPath: root}, mutation("create"))
	if err != nil {
		t.Fatal(err)
	}
	id := project.ID
	repos, err := s.ProjectRepositories(ctx, id)
	if err != nil || len(repos) != 1 {
		t.Fatalf("primary: %+v %v", repos, err)
	}
	repo := repos[0]
	read := func(ctx context.Context, base string) ([]byte, error) {
		t.Helper()
		return view(ctx, s, func(r domain.Reader) ([]byte, error) { return s.trustedRepositorySetup(ctx, r, repo, base) })
	}
	none, err := s.RepositorySetup(ctx, id, id)
	if err != nil || none.PreviewID != "" || none.Trusted {
		t.Fatalf("empty: %+v %v", none, err)
	}
	if data, err := read(ctx, none.Commit); err != nil || data != nil {
		t.Fatalf("unexpected command: %q %v", data, err)
	}
	const setup = "echo '版本一'\n"
	file := filepath.Join(root, repo.SetupPath)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, filepath.Join(root, "other.sh")} {
		if err := os.WriteFile(path, []byte(setup), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-qm", "setup")
	p, err := s.RepositorySetup(ctx, id, id)
	if err != nil {
		t.Fatal(err)
	}
	reject := func(base string) {
		t.Helper()
		if data, err := read(ctx, base); err == nil || data != nil {
			t.Fatalf("exposed untrusted script %q %v", data, err)
		}
	}
	reject(p.Commit)
	trust := func(name string) domain.ProjectRepository {
		t.Helper()
		p, err := s.RepositorySetup(ctx, id, id)
		if err != nil {
			t.Fatal(err)
		}
		current, err := s.TrustRepositorySetup(ctx, id, id, domain.RepositorySetupConfirmation{Confirm: true, PreviewID: p.PreviewID, ExpiresAt: p.ExpiresAt}, mutation(name))
		if err != nil {
			t.Fatal(err)
		}
		return current
	}
	trust("trust")
	reject(none.Commit)
	if data, err := read(ctx, p.Commit); err != nil || string(data) != setup {
		t.Fatalf("wrong bytes %q %v", data, err)
	}
	if err := os.WriteFile(file, []byte("echo '变化'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reject(p.Commit)
	git("restore", "--", repo.SetupPath)
	if _, err := s.RevokeRepositorySetup(ctx, id, id, mutation("revoke")); err != nil {
		t.Fatal(err)
	}
	reject(p.Commit)
	current := trust("again")
	other := "other.sh"
	repo, err = s.UpdateProjectRepository(ctx, id, id, domain.ProjectRepositoryUpdate{Revision: current.Revision, SetupPath: &other}, mutation("path"))
	if err != nil || repo.HasTrust {
		t.Fatalf("trust survived path change: %+v %v", repo, err)
	}
	reject(p.Commit)
	trust("other")
	if err := os.Rename(filepath.Join(root, ".git"), filepath.Join(root, "old-git")); err != nil {
		t.Fatal(err)
	}
	git("init", "-q")
	reject(p.Commit)
	if _, err := s.RepositorySetup(ctx, id, id); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("replacement git: %v", err)
	}
}
