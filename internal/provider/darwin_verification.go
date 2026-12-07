package provider

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
	"golang.org/x/sys/unix"
)

var _ domain.DarwinVerificationProvider = (*Provider)(nil)
var _ domain.DarwinVerificationProvider = (*Registry)(nil)

const darwinPiVerifierScratchPrefix = "pi-verifier-"

func (*Provider) SupportsDarwinVerification(id string) bool {
	return runtime.GOOS == "darwin" && (id == "codex" || id == "pi")
}

func (p *Provider) InspectDarwinVerification(ctx context.Context, lease domain.DarwinVerificationLease) (domain.ProcessState, error) {
	if runtime.GOOS != "darwin" {
		return "", domain.Unavailable
	}
	if !validDarwinVerificationTarget(lease.Target) || !verificationDigest(lease.ScopeHash, 32) || lease.ScratchKey == "" ||
		lease.Control.PID == lease.Worker.PID || lease.Control.BootID != lease.Worker.BootID {
		return domain.ProcessMismatch, nil
	}
	state := domain.ProcessAbsent
	for _, process := range []domain.ProcessIdentity{lease.Control, lease.Worker} {
		observed, err := p.Inspect(ctx, process)
		if err != nil || observed == domain.ProcessMismatch {
			return observed, err
		}
		if observed == domain.ProcessMatching {
			state = observed
		}
	}
	return state, nil
}

func (p *Provider) CleanupDarwinVerification(ctx context.Context, lease domain.DarwinVerificationLease) error {
	dir := lease.ScratchDir
	parent, name := filepath.Dir(dir), filepath.Base(dir)
	validName := strings.HasPrefix(name, "codex-") && name != "codex-" ||
		strings.HasPrefix(name, darwinPiVerifierScratchPrefix) && name != darwinPiVerifierScratchPrefix
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || parent != filepath.Clean(p.runtimeDir) ||
		!validName {
		return domain.PreconditionFailed
	}
	state, err := p.InspectDarwinVerification(ctx, lease)
	if err != nil {
		return err
	}
	if state != domain.ProcessAbsent {
		return domain.PreconditionFailed
	}
	physical, _, parentInfo, err := workspacefs.ResolveRoot(parent)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || physical != parent {
		return errors.Join(domain.PreconditionFailed, err)
	}
	root, err := os.OpenRoot(parent)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	actualParent, err := root.Stat(".")
	if err != nil || !os.SameFile(parentInfo, actualParent) {
		return errors.Join(domain.PreconditionFailed, err)
	}
	entry, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !entry.IsDir() || entry.Mode().Perm()&0077 != 0 {
		return errors.Join(domain.PreconditionFailed, err)
	}
	scratch, err := root.OpenRoot(name)
	if err != nil {
		return errors.Join(domain.PreconditionFailed, err)
	}
	defer scratch.Close()
	held, err := scratch.Stat(".")
	if err != nil || !os.SameFile(entry, held) {
		return errors.Join(domain.PreconditionFailed, err)
	}
	actual, key, info, err := workspacefs.ResolveRoot(dir)
	if err != nil || actual != dir || key != lease.ScratchKey || !os.SameFile(held, info) {
		return errors.Join(domain.PreconditionFailed, err)
	}
	contents, err := scratch.Open(".")
	if err != nil {
		return err
	}
	entries, readErr := contents.ReadDir(-1)
	if err := errors.Join(readErr, contents.Close()); err != nil {
		return err
	}
	for _, child := range entries {
		if err := scratch.RemoveAll(child.Name()); err != nil {
			return err
		}
	}
	parentDir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer parentDir.Close()
	current, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !os.SameFile(held, current) {
		return errors.Join(domain.PreconditionFailed, err)
	}
	err = unix.Unlinkat(int(parentDir.Fd()), name, unix.AT_REMOVEDIR)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func validDarwinVerificationTarget(target domain.NativeVerificationTarget) bool {
	return target.RequestID != "" && target.SubmissionID != "" && verificationDigest(target.Revision, 32) &&
		target.Pack.Size > 0 && verificationDigest(target.Pack.SHA256, 32) &&
		(verificationDigest(target.Pack.Tree, 20) || verificationDigest(target.Pack.Tree, 32))
}

func verificationDigest(value string, size int) bool {
	if len(value) != 2*size {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
