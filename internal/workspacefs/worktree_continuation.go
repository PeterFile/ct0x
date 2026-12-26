package workspacefs

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
)

type WorktreeContinuation struct {
	base, tree, branch, sourceHead string
	pack                           *os.File
}

func (diff WorktreeDiff) Continuation(scratch, branch string) (*WorktreeContinuation, error) {
	f, err := os.CreateTemp(scratch, ".worktree-")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	cmd := diff.command("pack-objects", "--stdout", "--revs", "--no-sparse", "--quiet")
	cmd.Stdin = strings.NewReader(diff.tree + "\n^" + diff.base + "\n")
	if err := runWorktreeGit(cmd, struct{ io.Writer }{f}); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return &WorktreeContinuation{base: diff.base, tree: diff.tree, branch: branch, sourceHead: diff.base, pack: f}, nil
}

func (c *WorktreeContinuation) SourceHead() string {
	return c.sourceHead
}

func (c *WorktreeContinuation) checkSource(ctx context.Context, source, base string) error {
	if c.base != base {
		return ErrWorktreeReviewChanged
	}
	_, err := checkApplyTarget(ctx, source, c.branch, c.sourceHead)
	return err
}

func (c *WorktreeContinuation) Close() error {
	return c.pack.Close()
}

func (c *WorktreeContinuation) unpack(base string, command func(...string) *exec.Cmd) error {
	if c.base != base {
		return ErrWorktreeReviewChanged
	}
	if _, err := c.pack.Seek(0, io.SeekStart); err != nil {
		return err
	}
	cmd := command("unpack-objects", "--strict", "-q")
	cmd.Stdin = struct{ io.Reader }{c.pack}
	return runWorktreeGit(cmd, io.Discard)
}

func (c *WorktreeContinuation) restore(base string, command func(...string) *exec.Cmd) error {
	if err := c.unpack(base, command); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"read-tree", base},
		{"update-index", "--refresh"},
		{"read-tree", "-m", "-u", base, c.tree},
		{"read-tree", base},
		{"add", "-A", "--", "."},
	} {
		if _, err := worktreeGitResult(command(args...)); err != nil {
			return err
		}
	}
	tree, err := worktreeGitResult(command("write-tree"))
	if err != nil || strings.TrimSpace(tree) != c.tree {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	return nil
}

func (diff WorktreeDiff) Since(c *WorktreeContinuation) (WorktreeDiff, error) {
	if err := c.unpack(diff.base, diff.command); err != nil {
		return WorktreeDiff{}, err
	}
	diff.base = c.tree
	return diff, nil
}
