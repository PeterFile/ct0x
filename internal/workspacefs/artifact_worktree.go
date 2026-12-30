package workspacefs

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

type ArtifactTree struct {
	diff  WorktreeDiff
	limit int64
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *bufio.Reader
}

func (diff WorktreeDiff) ArtifactFiles(files []domain.FileChange) ([]ArtifactChange, error) {
	var changes []ArtifactChange
	if len(files) < maxChangeFiles {
		for _, f := range files {
			changes = append(changes, ArtifactChange{WorktreeDiffFile: f.WorktreeDiffFile})
		}
		return changes, nil
	}
	err := diff.walkChanges(true, func(c worktreeChange) {
		if len(changes) < nativeInventoryEntries {
			changes = append(changes, ArtifactChange{WorktreeDiffFile: c.file()})
		}
	})
	return changes, err
}

func (diff WorktreeDiff) OpenArtifacts(limit int64) (*ArtifactTree, error) {
	cmd := diff.command("cat-file", "--batch-command=%(objectmode) %(objecttype) %(objectsize)")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.Join(err, in.Close())
	}
	if err := cmd.Start(); err != nil {
		return nil, errors.Join(err, in.Close(), out.Close())
	}
	return &ArtifactTree{diff: diff, limit: min(limit, nativeInventoryFile), cmd: cmd, in: in, out: bufio.NewReaderSize(out, 64<<10)}, nil
}

func (a *ArtifactTree) Close() error {
	if a.cmd == nil {
		return nil
	}
	cmd := a.cmd
	a.cmd = nil
	return errors.Join(a.in.Close(), cmd.Wait())
}

func (a *ArtifactTree) Read(name string, consume ArtifactConsumer) error {
	return a.read(a.diff.tree, name, consume)
}

func (a *ArtifactTree) PreviousDigest(name string) (string, error) {
	sum := sha256.New()
	err := a.read(a.diff.base, name, func(r io.Reader, _ int64) error {
		_, err := io.Copy(sum, r)
		return err
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func (a *ArtifactTree) read(tree, name string, consume ArtifactConsumer) error {
	if a.cmd == nil || !ArtifactPath(name) {
		return ErrPath
	}
	stop := func(err error) error {
		_ = a.cmd.Process.Kill()
		return errors.Join(err, a.Close())
	}
	object := tree + ":" + name + "\n"
	if _, err := io.WriteString(a.in, "info "+object); err != nil {
		return stop(err)
	}
	header, err := a.out.ReadSlice('\n')
	if err != nil {
		return stop(err)
	}
	if string(header) == tree+":"+name+" missing\n" {
		return ErrPath
	}
	fields := strings.Fields(string(header))
	if len(fields) != 3 {
		return stop(ErrWorktreeGitOutput)
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 {
		return stop(ErrWorktreeGitOutput)
	}
	if fields[1] != "blob" || fields[0] != "100644" && fields[0] != "100755" {
		return ErrPath
	}
	if size > a.limit {
		return ErrNativeInventoryLimit
	}
	expected := string(header)
	if _, err := io.WriteString(a.in, "contents "+object); err != nil {
		return stop(err)
	}
	if actual, err := a.out.ReadSlice('\n'); err != nil || string(actual) != expected {
		return stop(errors.Join(err, ErrWorktreeGitOutput))
	}
	reader := &io.LimitedReader{R: a.out, N: size}
	err = consume(reader, size)
	if reader.N != 0 {
		if _, discardErr := io.Copy(io.Discard, reader); discardErr != nil || reader.N != 0 {
			return stop(errors.Join(err, discardErr, ErrWorktreeGitOutput))
		}
	}
	if end, readErr := a.out.ReadByte(); readErr != nil || end != '\n' {
		return stop(errors.Join(err, readErr, ErrWorktreeGitOutput))
	}
	return err
}
