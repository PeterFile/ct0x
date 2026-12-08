//go:build unix

package workspacefs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
)

const (
	pinnedVerificationStagePrefix   = ".verification-"
	pinnedVerificationVersion       = 1
	pinnedVerificationSnapshotVer   = 2
	pinnedVerificationSnapshotKind  = "snapshot"
	pinnedVerificationTimeout     = 90 * time.Second
	pinnedVerificationPackBytes   = 256 << 20
	pinnedVerificationTreeBytes   = 2 << 30
	pinnedVerificationEntryBytes  = 512 << 20
	pinnedVerificationEntries     = 100_000
	pinnedVerificationPathBytes   = 8 << 20
	pinnedVerificationPathMax     = 4096
	pinnedVerificationManifestMax = 4 << 10
)

var (
	ErrPinnedVerificationInvalid = errors.New("独立验证的提交快照或授权绑定不一致")
	ErrPinnedVerificationLimit   = errors.New("提交快照超过独立验证的文件或容量上限")
	ErrPinnedVerificationEntry   = errors.New("提交快照包含独立验证无法安全物化的路径")
)

type PinnedVerificationBinding struct {
	Scope        domain.Scope `json:"scope"`
	TaskID       domain.ID    `json:"task_id"`
	AttemptID    domain.ID    `json:"attempt_id"`
	SubmissionID domain.ID    `json:"submission_id"`
}

type PinnedVerificationRef struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Tree   string `json:"tree"`
}

type PinnedVerificationTree struct {
	Path        string
	ResourceKey string
	parent      *os.Root
	name        string
	identity    os.FileInfo
}

type pinnedVerificationManifest struct {
	Version      int                       `json:"version"`
	Kind         string                    `json:"kind,omitempty"`
	Binding      PinnedVerificationBinding `json:"binding"`
	Tree         string                    `json:"tree"`
	ObjectFormat string                    `json:"object_format"`
	PackSHA256   string                    `json:"pack_sha256"`
	PackSize     int64                     `json:"pack_size"`
}

func SealPinnedVerification(ctx context.Context, source, worktreeParent, packStore string, binding PinnedVerificationBinding, worktree domain.Worktree) (WorktreePreview, PinnedVerificationRef, error) {
	var none PinnedVerificationRef
	if !validPinnedVerificationBinding(binding) {
		return WorktreePreview{}, none, ErrPinnedVerificationInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, pinnedVerificationTimeout)
	defer cancel()
	source, path, err := reviewWorktreePath(ctx, source, worktreeParent, binding.AttemptID, worktree)
	if err != nil {
		return WorktreePreview{}, none, err
	}
	store, err := openPinnedVerificationStore(packStore, source, path)
	if err != nil {
		return WorktreePreview{}, none, err
	}
	defer store.Close()

	branch, err := worktreeBranch(ctx, source)
	if err != nil {
		return WorktreePreview{}, none, err
	}
	if err := checkWorktree(ctx, source, path, worktree.BaseCommit); err != nil {
		return WorktreePreview{}, none, err
	}
	stage, tree, err := worktreeSnapshot(ctx, path, worktree.BaseCommit)
	if err != nil {
		return WorktreePreview{}, none, err
	}
	defer stage.close()

	command := func(args ...string) *exec.Cmd {
		return stage.command(ctx, append([]string{"-c", "protocol.allow=never"}, args...)...)
	}
	ref, err := storePinnedVerificationTree(ctx, store, stage.dir, tree, binding, command)
	if err != nil {
		return WorktreePreview{}, none, err
	}
	preview := WorktreePreview{Branch: branch, BaseCommit: worktree.BaseCommit, Tree: tree, Changed: stage.changed}
	return preview, ref, nil
}

func storePinnedVerificationTree(ctx context.Context, store *artifactfs.Store, scratch, tree string, binding PinnedVerificationBinding,
	command func(...string) *exec.Cmd,
) (PinnedVerificationRef, error) {
	var none PinnedVerificationRef
	objectFormat := pinnedVerificationObjectFormat(tree)
	if objectFormat == "" {
		return none, ErrPinnedVerificationInvalid
	}
	if _, err := readPinnedVerificationEntries(command, tree); err != nil {
		return none, err
	}
	manifest, err := savePinnedVerificationPack(ctx, store, scratch, tree, command)
	if err != nil {
		return none, err
	}
	manifest.Version, manifest.Binding, manifest.ObjectFormat = pinnedVerificationVersion, binding, objectFormat
	payload, err := json.Marshal(manifest)
	if err != nil {
		return none, err
	}
	if len(payload) > pinnedVerificationManifestMax {
		return none, ErrPinnedVerificationLimit
	}
	blob, err := store.Put(bytes.NewReader(payload))
	if err != nil {
		return none, err
	}
	return PinnedVerificationRef{SHA256: blob.Hash, Size: blob.Size, Tree: tree}, nil
}

