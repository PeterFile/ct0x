//go:build unix

package workspacefs

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

type pinnedVerificationEntry struct {
	path string
	oid  string
	mode string
	size int64
}

func readPinnedVerificationEntries(command func(...string) *exec.Cmd, tree string) (entries []pinnedVerificationEntry, err error) {
	cmd := command("ls-tree", "-r", "-l", "-z", "--full-tree", tree)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr := gitOutput{limit: 16 << 10}
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		out.Close()
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = cmd.Process.Kill()
		}
		waitErr := cmd.Wait()
		if err == nil && waitErr != nil {
			entries, err = nil, errors.Join(ErrPinnedVerificationInvalid, waitErr)
		}
	}()

	stream := bufio.NewReaderSize(out, pinnedVerificationPathMax+256)
	var treeBytes int64
	pathBytes := 0
	for {
		raw, err := stream.ReadSlice(0)
		if len(raw) == 0 && errors.Is(err, io.EOF) {
			return entries, nil
		}
		if err != nil {
			return nil, errors.Join(ErrPinnedVerificationLimit, err)
		}
		entry, err := parsePinnedVerificationEntry(raw[:len(raw)-1], len(tree))
		if err != nil {
			return nil, err
		}
		if len(entries) >= pinnedVerificationEntries || len(entry.path) > pinnedVerificationPathBytes-pathBytes ||
			entry.size > pinnedVerificationTreeBytes-treeBytes {
			return nil, ErrPinnedVerificationLimit
		}
		entries = append(entries, entry)
		treeBytes += entry.size
		pathBytes += len(entry.path)
	}
}

func parsePinnedVerificationEntry(raw []byte, oidSize int) (pinnedVerificationEntry, error) {
	meta, name, ok := bytes.Cut(raw, []byte{'\t'})
	fields := strings.Fields(string(meta))
	entryPath := string(name)
	if !ok || !validPath(entryPath, false) || len(entryPath) > pinnedVerificationPathMax || strings.Count(entryPath, "/") >= 128 ||
		len(fields) != 4 || fields[1] != "blob" || len(fields[2]) != oidSize || pinnedVerificationObjectFormat(fields[2]) == "" {
		return pinnedVerificationEntry{}, ErrPinnedVerificationEntry
	}
	for _, part := range strings.Split(entryPath, "/") {
		if strings.EqualFold(part, ".git") {
			return pinnedVerificationEntry{}, ErrPinnedVerificationEntry
		}
	}
	mode := fields[0]
	switch mode {
	case "100644", "100755", "120000":
	default:
		return pinnedVerificationEntry{}, ErrPinnedVerificationEntry
	}
	size, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || size < 0 || size > pinnedVerificationEntryBytes || (mode == "120000" && size > pinnedVerificationPathMax) {
		return pinnedVerificationEntry{}, ErrPinnedVerificationLimit
	}
	return pinnedVerificationEntry{path: entryPath, oid: fields[2], mode: mode, size: size}, nil
}

func populatePinnedVerificationTree(ctx context.Context, odb, target, tree string) (err error) {
	command := func(args ...string) *exec.Cmd { return pinnedVerificationGit(ctx, odb, args...) }
	entries, err := readPinnedVerificationEntries(command, tree)
	if err != nil {
		return err
	}
	root, err := openPinnedVerificationPrivateRoot(target)
	if err != nil {
		return err
	}
	defer root.Close()

	cmd := command("cat-file", "--batch")
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	stderr := gitOutput{limit: 16 << 10}
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return err
	}
	defer func() {
		_ = in.Close()
		if err != nil {
			_ = cmd.Process.Kill()
		}
		waitErr := cmd.Wait()
		if err == nil && waitErr != nil {
			err = errors.Join(ErrPinnedVerificationInvalid, waitErr)
		}
	}()

	made := map[string]bool{".": true}
	seen := make(map[string]bool, len(entries))
	stream := bufio.NewReaderSize(out, 64<<10)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if seen[entry.path] {
			return ErrPinnedVerificationEntry
		}
		seen[entry.path] = true
		if err := makePinnedVerificationParent(root, path.Dir(entry.path), made); err != nil {
			return err
		}
		if err := writePinnedVerificationEntry(root, in, stream, entry); err != nil {
			return err
		}
	}
	if err := in.Close(); err != nil {
		return err
	}
	if _, err := stream.ReadByte(); !errors.Is(err, io.EOF) {
		return errors.Join(ErrPinnedVerificationInvalid, err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.mode == "120000" {
			if _, err := root.Stat(entry.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return errors.Join(ErrPinnedVerificationEntry, err)
			}
		}
	}
	return nil
}

func makePinnedVerificationParent(root *os.Root, dir string, made map[string]bool) error {
	if made[dir] {
		return nil
	}
	if err := makePinnedVerificationParent(root, path.Dir(dir), made); err != nil {
		return err
	}
	if len(made) >= pinnedVerificationEntries {
		return ErrPinnedVerificationLimit
	}
	if err := root.Mkdir(dir, 0700); err != nil {
		return errors.Join(ErrPinnedVerificationEntry, err)
	}
	made[dir] = true
	return nil
}

func writePinnedVerificationEntry(root *os.Root, in io.Writer, stream *bufio.Reader, entry pinnedVerificationEntry) error {
	if _, err := io.WriteString(in, entry.oid+"\n"); err != nil {
		return err
	}
	header, err := stream.ReadSlice('\n')
	if err != nil || string(header) != entry.oid+" blob "+strconv.FormatInt(entry.size, 10)+"\n" {
		return errors.Join(ErrPinnedVerificationInvalid, err)
	}
	var digest hash.Hash
	if len(entry.oid) == 40 {
		digest = sha1.New()
	} else {
		digest = sha256.New()
	}
	_, _ = io.WriteString(digest, "blob "+strconv.FormatInt(entry.size, 10)+"\x00")
	if entry.mode == "120000" {
		target := make([]byte, int(entry.size))
		if _, err := io.ReadFull(stream, target); err != nil {
			return errors.Join(ErrPinnedVerificationInvalid, err)
		}
		_, _ = digest.Write(target)
		if err := checkPinnedVerificationObjectEnd(stream, digest, entry.oid); err != nil {
			return err
		}
		link := string(target)
		if !utf8.ValidString(link) || link == "" || strings.ContainsAny(link, "\x00\\") || filepath.IsAbs(link) ||
			!filepath.IsLocal(filepath.Join(path.Dir(entry.path), link)) {
			return ErrPinnedVerificationEntry
		}
		if err := root.Symlink(link, entry.path); err != nil {
			return errors.Join(ErrPinnedVerificationEntry, err)
		}
		return nil
	}

	mode := os.FileMode(0644)
	if entry.mode == "100755" {
		mode = 0755
	}
	out, err := root.OpenFile(entry.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return errors.Join(ErrPinnedVerificationEntry, err)
	}
	if _, err := io.CopyN(io.MultiWriter(out, digest), stream, entry.size); err != nil {
		return errors.Join(ErrPinnedVerificationInvalid, err, out.Close())
	}
	if err := checkPinnedVerificationObjectEnd(stream, digest, entry.oid); err != nil {
		return errors.Join(err, out.Close())
	}
	return errors.Join(out.Chmod(mode), out.Close())
}

func checkPinnedVerificationObjectEnd(stream *bufio.Reader, digest hash.Hash, oid string) error {
	end, err := stream.ReadByte()
	if err != nil || end != '\n' || hex.EncodeToString(digest.Sum(nil)) != oid {
		return errors.Join(ErrPinnedVerificationInvalid, err)
	}
	return nil
}
