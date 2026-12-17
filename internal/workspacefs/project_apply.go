package workspacefs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

var applyingProjectPaths sync.Map
var ErrProjectApplyUnknown = errors.New("无法核实项目文件写入结果")

func ApplyProjectEdit(ctx context.Context, source NativeInventoryRoot, edit ProjectEdit, recoveryDir string) (out ProjectApplyResult, err error) {
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if !validNativeRoot(source) || !validPath(edit.Path, false) || privateChangePath(edit.Path) || len(source.Protected) != 0 || !filepath.IsAbs(recoveryDir) {
		return out, ErrPath
	}
	for _, file := range []*ProjectFile{edit.Before, edit.After} {
		if file == nil {
			continue
		}
		if file.Mode != file.Mode.Perm() || file.Mode&0400 == 0 {
			return out, ErrConflict
		}
		if len(file.Data) > maxSamplesBytes {
			return out, ErrNativeInventoryLimit
		}
	}
	canonical, key, info, err := ResolveRoot(source.Path)
	if err != nil || canonical != source.Path || key != source.ResourceKey {
		return out, errors.Join(ErrRootChanged, err)
	}
	root, err := Open(source.Path, info)
	if err != nil {
		return out, err
	}
	defer root.Close()
	var journal *projectApplyJournal
	dir, name := path.Dir(edit.Path), path.Base(edit.Path)
	for ancestor := dir; ancestor != "."; ancestor = path.Dir(ancestor) {
		if _, err := root.root.Lstat(path.Join(ancestor, ".git")); !errors.Is(err, os.ErrNotExist) {
			return out, errors.Join(ErrConflict, errors.New("无法排除嵌套 Git 仓库，请单独核对该路径"), err)
		}
	}
	parent, err := openDirAt(root.root, dir)
	if errors.Is(err, os.ErrNotExist) {
		if edit.After == nil {
			key := projectApplyKey(edit.Path)
			for _, entry := range []string{key, "." + key} {
				if _, check := os.Lstat(filepath.Join(recoveryDir, entry)); !errors.Is(check, os.ErrNotExist) {
					return out, errors.Join(ErrConflict, errors.New("原写入目录已变更，请先核对记录"), check)
				}
			}
			return out, nil
		}
		if edit.Before == nil {
			journal, err = reserveProjectApply(root, recoveryDir, edit.Path)
			if err != nil {
				return out, err
			}
			defer journal.dir.Close()
			if journal.prior != nil {
				return out, errors.Join(ErrConflict, errors.New("原写入目录已变更，请先核对记录"))
			}
			if err := syncApplyDirectory(journal.dir, "."); err != nil {
				return out, err
			}
			parent, err = makeProjectParent(root.root, dir)
		}
	}
	if err != nil {
		return out, errors.Join(ErrConflict, err)
	}
	defer parent.Close()
	held, err := parent.Stat(".")
	if err != nil {
		return out, err
	}
	id, err := directoryResourceKey(held)
	if err != nil {
		return out, err
	}
	target := id + "/" + strings.ToLower(name)
	done := make(chan struct{})
	for {
		wait, busy := applyingProjectPaths.LoadOrStore(target, done)
		if !busy {
			break
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-wait.(chan struct{}):
		}
	}
	defer close(done)
	defer applyingProjectPaths.Delete(target)

	current, original, err := readApplyFile(parent, name)
	if err != nil {
		return out, errors.Join(ErrConflict, err)
	}
	out.Current = current
	if journal == nil {
		journal, err = reserveProjectApply(root, recoveryDir, edit.Path)
		if err != nil {
			return out, err
		}
		defer journal.dir.Close()
	}
	out.Result, err = mergeProjectEdit(edit, current)
	stage := ".agent-workspace-apply-" + rand.Text()
	intent := projectApplyIntent{source.ResourceKey, id, edit.Path, path.Join(dir, stage), projectApplyVersion(edit.Before),
		projectApplyVersion(edit.After), projectApplyVersion(current), projectApplyVersion(out.Result), err != nil}
	replayed, journalErr := journal.record(intent, parent, current)
	if journalErr != nil {
		return out, errors.Join(err, journalErr)
	}
	if replayed {
		out.Result = current
		return out, nil
	}
	if err != nil || sameProjectFile(out.Result, current) {
		return out, err
	}
	fd, err := parent.Open(".")
	if err != nil {
		return out, err
	}
	defer fd.Close()
	var candidate os.FileInfo
	if out.Result != nil {
		candidate, err = writeApplyFile(parent, stage, out.Result)
		if err != nil {
			return out, err
		}
		defer removeStage(parent, stage, candidate)
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if err := root.checkRoot(); err != nil {
		return out, err
	}
	now, err := root.root.Lstat(dir)
	if err != nil || !os.SameFile(now, held) {
		return out, errors.Join(ErrConflict, err)
	}
	err = out.install(parent, int(fd.Fd()), name, stage, original, candidate)
	if err != nil {
		return out, err
	}
	out.Applied = true
	now, err = root.root.Lstat(dir)
	if err != nil || !os.SameFile(now, held) {
		return out, errors.Join(ErrConflict, err)
	}
	return out, errors.Join(fd.Sync(), root.checkRoot())
}

func makeProjectParent(root *os.Root, dir string) (*os.Root, error) {
	parent, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for part := range strings.SplitSeq(dir, "/") {
		if err := parent.Mkdir(part, 0755); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, errors.Join(err, parent.Close())
		}
		next, err := openDirAt(parent, part)
		parent.Close()
		if err != nil {
			return nil, err
		}
		parent = next
	}
	return parent, nil
}

