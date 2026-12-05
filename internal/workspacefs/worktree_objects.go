//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type worktreeObjectStage struct {
	path      string
	dir       string
	alternate string
	changed   bool
}

var gitAlternatePathEscapes = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)

func newWorktreeObjectStage(ctx context.Context, path string) (*worktreeObjectStage, error) {
	objects, err := git(ctx, path, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	alternate, _, _, err := ResolveRoot(strings.TrimSuffix(objects, "\n"))
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(path)
	if info, err := os.Lstat(parent); err != nil || !privateStageDir(info) {
		return nil, errors.Join(ErrRootChanged, err)
	}
	dir, err := os.MkdirTemp(parent, ".review-")
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(filepath.Join(dir, "objects"), 0700); err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	return &worktreeObjectStage{path: path, dir: dir, alternate: `"` + gitAlternatePathEscapes.Replace(alternate) + `"`}, nil
}

func (s *worktreeObjectStage) close() error {
	return os.RemoveAll(s.dir)
}

func (s *worktreeObjectStage) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := worktreeGitCommand(ctx, s.path, filepath.Join(s.dir, "index"), args...)
	cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+filepath.Join(s.dir, "objects"),
		"GIT_ALTERNATE_OBJECT_DIRECTORIES="+s.alternate)
	return cmd
}

func (s *worktreeObjectStage) git(ctx context.Context, args ...string) (string, error) {
	return worktreeGitResult(s.command(ctx, args...))
}

func (s *worktreeObjectStage) promote(ctx context.Context, tree string) error {
	file, err := os.CreateTemp(s.dir, "approved.pack-")
	if err != nil {
		return err
	}
	defer file.Close()
	pack := s.command(ctx, "pack-objects", "--stdout", "--revs", "--local", "--no-sparse", "--quiet")
	pack.Stdin = strings.NewReader(tree + "\n")
	if err := runWorktreeGit(pack, file); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	unpack := worktreeGitCommand(ctx, s.path, "", "unpack-objects", "-q")
	unpack.Stdin = file
	if err := runWorktreeGit(unpack, io.Discard); err != nil {
		return err
	}
	verify := worktreeGitCommand(ctx, s.path, "", "rev-list", "--quiet", "--objects", "--no-object-names", "--missing=error", tree)
	return runWorktreeGit(verify, io.Discard)
}
