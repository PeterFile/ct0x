//go:build unix

package workspacefs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

const stagingDirName = ".workspacefs-staging"

var (
	ErrStage       = errors.New("私有暂存目录或文件身份无效或已改变")
	ErrProtected   = fmt.Errorf("禁止访问宿主凭据文件: %w", fs.ErrPermission)
	ErrRootChanged = errors.New("工作目录物理身份已改变或句柄无效")
	ErrClosed      = errors.New("工作目录句柄已关闭")
)

// Root owns an os.Root bound to a trusted path and physical directory identity.
// It is safe for concurrent use; its zero value is not usable. It is not a grant.
// Open must only be called by trusted server code, never with model-supplied roots.
// The mutex covers this instance only, not other handles or external processes.
type Root struct {
	mu       sync.Mutex
	path     string
	identity os.FileInfo
	root     *os.Root
	closed   bool
}

// Open verifies expected against both the current absolute path and a new handle.
// expected must be obtained by the trusted caller from the actual directory.
func Open(path string, expected os.FileInfo) (*Root, error) {
	if !filepath.IsAbs(path) || expected == nil || !expected.IsDir() {
		return nil, ErrRootChanged
	}
	path = filepath.Clean(path)
	if reservedPath(filepath.ToSlash(path)) {
		return nil, ErrPath
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || !os.SameFile(expected, info) {
		return nil, errors.Join(ErrRootChanged, err)
	}
	// Preserve trusted ancestor symlink compatibility, but inspect the resolved
	// ancestry so a symlink cannot conceal a physical namespace component.
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, errors.Join(ErrRootChanged, err)
	}
	name, err := filepath.Rel("/", resolved)
	if err != nil {
		return nil, errors.Join(ErrRootChanged, err)
	}
	filesystem, err := os.OpenRoot("/")
	if err != nil {
		return nil, errors.Join(ErrRootChanged, err)
	}
	defer filesystem.Close()
	handle, err := openDirAt(filesystem, filepath.ToSlash(name))
	if err != nil {
		return nil, errors.Join(ErrRootChanged, err)
	}
	r := &Root{
		path: path, identity: expected, root: handle,
	}
	if err := r.checkRoot(); err != nil {
		return nil, errors.Join(err, handle.Close())
	}
	return r, nil
}

func (r *Root) checkRoot() error {
	if r.closed {
		return ErrClosed
	}
	current, err := os.Lstat(r.path)
	if err != nil || !current.IsDir() || !os.SameFile(r.identity, current) {
		return errors.Join(ErrRootChanged, err)
	}
	held, err := r.root.Stat(".")
	if err != nil || !held.IsDir() || !os.SameFile(r.identity, held) {
		return errors.Join(ErrRootChanged, err)
	}
	return nil
}

// Close waits for operations on this instance and is idempotent.
func (r *Root) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	return r.root.Close()
}

func ResolveRoot(path string) (canonical, resourceKey string, identity os.FileInfo, err error) {
	if !filepath.IsAbs(path) {
		return "", "", nil, ErrPath
	}
	canonical, err = filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return "", "", nil, errors.Join(ErrRootChanged, err)
	}
	identity, err = os.Lstat(canonical)
	if err != nil || !identity.IsDir() {
		return "", "", nil, errors.Join(ErrRootChanged, err)
	}
	resourceKey, err = directoryResourceKey(identity)
	return canonical, resourceKey, identity, err
}

func directoryResourceKey(identity os.FileInfo) (string, error) {
	stat, ok := identity.Sys().(*syscall.Stat_t)
	if !ok {
		return "", ErrRootChanged
	}
	return fmt.Sprintf("workspace:%d:%d", stat.Dev, stat.Ino), nil
}

func privateStageDir(info os.FileInfo) bool {
	if info == nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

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

func openRootVerified(canonical string, info os.FileInfo) (*os.Root, error) {
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !actual.IsDir() || !os.SameFile(info, actual) {
		return nil, errors.Join(ErrRootChanged, err, root.Close())
	}
	return root, nil
}
