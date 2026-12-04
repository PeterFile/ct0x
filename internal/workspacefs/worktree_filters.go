//go:build unix

package workspacefs

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

var ErrWorktreeLFS = fmt.Errorf("%w：工作树路径启用了 Git LFS", ErrWorktreeFilters)

func checkWorktreePathLFS(ctx context.Context, path, tree string) error {
	return checkWorktreeLFS(func(args ...string) *exec.Cmd {
		return worktreeGitCommand(ctx, path, "", args...)
	}, tree)
}

func checkWorktreeLFS(command func(...string) *exec.Cmd, tree string) error {
	paths := []string{"ls-files", "--cached", "--others", "--exclude-standard", "-z", "--"}
	attributes := []string{"check-attr", "-z", "--stdin", "filter"}
	if tree != "" {
		if !commitID.MatchString(tree) {
			return ErrRootChanged
		}
		paths = []string{"ls-tree", "-rz", "--full-tree", "--name-only", tree, "--"}
		attributes = []string{"check-attr", "--source=" + tree, "-z", "--stdin", "filter"}
	}
	list := command(paths...)
	stderr := gitOutput{limit: 16 * 1024}
	list.Stderr = &stderr
	input, err := list.StdoutPipe()
	if err != nil {
		return err
	}
	if err := list.Start(); err != nil {
		input.Close()
		return err
	}
	check := command(attributes...)
	check.Stdin = input
	var result worktreeLFSAttributes
	checkErr := runWorktreeGit(check, &result)
	input.Close()
	listErr := list.Wait()
	if checkErr != nil {
		return checkErr
	}
	if listErr != nil {
		return fmt.Errorf("Git 工作树路径枚举失败：%s：%w", strings.TrimSpace(stderr.buffer.String()), listErr)
	}
	if result.field != 0 || result.partial {
		return ErrRootChanged
	}
	if result.matched {
		return ErrWorktreeLFS
	}
	return nil
}

type worktreeLFSAttributes struct {
	field   int
	value   [3]byte
	length  int
	partial bool
	matched bool
}

func (a *worktreeLFSAttributes) Write(data []byte) (int, error) {
	for _, b := range data {
		if b == 0 {
			if a.field == 2 && a.length == len(a.value) && a.value == [3]byte{'l', 'f', 's'} {
				a.matched = true
			}
			a.field = (a.field + 1) % 3
			a.length = 0
			a.partial = false
			continue
		}
		a.partial = true
		if a.field == 2 && a.length <= len(a.value) {
			if a.length < len(a.value) {
				a.value[a.length] = b
			}
			a.length++
		}
	}
	return len(data), nil
}
