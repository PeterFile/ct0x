//go:build unix

package workspacefs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"
)

var (
	ErrWorktreeDiscardChanged = errors.New("工作树内容或身份已变化，请重新核对丢弃范围")
	ErrWorktreeDiscardPending = errors.New("工作树丢弃尚未确认，请用原确认重试")
	ErrWorktreeDiscardMount   = errors.New("工作树包含其他挂载或无法确认挂载边界，已保留")
)

func InspectWorktreeDiscard(ctx context.Context, source, privateParent string, attemptID domain.ID, worktree domain.Worktree) (WorktreeDiscardInventory, error) {
	var empty WorktreeDiscardInventory
	source, path, err := reviewWorktreePath(ctx, source, privateParent, attemptID, worktree)
	if err != nil {
		return empty, err
	}
	return inspectLinkedWorktreeDiscard(ctx, source, path, worktree.BaseCommit)
}

func inspectLinkedWorktreeDiscard(ctx context.Context, source, path, base string) (WorktreeDiscardInventory, error) {
	var out WorktreeDiscardInventory
	head, err := detachedWorktreeHead(ctx, source, path)
	if err != nil {
		return out, err
	}
	_, sourceKey, _, err := ResolveRoot(source)
	if err != nil {
		return out, err
	}
	root, rootKey, _, err := ResolveRoot(path)
	if err != nil || root != path {
		return out, errors.Join(ErrRootChanged, err)
	}
	admin, adminKey, err := identifyDiscardAdmin(ctx, source, path)
	if err != nil {
		return out, err
	}
	contents, err := inspectWorktreeDiscardContents(ctx, path)
	if err != nil {
		return out, err
	}
	index, err := discardIndexHash(ctx, admin)
	if err != nil {
		return out, err
	}
	if err := checkDiscardAdmin(ctx, source, path, admin, adminKey); err != nil {
		return out, err
	}
	identity := sha256.New()
	for _, key := range []string{sourceKey, rootKey, admin, adminKey, base, head} {
		discardHashField(identity, key)
	}
	digest := sha256.New()
	discardHashField(digest, contents.SHA256)
	discardHashField(digest, index)
	digestKey := fmt.Sprintf("%x", digest.Sum(nil))
	return WorktreeDiscardInventory{Target: WorktreeDiscardTarget{Identity: fmt.Sprintf("%x", identity.Sum(nil)), SHA256: digestKey,
		RootKey: rootKey, SourceKey: sourceKey, AdminPath: admin, AdminKey: adminKey}, Count: contents.Count, Paths: contents.Paths}, nil
}

func identifyDiscardAdmin(ctx context.Context, source, path string) (string, string, error) {
	admin, err := git(ctx, path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", "", err
	}
	admin = strings.TrimSuffix(admin, "\n")
	physical, key, _, err := ResolveRoot(admin)
	if err != nil || physical != admin {
		return "", "", errors.Join(ErrRootChanged, err)
	}
	return admin, key, checkDiscardAdmin(ctx, source, path, admin, key)
}

func checkDiscardAdmin(ctx context.Context, source, path, admin, adminKey string) error {
	common, err := git(ctx, source, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	if filepath.Dir(admin) != filepath.Join(strings.TrimSuffix(common, "\n"), "worktrees") {
		return ErrRootChanged
	}
	actual, key, _, err := ResolveRoot(admin)
	if err != nil || actual != admin || adminKey != key {
		return errors.Join(ErrRootChanged, err)
	}
	root, err := os.OpenRoot(admin)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat("gitdir")
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return errors.Join(ErrRootChanged, err)
	}
	raw, err := root.ReadFile("gitdir")
	if err != nil {
		return err
	}
	target := strings.TrimSuffix(string(raw), "\n")
	if !filepath.IsAbs(target) {
		target = filepath.Join(admin, target)
	}
	if filepath.Clean(target) != filepath.Join(path, ".git") {
		return ErrRootChanged
	}
	return nil
}

func discardIndexHash(ctx context.Context, admin string) (string, error) {
	root, err := os.OpenRoot(admin)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Lstat("index")
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.Join(ErrRootChanged, err)
	}
	return discardRegularHash(ctx, root, "index", info)
}

func discardWorktreePaths(ctx context.Context, source, parent string, attemptID domain.ID, worktree domain.Worktree, expected WorktreeDiscardTarget) (string, string, error) {
	root, key, _, err := ResolveRoot(source)
	if err != nil || root != source || key != expected.SourceKey {
		return "", "", errors.Join(ErrRootChanged, err)
	}
	canonical, path, err := reviewWorktreePath(ctx, source, parent, attemptID, worktree)
	if err != nil || canonical != source {
		return "", "", errors.Join(ErrRootChanged, err)
	}
	return path, filepath.Join(filepath.Dir(path), ".discard-"+string(attemptID)), nil
}

func sameDiscardRoot(path, expected string) error {
	root, key, _, err := ResolveRoot(path)
	if err != nil || root != path || key != expected {
		return errors.Join(ErrRootChanged, err)
	}
	return nil
}

