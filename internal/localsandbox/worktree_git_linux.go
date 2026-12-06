package localsandbox

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

func kernelWorktreeGit(view WorktreeGitView, cwd, private string, writable []string, roots []bindRoot, protected []string) (*worktreeGitMounts, error) {
	if !slices.Contains(writable, cwd) {
		return nil, fmt.Errorf("Git 视图只能挂接到获准写入的工作树根目录")
	}
	dir, err := canonicalRoot(view.Directory)
	if err != nil {
		return nil, err
	}
	stage := filepath.Dir(dir)
	if filepath.Dir(stage) != filepath.Dir(private) || filepath.Dir(view.Marker) != stage ||
		filepath.Clean(view.Marker) != view.Marker {
		return nil, fmt.Errorf("Git 视图必须位于工作器自己的私有暂存目录")
	}
	var stageStat unix.Stat_t
	if err := unix.Lstat(stage, &stageStat); err != nil {
		return nil, err
	}
	if stageStat.Uid != uint32(os.Geteuid()) || stageStat.Mode&0077 != 0 || stageStat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, fmt.Errorf("Git 视图的暂存目录必须由当前用户独占")
	}
	if err := exclude(stage, protected); err != nil {
		return nil, err
	}
	for _, root := range roots {
		if overlaps(root.Path, stage) {
			return nil, fmt.Errorf("Git 视图与其他工作器挂载重叠")
		}
	}
	repo, err := identify(dir, true)
	if err != nil {
		return nil, err
	}
	target := filepath.Join(cwd, ".git")
	if _, err := identify(target, false); err != nil {
		return nil, err
	}
	marker, err := boundGitWorktreeMarker(view.Marker, dir, target)
	if err != nil {
		return nil, err
	}
	return &worktreeGitMounts{Directory: repo, Marker: marker}, nil
}

func boundGitWorktreeMarker(path, dir, target string) (bindRoot, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return bindRoot{}, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return bindRoot{}, err
	}
	expected := "gitdir: " + dir + "\n"
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size != int64(len(expected)) {
		return bindRoot{}, fmt.Errorf("Git 视图指针的类型或长度无效")
	}
	content, err := io.ReadAll(io.LimitReader(file, int64(len(expected))+1))
	if string(content) != expected || err != nil {
		return bindRoot{}, errors.Join(fmt.Errorf("Git 视图指针与本次工作器不匹配"), err)
	}
	return bindRoot{Path: target, Device: uint64(st.Dev), Inode: st.Ino}, nil
}
