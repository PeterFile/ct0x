//go:build unix

package workspacefs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"syscall"
)

const stagingDirName = ".workspacefs-staging"

var (
	ErrHash              = errors.New("预期 SHA256 必须是小写十六进制")
	ErrStage             = errors.New("私有暂存目录或文件身份无效或已改变")
	ErrDisplacedPreimage = errors.New("原位交换换出的文件与已确认预像不符")
)

type WriteStage string
type WriteEffect string

const (
	StageValidate WriteStage = "validate"
	StagePrepare  WriteStage = "prepare"
	StagePublish  WriteStage = "publish"
	StageSync     WriteStage = "sync"
	StageDone     WriteStage = "done"

	// EffectUnchanged means this call did not publish to the target name.
	EffectUnchanged WriteEffect = "unchanged"
	// EffectApplied means publication succeeded, not necessarily directory sync.
	EffectApplied WriteEffect = "applied"
	// EffectUnknown means publication was attempted but its effect is uncertain.
	EffectUnknown WriteEffect = "unknown"
)

// WriteReceipt is meaningful even on error. Hashes describe the actual checked
// preimage and intended new bytes, not a read-after-write or an Artifact version.
// Only StageDone with nil error confirms file and parent directory sync succeeded.
// StageSync/EffectApplied on error means publication is known, durability is not.
// Any error with EffectApplied or EffectUnknown requires caller reconciliation;
// do not release the original turn/resource gate or automatically retry/rollback.
type WriteReceipt struct {
	Stage        WriteStage
	Effect       WriteEffect
	BeforeSHA256 string
	AfterSHA256  string
	RecoveryPath string
}

// These two syscall boundaries are private, per-instance fault-injection seams.
// They never provide a caller callback or an alternative filesystem path.
type writeIO struct {
	publish func(parent *os.Root, staged, name string, create bool) error
	sync    func(*os.File) error
}

func publish(parent *os.Root, staged, name string, create bool) error {
	if create {
		// Link publishes complete staged bytes atomically without overwriting.
		return parent.Link(staged, name)
	}
	dir, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return exchangeEntries(int(dir.Fd()), staged, name)
}