func savePinnedVerificationPack(ctx context.Context, store *artifactfs.Store, scratch, tree string, command func(...string) *exec.Cmd) (pinnedVerificationManifest, error) {
	var manifest pinnedVerificationManifest
	file, err := os.CreateTemp(scratch, "verification-pack-")
	if err != nil {
		return manifest, err
	}
	defer file.Close()
	writer := pinnedVerificationPackWriter{file: file}
	pack := command("pack-objects", "--stdout", "--revs", "--no-reuse-delta", "--no-sparse", "--quiet", "--threads=2")
	pack.Stdin = strings.NewReader(tree + "\n")
	if err := runWorktreeGit(pack, &writer); err != nil {
		if writer.overLimit {
			return manifest, ErrPinnedVerificationLimit
		}
		return manifest, err
	}
	if writer.written <= 0 {
		return manifest, ErrPinnedVerificationInvalid
	}
	if err := ctx.Err(); err != nil {
		return manifest, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return manifest, err
	}
	blob, err := store.Put(file)
	if err != nil || blob.Size != writer.written {
		return manifest, errors.Join(ErrPinnedVerificationInvalid, err)
	}
	return pinnedVerificationManifest{Tree: tree, PackSHA256: blob.Hash, PackSize: blob.Size}, nil
}

func MaterializePinnedVerification(ctx context.Context, packStore, materializeParent string, ref PinnedVerificationRef, binding PinnedVerificationBinding) (*PinnedVerificationTree, error) {
	if !validPinnedVerificationBinding(binding) || !nativeSHA256(ref.SHA256) || ref.Size <= 0 ||
		ref.Size > pinnedVerificationManifestMax || pinnedVerificationObjectFormat(ref.Tree) == "" {
		return nil, ErrPinnedVerificationInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, pinnedVerificationTimeout)
	defer cancel()
	store, err := openPinnedVerificationStore(packStore, materializeParent)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	manifest, err := loadPinnedVerificationManifest(store, ref, binding)
	if err != nil {
		return nil, err
	}
	pack, err := store.Open(manifest.PackSHA256)
	if err != nil {
		return nil, errors.Join(ErrPinnedVerificationInvalid, err)
	}
	defer pack.Close()

	target, stage, err := makePinnedVerificationTree(materializeParent)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = target.Close()
		}
	}()
	if manifest.Kind == pinnedVerificationSnapshotKind {
		if err := materializePinnedSnapshot(ctx, target.Path, manifest, pack); err != nil {
			return nil, err
		}
	} else {
		relODB := "verified.git"
		initODB := pinnedVerificationGit(ctx, stage, "init", "--bare", "--template=", "--object-format="+manifest.ObjectFormat, relODB)
		if err := runWorktreeGit(initODB, io.Discard); err != nil {
			return nil, err
		}
		odb := filepath.Join(stage, relODB)
		if err := importPinnedVerificationPack(ctx, odb, manifest, pack); err != nil {
			return nil, err
		}
		if err := populatePinnedVerificationTree(ctx, odb, target.Path, manifest.Tree); err != nil {
			return nil, err
		}
		if err := os.RemoveAll(odb); err != nil {
			return nil, err
		}
	}
	path, key, _, err := ResolveRoot(target.Path)
	if err != nil || path != target.Path || key != target.ResourceKey {
		return nil, errors.Join(ErrRootChanged, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ok = true
	return target, nil
}

func (t *PinnedVerificationTree) Close() error {
	if t.parent == nil {
		return nil
	}
	info, err := t.parent.Lstat(t.name)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	} else if err == nil && os.SameFile(info, t.identity) {
		err = t.parent.RemoveAll(t.name)
	} else {
		err = errors.Join(ErrRootChanged, err)
	}
	if err != nil {
		return err
	}
	err = t.parent.Close()
	t.parent = nil
	return err
}

func (t *PinnedVerificationTree) Retain() error {
	if t.parent == nil {
		return nil
	}
	err := t.parent.Close()
	t.parent = nil
	return err
}

func makePinnedVerificationTree(parentPath string) (*PinnedVerificationTree, string, error) {
	parent, err := openPinnedVerificationPrivateRoot(parentPath)
	if err != nil {
		return nil, "", err
	}
	stage, err := os.MkdirTemp(parentPath, pinnedVerificationStagePrefix)
	if err != nil {
		return nil, "", errors.Join(err, parent.Close())
	}
	name := filepath.Base(stage)
	info, err := parent.Lstat(name)
	if err != nil || !privateStageDir(info) {
		return nil, "", errors.Join(ErrRootChanged, err, parent.Close())
	}
	target := &PinnedVerificationTree{Path: filepath.Join(stage, "tree"), parent: parent, name: name, identity: info}
	if err := parent.Mkdir(filepath.Join(name, "tree"), 0700); err != nil {
		return nil, "", errors.Join(err, target.Close())
	}
	_, target.ResourceKey, _, err = ResolveRoot(target.Path)
	if err != nil {
		return nil, "", errors.Join(err, target.Close())
	}
	return target, stage, nil
}

