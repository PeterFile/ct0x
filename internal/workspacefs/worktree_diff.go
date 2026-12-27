//go:build unix

package workspacefs

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const (
	worktreeFilePageSize  = 40
	worktreePatchPageSize = 256 * 1024
)

type WorktreeDiff struct {
	base, tree string
	command    func(...string) *exec.Cmd
}

var patchPathEscape = strings.NewReplacer(
	`\`, `\\`, `[`, `\[`, `]`, `\]`, `*`, `\*`, `?`, `\?`, `!`, `\!`, `^`, `\^`,
)

func patchPathspec(path string) string {
	last := len(path) - 1
	return ":(top,glob)" + patchPathEscape.Replace(path[:last]) + "[" + patchPathEscape.Replace(path[last:]) + "]"
}

type worktreeChange struct {
	code          byte
	oldPath, path string
}

func (diff WorktreeDiff) walkChanges(renames bool, visit func(worktreeChange)) error {
	renameOption := "--no-renames"
	if renames {
		renameOption = "--find-renames"
	}
	cmd := diff.command("diff", "-O/dev/null", "--raw", "-z", renameOption, "--no-ext-diff", "--no-textconv",
		"--ignore-submodules=none", diff.base, diff.tree, "--")
	stderr := gitOutput{limit: 16 * 1024}
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		stdout.Close()
		return err
	}
	parseErr := readWorktreeChanges(bufio.NewReader(stdout), visit)
	stdout.Close()
	if err := cmd.Wait(); err != nil && parseErr == nil {
		return fmt.Errorf("Git 工作树操作失败：%s：%w", strings.TrimSpace(stderr.buffer.String()), err)
	}
	return parseErr
}

func readWorktreeChanges(in *bufio.Reader, visit func(worktreeChange)) error {
	readPath := func() (string, error) {
		path, err := in.ReadString(0)
		if err != nil || len(path) <= 1 {
			return "", errors.Join(ErrRootChanged, err)
		}
		return path[:len(path)-1], nil
	}
	for {
		header, err := in.ReadString(0)
		if err == io.EOF && header == "" {
			return nil
		}
		if err != nil {
			return errors.Join(ErrRootChanged, err)
		}
		fields := strings.Fields(header[:len(header)-1])
		if len(fields) != 5 || !strings.HasPrefix(fields[0], ":") {
			return ErrRootChanged
		}
		if fields[0] == ":160000" || fields[1] == "160000" {
			return ErrWorktreeSubmodule
		}
		path, err := readPath()
		if err != nil {
			return err
		}
		change := worktreeChange{code: fields[4][0], path: path}
		if change.code == 'R' || change.code == 'C' {
			change.oldPath = path
			change.path, err = readPath()
			if err != nil {
				return err
			}
		}
		visit(change)
	}
}

func (diff WorktreeDiff) Files(start int) ([]domain.WorktreeDiffFile, int, error) {
	files := make([]domain.WorktreeDiffFile, 0, worktreeFilePageSize)
	index, next := 0, 0
	err := diff.walkChanges(true, func(change worktreeChange) {
		current := index
		index++
		if current < start {
			return
		}
		if len(files) == worktreeFilePageSize {
			if next == 0 {
				next = current
			}
			return
		}
		files = append(files, change.file())
	})
	return files, next, err
}

func (change worktreeChange) file() domain.WorktreeDiffFile {
	changeType := "modify"
	switch change.code {
	case 'A':
		changeType = "add"
	case 'D':
		changeType = "delete"
	case 'R':
		changeType = "rename"
	case 'C':
		changeType = "copy"
	}
	return domain.WorktreeDiffFile{Key: change.key(), Path: change.path, OldPath: change.oldPath, Type: changeType}
}

func (change worktreeChange) key() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(string(change.code)+"\x00"+change.oldPath+"\x00"+change.path)))
}

func (diff WorktreeDiff) File(key string, offset int64, expected string) (domain.WorktreeDiffPage, error) {
	var entry worktreeChange
	err := diff.walkChanges(true, func(change worktreeChange) {
		if change.key() == key {
			entry = change
		}
	})
	if err != nil {
		return domain.WorktreeDiffPage{}, err
	}
	if entry.path == "" {
		return domain.WorktreeDiffPage{}, domain.NotFound
	}
	paths := []string{patchPathspec(entry.path)}
	if entry.oldPath != "" {
		paths = append(paths, patchPathspec(entry.oldPath))
	}
	window := patchWindow{start: offset}
	sum := sha256.New()
	if err := runWorktreeGit(diff.patchCommand(nil, paths...), io.MultiWriter(&window, sum)); err != nil {
		return domain.WorktreeDiffPage{}, err
	}
	digest := fmt.Sprintf("%x", sum.Sum(nil))
	if expected != "" && expected != digest {
		return domain.WorktreeDiffPage{}, ErrWorktreeReviewChanged
	}
	if window.position < offset {
		return domain.WorktreeDiffPage{}, domain.Invalid
	}
	data := window.buf.Bytes()
	cut := min(len(data), worktreePatchPageSize)
	if len(data) > cut {
		for lower := cut - utf8.UTFMax + 1; cut > lower && !utf8.RuneStart(data[cut]); cut-- {
		}
		if newline := bytes.LastIndexByte(data[:cut], '\n'); newline >= cut/2 {
			cut = newline + 1
		}
	}
	page := domain.WorktreeDiffPage{Patch: strings.ToValidUTF8(string(data[:cut]), "�"), Partial: offset != 0}
	if window.position > offset+int64(cut) {
		page.NextCursor = fmt.Sprintf("%d:%s", offset+int64(cut), digest)
		page.Partial = true
	}
	return page, nil
}

func (diff WorktreeDiff) FileContent(name string) (content string, binary, truncated bool, err error) {
	if !ValidWorkspaceFilePath(name) {
		return "", false, false, ErrPath
	}
	raw, err := worktreeGitResult(diff.command("--literal-pathspecs", "ls-tree", "-lz", "--full-tree", diff.tree, "--", name))
	if err != nil {
		return "", false, false, err
	}
	entry, err := parsePinnedVerificationEntry([]byte(strings.TrimSuffix(raw, "\x00")), len(diff.tree))
	if err != nil || entry.path != name || entry.mode == "120000" {
		return "", false, false, ErrPath
	}
	out := gitOutput{limit: maxWorkspaceFileBytes + 1}
	if err := runWorktreeGit(diff.command("cat-file", "blob", entry.oid), &out); err != nil {
		return "", false, false, err
	}
	content, binary, truncated = workspaceFileText(out.buffer.Bytes())
	return content, binary, truncated, nil
}

func (diff WorktreeDiff) WritePatch(out io.Writer) error {
	return runWorktreeGit(diff.patchCommand([]string{"--binary"}), out)
}

func (diff WorktreeDiff) patchCommand(options []string, paths ...string) *exec.Cmd {
	args := []string{"diff", "-O/dev/null", "--find-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--word-diff=none",
		"--src-prefix=a/", "--dst-prefix=b/", "--ignore-submodules=none"}
	args = append(args, options...)
	args = append(args, diff.base, diff.tree, "--")
	return diff.command(append(args, paths...)...)
}

type patchWindow struct {
	start, position int64
	buf             bytes.Buffer
}

func (w *patchWindow) Write(data []byte) (int, error) {
	position := w.position
	w.position += int64(len(data))
	begin := max(int64(0), w.start-position)
	end := min(int64(len(data)), w.start-position+worktreePatchPageSize+utf8.UTFMax)
	if begin < end {
		w.buf.Write(data[begin:end])
	}
	return len(data), nil
}
