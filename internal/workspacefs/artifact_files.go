package workspacefs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"agentworkspace/internal/domain"
)

type ArtifactChange struct {
	domain.WorktreeDiffFile
	PreviousDigest string
}

type ArtifactFiles struct {
	Root    NativeInventoryRoot
	Changes []ArtifactChange
	entries []NativeInventoryEntry
	samples *NativeSamples
}

func ArtifactPath(name string) bool {
	if excludedProjectViewPath(name, nil) {
		return false
	}
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		switch part {
		case ".docker", ".cache", ".npm", ".mypy_cache", "__pycache__", ".next", ".nuxt", ".turbo", ".yarn", ".pnpm-store", ".tox", ".idea", ".vscode", ".ds_store", ".terraform",
			".envrc", ".htpasswd", ".password-store", "credentials", "secrets", "secrets.json", "tokens.json", "service-account.json", "kubeconfig", "id_dsa", "id_ecdsa":
			return false
		}
		if strings.HasPrefix(part, ".agent-workspace-apply-") || strings.HasPrefix(part, ".env.") || strings.HasPrefix(part, ".secret") {
			return false
		}
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".pem", ".key", ".p12", ".pfx", ".keystore", ".jks", ".swp", ".pyc", ".tmp", ".log", ".bak":
		return false
	case ".json", ".yaml", ".yml", ".toml", ".ini", ".conf":
		for _, part := range strings.FieldsFunc(strings.ToLower(path.Base(name)), func(r rune) bool { return r == '-' || r == '_' || r == '.' }) {
			switch part {
			case "secret", "secrets", "token", "tokens", "credential", "credentials", "password", "passwords", "privatekey", "accesskey", "kubeconfig", "serviceaccount", "auth":
				return false
			}
		}
	}
	return true
}

func (files ArtifactFiles) Ignored(ctx context.Context, names []string) (map[string]bool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	root := files.Root
	common, err := ProjectGitCommon(root.Path)
	if err != nil || common == "" {
		return nil, err
	}
	if actual, key, _, err := ResolveRoot(root.Path); err != nil || key != root.ResourceKey || actual != root.Path {
		return nil, ErrRootChanged
	}
	cmd := worktreeGitCommand(ctx, root.Path, "", "check-ignore", "--stdin", "-z")
	cmd.Stdin = strings.NewReader("./" + strings.Join(names, "\x00./") + "\x00")
	out := gitOutput{limit: nativeInventoryPaths}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 1 {
			return nil, err
		}
	}
	if out.truncated {
		return nil, ErrNativeInventoryLimit
	}
	ignored := make(map[string]bool)
	for name := range strings.SplitSeq(out.buffer.String(), "\x00") {
		ignored[strings.TrimPrefix(name, "./")] = true
	}
	return ignored, nil
}

type ArtifactConsumer func(io.Reader, int64) error

type ArtifactDirectory struct {
	files ArtifactFiles
	dir   *Root
	mount uint64
}

func (files ArtifactFiles) Open() (*ArtifactDirectory, error) {
	dir, err := openProjectViewRoot(files.Root, false)
	if err != nil {
		return nil, err
	}
	mount, err := worktreeDiscardMount(files.Root.Path, dir.identity)
	if err != nil {
		return nil, errors.Join(err, dir.Close())
	}
	return &ArtifactDirectory{files: files, dir: dir, mount: mount}, nil
}

func (d *ArtifactDirectory) Close() error { return d.dir.Close() }

func (d *ArtifactDirectory) Read(name string, consume ArtifactConsumer) error {
	files, dir := d.files, d.dir
	i, found := slices.BinarySearchFunc(files.entries, name, func(e NativeInventoryEntry, key string) int {
		return strings.Compare(e.Path, key)
	})
	if !found || files.entries[i].Kind != "file" || !ArtifactPath(name) {
		return ErrPath
	}
	expected := files.entries[i]
	source := files.Root
	if err := dir.checkRoot(); err != nil {
		return err
	}
	parent, err := openDirAt(dir.root, path.Dir(name))
	if err != nil {
		return err
	}
	defer parent.Close()
	base := path.Base(name)
	info, err := parent.Lstat(base)
	if err != nil || !info.Mode().IsRegular() || info.Size() != expected.Size || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return ErrConflict
	}
	ns, err := namespaceInfo(parent, ".")
	if err != nil || reservedEntry(base, info, ns) {
		return ErrPath
	}
	if current, err := worktreeDiscardMount(filepath.Join(source.Path, name), info); err != nil || current != d.mount {
		return ErrRootChanged
	}
	if data, ok := files.samples.content(source.ResourceKey, &expected); ok {
		return errors.Join(consume(bytes.NewReader(data), expected.Size), dir.checkRoot())
	}
	f, err := parent.OpenFile(base, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if actual, err := f.Stat(); err != nil || !sameFileState(info, actual) || actual.Sys().(*syscall.Stat_t).Nlink != 1 {
		return ErrConflict
	}
	hash := sha256.New()
	if err := consume(io.TeeReader(io.LimitReader(f, expected.Size+1), hash), expected.Size); err != nil {
		return err
	}
	after, err := f.Stat()
	if err != nil || !sameFileState(info, after) || after.Sys().(*syscall.Stat_t).Nlink != 1 || hex.EncodeToString(hash.Sum(nil)) != expected.SHA256 {
		return ErrConflict
	}
	return dir.checkRoot()
}

func (v *ProjectView) Artifacts(changes []domain.FileChange, conflict bool) ArtifactFiles {
	if len(changes) == 0 {
		return ArtifactFiles{}
	}
	out := ArtifactFiles{Root: v.source}
	if conflict {
		out.Root = v.work
	}
	entries := make(map[string]NativeInventoryEntry, len(v.entries))
	for _, entry := range v.entries {
		entries[entry.Path] = entry
	}
	moved := make(map[string]string)
	if !conflict {
		for _, file := range changes {
			if target := v.changes[file.Path].target; target != nil {
				moved[target.Path] = file.Path
			}
		}
	}
	for _, f := range changes {
		change := v.changes[f.Path]
		delete(entries, f.Path)
		if change.After != nil {
			entries[f.Path] = *change.After
		}
		if !conflict && change.target != nil {
			continue
		}
		file := ArtifactChange{WorktreeDiffFile: f.WorktreeDiffFile}
		if old := moved[f.Path]; old != "" && f.Type == "add" {
			file.Type, file.OldPath = "rename", old
			change.Before = v.changes[old].Before
		}
		if change.Before != nil {
			file.PreviousDigest = change.Before.SHA256
		}
		out.Changes = append(out.Changes, file)
	}
	for _, entry := range entries {
		out.entries = append(out.entries, entry)
	}
	slices.SortFunc(out.entries, func(a, b NativeInventoryEntry) int { return strings.Compare(a.Path, b.Path) })
	return out
}

func artifactViewEntry(name string, file *ProjectFile) *NativeInventoryEntry {
	if file == nil {
		return nil
	}
	digest := sha256.Sum256(file.Data)
	return &NativeInventoryEntry{Path: name, Kind: "file", Size: int64(len(file.Data)), SHA256: hex.EncodeToString(digest[:])}
}
