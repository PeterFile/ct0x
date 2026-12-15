//go:build unix

package workspacefs

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
)

var (
	ErrPath         = errors.New("工作目录相对路径无效")
	ErrNotDirectory = errors.New("路径祖先不是普通目录或是符号链接")
	ErrConflict     = errors.New("文件内容或物理身份已改变")
)

// This is a conservative lexical prefilter, not filesystem name equivalence.
// Existing components also require the same-parent physical namespace check.
func reservedComponent(name string) bool {
	return strings.EqualFold(name, stagingDirName)
}

func reservedPath(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if reservedComponent(part) {
			return true
		}
	}
	return false
}

func validPath(name string, directory bool) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00") && (directory || name != ".") && !reservedPath(name)
}

// namespaceInfo asks the target filesystem to resolve the canonical spelling in
// the same parent. No Unicode normalization table can substitute for this lookup.
func namespaceInfo(root *os.Root, parent string) (os.FileInfo, error) {
	info, err := root.Lstat(path.Join(parent, stagingDirName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return info, err
}

func reservedEntry(name string, info, namespace os.FileInfo) bool {
	return reservedComponent(name) || info != nil && namespace != nil && os.SameFile(info, namespace)
}

// openDirAt rejects symlinks and physical namespace aliases in every component,
// then pins the final directory. Stable ancestors remain required; this is not CAS.
func openDirAt(root *os.Root, name string) (*os.Root, error) {
	info, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	if name != "." {
		prefix := ""
		for _, part := range strings.Split(name, "/") {
			prefix = path.Join(prefix, part)
			info, err = root.Lstat(prefix)
			if err != nil {
				return nil, err
			}
			namespace, err := namespaceInfo(root, path.Dir(prefix))
			if err != nil {
				return nil, err
			}
			if reservedEntry(part, info, namespace) {
				return nil, ErrPath
			}
			if !info.IsDir() {
				return nil, ErrNotDirectory
			}
		}
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	held, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, held) {
		return nil, errors.Join(ErrConflict, err, dir.Close())
	}
	return dir, nil
}

func sameFileState(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}