func readApplyFile(dir *os.Root, name string) (*ProjectFile, os.FileInfo, error) {
	before, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil || !before.Mode().IsRegular() || before.Mode() != before.Mode().Perm() || before.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, nil, errors.Join(ErrConflict, err)
	}
	if before.Size() > maxSamplesBytes {
		return nil, nil, ErrNativeInventoryLimit
	}
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !sameFileState(before, info) {
		return nil, nil, errors.Join(ErrConflict, err)
	}
	if n, err := unix.Flistxattr(int(f.Fd()), nil); err != nil || n != 0 {
		return nil, nil, errors.Join(errors.New("无法保留文件扩展属性"), err)
	}
	data, err := io.ReadAll(io.LimitReader(f, before.Size()+1))
	if err != nil {
		return nil, nil, err
	}
	after, err := f.Stat()
	if err != nil || int64(len(data)) != before.Size() || !sameFileState(before, after) || after.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, nil, errors.Join(ErrConflict, err)
	}
	return &ProjectFile{data, before.Mode()}, before, nil
}

func writeApplyFile(dir *os.Root, name string, version *ProjectFile) (os.FileInfo, error) {
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(version.Data); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	info, err := f.Stat()
	return info, errors.Join(err, f.Chmod(version.Mode), f.Sync(), f.Close())
}

func (out ProjectApplyResult) install(dir *os.Root, fd int, name, stage string, original, candidate os.FileInfo) error {
	swap := original != nil && candidate != nil
	from, to := stage, name
	if candidate == nil {
		from, to = name, stage
	}
	if candidate != nil {
		info, err := dir.Lstat(stage)
		if err != nil || !os.SameFile(info, candidate) || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return errors.Join(ErrConflict, err)
		}
	}
	if err := renameProjectFile(fd, from, to, swap); err != nil {
		return errors.Join(ErrConflict, err)
	}
	if original != nil {
		displaced, actual, err := readApplyFile(dir, stage)
		if err != nil || !os.SameFile(original, actual) || !sameProjectFile(out.Current, displaced) {
			if swap {
				next, info, inspectErr := readApplyFile(dir, name)
				if inspectErr != nil || !os.SameFile(candidate, info) || !sameProjectFile(out.Result, next) {
					return errors.Join(ErrProjectApplyUnknown, ErrConflict, err, inspectErr)
				}
			}
			if restoreErr := renameProjectFile(fd, stage, name, swap); restoreErr != nil {
				return errors.Join(ErrProjectApplyUnknown, ErrConflict, err, restoreErr)
			}
			return errors.Join(ErrConflict, err)
		}
		if err := removeStage(dir, stage, original); err != nil {
			return errors.Join(ErrProjectApplyUnknown, err)
		}
	}
	actual, info, err := readApplyFile(dir, name)
	if err != nil || !sameProjectFile(actual, out.Result) || candidate != nil && !os.SameFile(info, candidate) {
		return errors.Join(ErrProjectApplyUnknown, ErrConflict, err)
	}
	return nil
}