func validHash(hash string) bool {
	if len(hash) != sha256.Size*2 {
		return false
	}
	for _, c := range hash {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func absent(parent *os.Root, name string) error {
	_, err := parent.Lstat(name)
	if err == nil {
		return os.ErrExist
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func privateStageDir(info os.FileInfo) bool {
	if info == nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

func openStaging(parent *os.Root) (*os.Root, error) {
	if err := parent.Mkdir(stagingDirName, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat(stagingDirName)
	if err != nil || !privateStageDir(info) {
		return nil, errors.Join(ErrStage, err)
	}
	root, err := parent.OpenRoot(stagingDirName)
	if err != nil {
		return nil, errors.Join(ErrStage, err)
	}
	held, err := root.Stat(".")
	if err != nil || !privateStageDir(held) || !os.SameFile(info, held) {
		return nil, errors.Join(ErrStage, err, root.Close())
	}
	return root, nil
}

// Cleanup is relative to the pinned private directory, never the public name
// of that directory. Leave the namespace itself in place. The identity check is
// defense in depth, not unlink CAS; nonprotocol namespace writers are excluded.
func removeStage(root *os.Root, name string, owned os.FileInfo) error {
	current, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || owned == nil || !os.SameFile(owned, current) {
		return errors.Join(ErrStage, err)
	}
	return root.Remove(name)
}

func verifyStaging(parent, root *os.Root) error {
	current, err := parent.Lstat(stagingDirName)
	held, heldErr := root.Stat(".")
	if err != nil || heldErr != nil || !privateStageDir(current) || !privateStageDir(held) || !os.SameFile(current, held) {
		return errors.Join(ErrStage, err, heldErr)
	}
	return nil
}

// verifyStage reads the actual inode through the pre-held readable descriptor.
// Final permission bits may forbid a new path open; they do not revoke this fd.
// Path and metadata checks remain observations, not protection from excluded writers.
func verifyStage(ctx context.Context, root *os.Root, name string, file *os.File, owned os.FileInfo, hash string, mode os.FileMode, maxBytes int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	before, err := root.Lstat(name)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() || !info.Mode().IsRegular() {
		return ErrNotRegular
	}
	if !os.SameFile(owned, info) || !sameFileState(before, info) || info.Mode().Perm() != mode {
		return ErrStage
	}
	if info.Size() > maxBytes {
		return ErrTooLarge
	}
	digest := sha256.New()
	n, err := io.Copy(digest, io.NewSectionReader(file, 0, maxBytes+1))
	if err != nil {
		return err
	}
	if n > maxBytes {
		return ErrTooLarge
	}
	after, statErr := file.Stat()
	named, nameErr := root.Lstat(name)
	if statErr != nil || nameErr != nil {
		return errors.Join(ErrStage, statErr, nameErr)
	}
	if !sameFileState(info, after) || !sameFileState(info, named) || n != info.Size() || fmt.Sprintf("%x", digest.Sum(nil)) != hash {
		return ErrStage
	}
	return ctx.Err()
}

func (r *Root) WriteBytes(ctx context.Context, name, expectedHash string, data []byte, maxBytes int64) (WriteReceipt, error) {
	return r.write(ctx, name, writeExpectation{hash: expectedHash, create: expectedHash == ""}, data, maxBytes)
}

func (r *Root) WriteObservedBytes(ctx context.Context, name string, before ByteSnapshot, data []byte, maxBytes int64) (WriteReceipt, error) {
	if !validHash(before.Revision) {
		return WriteReceipt{Stage: StageValidate, Effect: EffectUnchanged}, ErrConflict
	}
	return r.write(ctx, name, writeExpectation{hash: before.SHA256, revision: before.Revision}, data, maxBytes)
}

type writeExpectation struct {
	hash     string
	revision string
	create   bool
}

func (r *Root) write(ctx context.Context, name string, expected writeExpectation, data []byte, maxBytes int64) (receipt WriteReceipt, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	receipt = WriteReceipt{Stage: StageValidate, Effect: EffectUnchanged}
	defer func() {
		if err != nil {
			err = fmt.Errorf("写入工作目录文件失败（阶段 %s，效果 %s）: %w", receipt.Stage, receipt.Effect, err)
		}
	}()
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	if !validPath(name, false) {
		return receipt, ErrPath
	}
	if !expected.create && !validHash(expected.hash) {
		return receipt, ErrHash
	}
	if !validByteLimit(maxBytes) {
		return receipt, ErrRange
	}
	if int64(len(data)) > maxBytes {
		return receipt, ErrTooLarge
	}
	receipt.AfterSHA256 = byteHash(data)
	if err := r.checkRoot(); err != nil {
		return receipt, err
	}
	dirName, leaf := path.Dir(name), path.Base(name)
	parent, err := r.openDir(dirName)
	if err != nil {
		return receipt, err
	}
	defer parent.Close()
	if err := checkReservedTarget(parent, leaf); err != nil {
		return receipt, err
	}
	if err := checkHostCredentialTarget(parent, leaf, nil); err != nil {
		return receipt, err
	}
	dir, err := parent.Open(".")
	if err != nil {
		return receipt, err
	}
	defer dir.Close()
	var preimage *os.File
	var before os.FileInfo
	var beforeRevision string
	mode := os.FileMode(0600)
	if expected.create {
		if err := absent(parent, leaf); err != nil {
			return receipt, err
		}
	} else {
		preimage, before, err = openByteFile(ctx, parent, dir, leaf)
		if err != nil {
			return receipt, err
		}
		defer preimage.Close()
		observed, err := readHeldBytes(ctx, preimage, dir, leaf, maxBytes)
		if err != nil {
			return receipt, err
		}
		receipt.BeforeSHA256 = observed.SHA256
		if observed.SHA256 != expected.hash || (expected.revision != "" && observed.Revision != expected.revision) {
			return receipt, ErrConflict
		}
		mode, beforeRevision = observed.Mode, observed.Revision
	}

	receipt.Stage = StagePrepare
	private, err := openStaging(parent)
	if err != nil {
		return receipt, err
	}
	defer private.Close()
	privateDir, err := private.Open(".")
	if err != nil {
		return receipt, err
	}
	defer privateDir.Close()
	stage := rand.Text()
	out, err := private.OpenFile(stage, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return receipt, err
	}
	owned, statErr := out.Stat()
	stageLive := true
	defer func() {
		if out != nil {
			err = errors.Join(err, out.Close())
		}
		if stageLive {
			err = errors.Join(err, removeStage(private, stage, owned))
		}
	}()
	if statErr != nil {
		return receipt, statErr
	}
	n, err := out.Write(data)
	if err != nil {
		return receipt, err
	}
	if n != len(data) {
		return receipt, io.ErrShortWrite
	}
	if err := out.Chmod(mode); err != nil {
		return receipt, err
	}
	if err := r.io.sync(out); err != nil {
		return receipt, err
	}
	if err := r.verifyDir(dirName, parent); err != nil {
		return receipt, err
	}
	// This call may have created the canonical namespace since the first check.
	if err := checkReservedTarget(parent, leaf); err != nil {
		return receipt, err
	}
	if err := checkHostCredentialTarget(parent, leaf, nil); err != nil {
		return receipt, err
	}
	if expected.create {
		if err := absent(parent, leaf); err != nil {
			return receipt, err
		}
	} else {
		current, err := readHeldBytes(ctx, preimage, dir, leaf, maxBytes)
		if err != nil {
			return receipt, errors.Join(ErrConflict, err)
		}
		if current.SHA256 != expected.hash || current.Revision != beforeRevision {
			return receipt, ErrConflict
		}
	}
	if err := verifyStage(ctx, private, stage, out, owned, receipt.AfterSHA256, mode, maxBytes); err != nil {
		return receipt, errors.Join(ErrStage, err)
	}
	if err := verifyStaging(parent, private); err != nil {
		return receipt, err
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}

	stagedPath := path.Join(stagingDirName, stage)
	receipt.Stage, receipt.Effect = StagePublish, EffectUnknown
	publishErr := r.io.publish(parent, stagedPath, leaf, expected.create)
	if publishErr != nil {
		remaining, statErr := private.Lstat(stage)
		if expected.create || statErr != nil || os.SameFile(owned, remaining) {
			return receipt, publishErr
		}
	}
	stageLive = false
	finishing := context.WithoutCancel(ctx)
	unknown := func(err error) (WriteReceipt, error) {
		receipt.RecoveryPath = path.Join(dirName, stagedPath)
		return receipt, errors.Join(publishErr, err, privateDir.Sync(), r.io.sync(dir))
	}
	retired := owned
	if !expected.create {
		retired, err = private.Lstat(stage)
		if err != nil || !os.SameFile(before, retired) {
			return unknown(errors.Join(ErrDisplacedPreimage, ErrConflict, err))
		}
		previous, err := readHeldBytes(finishing, preimage, privateDir, stage, maxBytes)
		if err != nil || !sameFileState(before, retired) || previous.SHA256 != expected.hash {
			return unknown(errors.Join(ErrDisplacedPreimage, ErrConflict, err))
		}
	}
	if err := verifyStage(finishing, parent, leaf, out, owned, receipt.AfterSHA256, mode, maxBytes); err != nil {
		return unknown(errors.Join(ErrConflict, err))
	}

	cleanupErr := removeStage(private, stage, retired)
	if publishErr != nil {
		return receipt, errors.Join(publishErr, cleanupErr, privateDir.Sync(), r.io.sync(dir))
	}
	receipt.Stage, receipt.Effect = StageSync, EffectApplied
	// Cross-directory publication needs both directories synced. Even a canceled
	// caller receives the real post-publication outcome, never a rollback claim.
	if err := errors.Join(cleanupErr, privateDir.Sync(), r.io.sync(dir), r.verifyDir(dirName, parent), verifyStaging(parent, private)); err != nil {
		return receipt, err
	}
	err = out.Close()
	out = nil
	if err != nil {
		return receipt, err
	}
	receipt.Stage = StageDone
	return receipt, nil
}