func PrepareWorktreeDiscard(ctx context.Context, source, privateParent string, attemptID domain.ID, worktree domain.Worktree, expected WorktreeDiscardTarget) error {
	original, quarantine, err := discardWorktreePaths(ctx, source, privateParent, attemptID, worktree, expected)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(quarantine); err == nil {
		if err := sameDiscardRoot(quarantine, expected.RootKey); err != nil {
			return err
		}
		registered, err := worktreeRegistered(ctx, source, quarantine)
		if err != nil {
			return err
		}
		if registered {
			return verifyDiscardReady(ctx, source, original, quarantine, worktree.BaseCommit, expected)
		}
		if err := checkDiscardAdmin(ctx, source, original, expected.AdminPath, expected.AdminKey); err != nil {
			return errors.Join(ErrWorktreeDiscardPending, err)
		}
		if err := restoreDiscardWorktree(quarantine, original); err != nil {
			return errors.Join(ErrWorktreeDiscardPending, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	actual, err := inspectLinkedWorktreeDiscard(ctx, source, original, worktree.BaseCommit)
	if err != nil {
		return err
	}
	if actual.Target != expected {
		return ErrWorktreeDiscardChanged
	}
	if _, err := git(ctx, source, "worktree", "move", "--", original, quarantine); err != nil {
		return errors.Join(ErrWorktreeDiscardPending, err)
	}
	return verifyDiscardReady(ctx, source, original, quarantine, worktree.BaseCommit, expected)
}

func verifyDiscardReady(ctx context.Context, source, original, quarantine, base string, expected WorktreeDiscardTarget) error {
	actual, err := inspectLinkedWorktreeDiscard(ctx, source, quarantine, base)
	if err != nil {
		return errors.Join(ErrWorktreeDiscardPending, err)
	}
	if actual.Target == expected {
		return nil
	}
	if actual.Target.Identity != expected.Identity {
		return ErrWorktreeDiscardPending
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		return ErrWorktreeDiscardPending
	}
	if _, err := git(ctx, source, "worktree", "move", "--", quarantine, original); err != nil {
		return errors.Join(ErrWorktreeDiscardPending, err)
	}
	return ErrWorktreeDiscardChanged
}

func FinishWorktreeDiscard(ctx context.Context, source, privateParent string, attemptID domain.ID, worktree domain.Worktree, expected WorktreeDiscardTarget) error {
	original, quarantine, err := discardWorktreePaths(ctx, source, privateParent, attemptID, worktree, expected)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(original); err == nil && info.IsDir() {
		_, key, _, err := ResolveRoot(original)
		if err != nil || key == expected.RootKey {
			return errors.Join(ErrWorktreeDiscardPending, err)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Join(ErrWorktreeDiscardPending, err)
	}
	registered, err := worktreeRegistered(ctx, source, quarantine)
	if err != nil {
		return err
	}
	_, statErr := os.Lstat(quarantine)
	if errors.Is(statErr, os.ErrNotExist) && !registered {
		if info, err := os.Lstat(expected.AdminPath); err == nil && info.IsDir() {
			_, key, _, err := ResolveRoot(expected.AdminPath)
			if err != nil || key == expected.AdminKey {
				return errors.Join(ErrWorktreeDiscardPending, err)
			}
		} else if err == nil || !errors.Is(err, os.ErrNotExist) {
			return errors.Join(ErrWorktreeDiscardPending, err)
		}
		return nil
	}
	if !registered {
		return ErrWorktreeDiscardPending
	}
	if err := checkDiscardAdmin(ctx, source, quarantine, expected.AdminPath, expected.AdminKey); err != nil {
		return errors.Join(ErrWorktreeDiscardPending, err)
	}
	if statErr == nil {
		if err := sameDiscardRoot(quarantine, expected.RootKey); err != nil {
			return err
		}
		if err := checkWorktreeDiscardMounts(ctx, quarantine); err != nil {
			return err
		}
		if err := restoreDiscardMarker(ctx, source, quarantine, expected); err != nil {
			return errors.Join(ErrWorktreeDiscardPending, err)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	if _, err := git(ctx, source, "worktree", "remove", "--force", "--", quarantine); err != nil {
		return errors.Join(ErrWorktreeDiscardPending, err)
	}
	return nil
}

func restoreDiscardMarker(ctx context.Context, source, path string, expected WorktreeDiscardTarget) error {
	marker := filepath.Join(path, ".git")
	if _, err := os.Lstat(marker); errors.Is(err, os.ErrNotExist) {
		temp, err := os.CreateTemp(path, ".discard-marker-")
		if err != nil {
			return err
		}
		defer os.Remove(temp.Name())
		_, writeErr := temp.WriteString("gitdir: " + expected.AdminPath + "\n")
		if err := errors.Join(writeErr, temp.Sync(), temp.Close()); err != nil {
			return err
		}
		if err := sameDiscardRoot(path, expected.RootKey); err != nil {
			return err
		}
		if err := restoreDiscardWorktree(temp.Name(), marker); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	admin, key, err := identifyDiscardAdmin(ctx, source, path)
	if err != nil || admin != expected.AdminPath || key != expected.AdminKey {
		return errors.Join(ErrRootChanged, err)
	}
	return nil
}