func (version *ProjectFile) Version() string {
	return projectApplyVersion(version)
}

func projectApplyVersion(version *ProjectFile) string {
	if version == nil {
		return ""
	}
	return fmt.Sprintf("%o-%x", version.Mode, sha256.Sum256(version.Data))
}

type projectApplyIntent struct {
	ResourceKey, ParentKey, Path, Stage string
	Before, After, Current, Result      string
	Conflict                            bool
}

func projectApplyKey(name string) string {
	return fmt.Sprintf("apply-%x", sha256.Sum256([]byte(name)))
}

type projectApplyJournal struct {
	dir      *os.Root
	identity os.FileInfo
	key      string
	prior    *projectApplyIntent
}

func reserveProjectApply(source *Root, private, name string) (*projectApplyJournal, error) {
	private, err := projectRecoveryPath(source, private)
	if err != nil {
		return nil, err
	}
	dir, expected, err := openNativeInventoryStore(private)
	if err != nil {
		return nil, err
	}
	roots := map[string]os.FileInfo{source.path: source.identity, private: expected}
	if err := separateViewDirectories(roots); err != nil || len(roots) != 2 {
		return nil, errors.Join(ErrConflict, err, dir.Close())
	}
	key := projectApplyKey(name)
	journal := &projectApplyJournal{dir: dir, identity: expected, key: key}
	if _, err := dir.Lstat("." + key); !errors.Is(err, os.ErrNotExist) {
		prior, err := readProjectApplyIntent(dir, key)
		if err != nil {
			return nil, errors.Join(ErrConflict, err, dir.Close())
		}
		journal.prior = &prior
	} else if err := dir.Mkdir(key, 0700); err != nil {
		return nil, errors.Join(ErrConflict, err, dir.Close())
	}
	return journal, nil
}

func (j *projectApplyJournal) record(intent projectApplyIntent, parent *os.Root, current *ProjectFile) (bool, error) {
	if prior := j.prior; prior != nil {
		if !prior.Conflict && prior.Path == intent.Path && prior.ResourceKey == intent.ResourceKey && prior.ParentKey == intent.ParentKey &&
			prior.Before == intent.Before && prior.After == intent.After && prior.Result == intent.Current {
			if _, err := parent.Lstat(path.Base(prior.Stage)); errors.Is(err, os.ErrNotExist) {
				return true, nil
			}
		}
		return false, errors.Join(ErrConflict, errors.New("已有写入记录，请核对后再处理"))
	}
	dir, key := j.dir, j.key
	if current != nil {
		if _, err := writeApplyFile(dir, key+"/current", &ProjectFile{current.Data, 0600}); err != nil {
			return false, err
		}
	}
	body, err := json.Marshal(intent)
	if err != nil {
		return false, err
	}
	if _, err := writeApplyFile(dir, key+"/intent.json", &ProjectFile{body, 0600}); err != nil {
		return false, err
	}
	sum := sha256.Sum256(body)
	if _, err := writeApplyFile(dir, "."+key, &ProjectFile{sum[:], 0600}); err != nil {
		return false, errors.Join(ErrConflict, err)
	}
	for _, path := range []string{key, "."} {
		if err := syncApplyDirectory(dir, path); err != nil {
			return false, err
		}
	}
	return false, nativeInventoryStoreUnchanged(dir.Name(), j.identity)
}

func syncApplyDirectory(dir *os.Root, name string) error {
	f, err := dir.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