func loadPinnedVerificationManifest(store *artifactfs.Store, ref PinnedVerificationRef, binding PinnedVerificationBinding) (pinnedVerificationManifest, error) {
	var manifest pinnedVerificationManifest
	file, err := store.Open(ref.SHA256)
	if err != nil {
		return manifest, errors.Join(ErrPinnedVerificationInvalid, err)
	}
	defer file.Close()
	payload, err := io.ReadAll(io.LimitReader(file, pinnedVerificationManifestMax+1))
	if err != nil || int64(len(payload)) != ref.Size {
		return manifest, errors.Join(ErrPinnedVerificationInvalid, err)
	}
	if err := json.Unmarshal(payload, &manifest); err != nil {
		return manifest, errors.Join(ErrPinnedVerificationInvalid, err)
	}
	validFormat := false
	switch manifest.Kind {
	case "":
		validFormat = manifest.Version == pinnedVerificationVersion && manifest.ObjectFormat == pinnedVerificationObjectFormat(ref.Tree)
	case pinnedVerificationSnapshotKind:
		validFormat = manifest.Version == pinnedVerificationSnapshotVer && manifest.ObjectFormat == "sha256" && pinnedVerificationObjectFormat(ref.Tree) == "sha256"
	}
	if !validFormat || manifest.Binding != binding || manifest.Tree != ref.Tree ||
		!nativeSHA256(manifest.PackSHA256) || manifest.PackSize <= 0 || manifest.PackSize > pinnedVerificationPackBytes {
		return pinnedVerificationManifest{}, ErrPinnedVerificationInvalid
	}
	return manifest, nil
}

func importPinnedVerificationPack(ctx context.Context, odb string, manifest pinnedVerificationManifest, pack io.Reader) error {
	in := &io.LimitedReader{R: pack, N: manifest.PackSize + 1}
	cmd := pinnedVerificationGit(ctx, odb, "index-pack", "--stdin", "--strict", "--threads=2",
		"--max-input-size="+strconv.FormatInt(manifest.PackSize, 10))
	cmd.Stdin = in
	if err := runWorktreeGit(cmd, io.Discard); err != nil || in.N != 1 {
		return errors.Join(ErrPinnedVerificationInvalid, err)
	}
	verify := pinnedVerificationGit(ctx, odb, "rev-list", "--quiet", "--objects", "--no-object-names", "--missing=error", manifest.Tree)
	if err := runWorktreeGit(verify, io.Discard); err != nil {
		return errors.Join(ErrPinnedVerificationInvalid, err)
	}
	return nil
}

func pinnedVerificationGit(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := worktreeGitCommand(ctx, path, "", append([]string{"-c", "protocol.allow=never", "-c", "core.autocrlf=false"}, args...)...)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1")
	return cmd
}

func openPinnedVerificationStore(path string, excluded ...string) (*artifactfs.Store, error) {
	for _, other := range excluded {
		toStore, err := filepath.Rel(other, path)
		toOther, otherErr := filepath.Rel(path, other)
		if err != nil || otherErr != nil || filepath.IsLocal(toStore) || filepath.IsLocal(toOther) {
			return nil, ErrPinnedVerificationInvalid
		}
	}
	root, err := openPinnedVerificationPrivateRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return artifactfs.New(root, pinnedVerificationPackBytes)
}

func openPinnedVerificationPrivateRoot(path string) (*os.Root, error) {
	canonical, _, info, err := ResolveRoot(path)
	if err != nil || canonical != path || !privateStageDir(info) {
		return nil, errors.Join(ErrRootChanged, err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		return nil, errors.Join(ErrRootChanged, err, root.Close())
	}
	return root, nil
}

func validPinnedVerificationBinding(b PinnedVerificationBinding) bool {
	return worktreeID.MatchString(string(b.Scope.ProjectID)) && worktreeID.MatchString(string(b.Scope.ChannelID)) &&
		worktreeID.MatchString(string(b.Scope.ThreadID)) &&
		worktreeID.MatchString(string(b.TaskID)) && worktreeID.MatchString(string(b.AttemptID)) &&
		(b.SubmissionID == "" || worktreeID.MatchString(string(b.SubmissionID)))
}

func pinnedVerificationObjectFormat(oid string) string {
	if !commitID.MatchString(oid) {
		return ""
	}
	if len(oid) == 40 {
		return "sha1"
	}
	return "sha256"
}

type pinnedVerificationPackWriter struct {
	file      *os.File
	written   int64
	overLimit bool
}

func (w *pinnedVerificationPackWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > pinnedVerificationPackBytes-w.written {
		w.overLimit = true
		return 0, ErrPinnedVerificationLimit
	}
	n, err := w.file.Write(p)
	w.written += int64(n)
	return n, err
}
