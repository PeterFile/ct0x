package workspacefs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

func projectRecoveryPath(source *Root, name string) (string, error) {
	name = filepath.Clean(name)
	for parent := name; ; parent = filepath.Dir(parent) {
		dir, _, info, err := ResolveRoot(parent)
		if errors.Is(err, os.ErrNotExist) && parent != filepath.Dir(parent) {
			continue
		}
		if err != nil || parent == name {
			return dir, err
		}
		tail, err := filepath.Rel(parent, name)
		if err != nil {
			return "", err
		}
		target := filepath.Join(dir, tail)
		for {
			if os.SameFile(info, source.identity) {
				return "", ErrConflict
			}
			if dir == filepath.Dir(dir) {
				return target, os.MkdirAll(target, 0700)
			}
			dir = filepath.Dir(dir)
			info, err = os.Stat(dir)
			if err != nil {
				return "", err
			}
		}
	}
}

func readProjectApplyIntent(recovery *os.Root, key string) (projectApplyIntent, error) {
	var intent projectApplyIntent
	dir, err := openDirAt(recovery, key)
	if err != nil {
		return intent, err
	}
	defer dir.Close()
	info, err := dir.Stat(".")
	if err != nil || !privateStageDir(info) {
		return intent, errors.Join(ErrConflict, err)
	}
	record, _, err := readApplyFile(dir, "intent.json")
	if err != nil || record == nil || record.Mode != 0600 {
		return intent, errors.Join(ErrConflict, err)
	}
	sum := sha256.Sum256(record.Data)
	proof, _, err := readApplyFile(recovery, "."+key)
	if err != nil || proof == nil || proof.Mode != 0600 || !bytes.Equal(proof.Data, sum[:]) {
		return intent, errors.Join(ErrConflict, err)
	}
	if err := json.Unmarshal(record.Data, &intent); err != nil || !validPath(intent.Path, false) || privateChangePath(intent.Path) ||
		key != projectApplyKey(intent.Path) || !validPath(intent.Stage, false) || path.Dir(intent.Stage) != path.Dir(intent.Path) ||
		!strings.HasPrefix(path.Base(intent.Stage), ".agent-workspace-apply-") {
		return intent, errors.Join(ErrConflict, err)
	}
	current, _, err := readApplyFile(dir, "current")
	if err != nil || (current == nil) != (intent.Current == "") {
		return intent, errors.Join(ErrConflict, err)
	}
	if current != nil {
		_, digest, _ := strings.Cut(intent.Current, "-")
		_, saved, _ := strings.Cut(projectApplyVersion(current), "-")
		if current.Mode != 0600 || digest != saved {
			return intent, ErrConflict
		}
	}
	return intent, nil
}

func checkProjectApplyVersion(dir *os.Root, name, version string) error {
	parent, err := openDirAt(dir, path.Dir(name))
	if version == "" && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	file, _, err := readApplyFile(parent, path.Base(name))
	if err != nil || projectApplyVersion(file) != version {
		return errors.Join(ErrConflict, err)
	}
	return nil
}

func inspectProjectTarget(root *os.Root, intent projectApplyIntent) (actual, stage string, err error) {
	parent, err := openDirAt(root, path.Dir(intent.Path))
	if err != nil {
		return "", "", err
	}
	defer parent.Close()
	held, err := parent.Stat(".")
	if err != nil {
		return "", "", err
	}
	key, err := directoryResourceKey(held)
	if err != nil || key != intent.ParentKey {
		return "", "", errors.Join(ErrRootChanged, err)
	}
	current, _, err := readApplyFile(parent, path.Base(intent.Path))
	if err != nil {
		return "", "", err
	}
	displaced, _, err := readApplyFile(parent, path.Base(intent.Stage))
	if err != nil {
		return "", "", err
	}
	latest, err := root.Lstat(path.Dir(intent.Path))
	if err != nil || !os.SameFile(held, latest) {
		return "", "", errors.Join(ErrRootChanged, err)
	}
	return projectApplyVersion(current), projectApplyVersion(displaced), nil
}

func RecordedProjectEdits(work NativeInventoryRoot, recoveryDir string, files []domain.FileChange) ([]string, error) {
	copyDir, err := openProjectViewRoot(work, true)
	if err != nil {
		return nil, err
	}
	defer copyDir.Close()
	dir, identity, err := openNativeInventoryStore(recoveryDir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var recorded []string
	for _, file := range files {
		key := projectApplyKey(file.Path)
		for _, name := range []string{key, "." + key} {
			if _, err := dir.Lstat(name); err == nil {
				recorded = append(recorded, file.Path)
				break
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
	}
	return recorded, errors.Join(copyDir.checkRoot(), nativeInventoryStoreUnchanged(recoveryDir, identity))
}

func InspectProjectApply(ctx context.Context, source, work NativeInventoryRoot, recoveryDir string) (*domain.NativeReconcileReview, error) {
	original, err := openProjectViewRoot(source, false)
	if err != nil {
		return nil, err
	}
	defer original.Close()
	copyDir, err := openProjectViewRoot(work, true)
	if err != nil {
		return nil, err
	}
	defer copyDir.Close()
	recovery, info, err := openNativeInventoryStore(recoveryDir)
	if err != nil {
		return nil, err
	}
	defer recovery.Close()
	roots := map[string]os.FileInfo{source.Path: original.identity, work.Path: copyDir.identity, recoveryDir: info}
	if len(roots) != 3 {
		return nil, ErrConflict
	}
	if err := separateViewDirectories(roots); err != nil {
		return nil, err
	}
	basePath := filepath.Join(recoveryDir, "base")
	base, baseInfo, err := openNativeInventoryStore(basePath)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	items, err := fs.ReadDir(recovery.FS(), ".")
	if err != nil || len(items) > 1+2*maxChangeFiles {
		return nil, errors.Join(ErrNativeInventoryIncomplete, err)
	}
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	if err := encoder.Encode(work.ResourceKey); err != nil {
		return nil, err
	}
	var paths []string
	count := 0
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := item.Name()
		if key == "base" || strings.HasPrefix(key, ".apply-") {
			continue
		}
		if !item.IsDir() || !strings.HasPrefix(key, "apply-") {
			return nil, ErrNativeInventoryIncomplete
		}
		intent, err := readProjectApplyIntent(recovery, key)
		if err != nil || intent.ResourceKey != source.ResourceKey {
			return nil, errors.Join(ErrNativeInventoryIncomplete, err)
		}
		if err := checkProjectApplyVersion(base, intent.Path, intent.Before); err != nil {
			return nil, err
		}
		if err := checkProjectApplyVersion(copyDir.root, intent.Path, intent.After); err != nil {
			return nil, err
		}
		actual, stage, err := inspectProjectTarget(original.root, intent)
		if err != nil {
			return nil, err
		}
		if err := encoder.Encode(struct {
			projectApplyIntent
			Actual, Staged string
		}{intent, actual, stage}); err != nil {
			return nil, err
		}
		count++
		paths = append(paths, intent.Path)
		if stage != "" {
			paths = append(paths, intent.Stage)
		}
	}
	if len(items) != 1+2*count {
		return nil, ErrNativeInventoryIncomplete
	}
	if err := errors.Join(ctx.Err(), original.checkRoot(), copyDir.checkRoot(), nativeInventoryStoreUnchanged(basePath, baseInfo),
		nativeInventoryStoreUnchanged(recoveryDir, info)); err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, nil
	}
	slices.Sort(paths)
	return &domain.NativeReconcileReview{Revision: hex.EncodeToString(digest.Sum(nil)), Count: len(paths), Paths: paths[:min(100, len(paths))]}, nil
}
