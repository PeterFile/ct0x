package workspacefs

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func ProjectGitCommon(source string) (string, error) {
	for {
		if _, err := os.Lstat(filepath.Join(source, ".git")); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return "", err
			}
			common, err := authorizedNativeGitCommon(source)
			if err != nil {
				return "", err
			}
			objects, err := os.Lstat(filepath.Join(common, "objects"))
			if err != nil || !objects.IsDir() {
				return "", errors.Join(ErrRootChanged, err)
			}
			return common, nil
		}
		parent := filepath.Dir(source)
		if parent == source {
			return "", nil
		}
		source = parent
	}
}

func authorizedNativeGitCommon(sourceRoot string) (string, error) {
	source, _, err := openNativeGitRoot(sourceRoot)
	if err != nil {
		return "", err
	}
	defer source.Close()
	marker, err := source.Lstat(".git")
	if err != nil {
		return "", errors.Join(ErrRootChanged, err)
	}
	if marker.IsDir() {
		return filepath.Join(sourceRoot, ".git"), nil
	}
	sourceGit, err := nativeGitTarget(source, ".git", "gitdir: ")
	if err != nil {
		return "", err
	}
	admin, _, err := openNativeGitRoot(sourceGit)
	if err != nil {
		return "", err
	}
	defer admin.Close()
	common, err := nativeGitTarget(admin, "commondir", "")
	if errors.Is(err, os.ErrNotExist) {
		return sourceGit, nil
	}
	if err != nil || filepath.Dir(sourceGit) != filepath.Join(common, "worktrees") {
		return "", errors.Join(ErrRootChanged, err)
	}
	target, err := nativeGitTarget(admin, "gitdir", "")
	if err != nil || target != filepath.Join(sourceRoot, ".git") {
		return "", errors.Join(ErrRootChanged, err)
	}
	return common, nil
}

func openNativeGitRoot(path string) (*os.Root, string, error) {
	canonical, key, expected, err := ResolveRoot(path)
	if err != nil || canonical != path {
		return nil, "", errors.Join(ErrRootChanged, err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, "", err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(expected, actual) {
		return nil, "", errors.Join(ErrRootChanged, err, root.Close())
	}
	return root, key, nil
}

func nativeGitTarget(root *os.Root, name, prefix string) (string, error) {
	value, err := readNativeGitLine(root, name, prefix)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(root.Name(), value)
	}
	return filepath.Clean(value), nil
}

func readNativeGitLine(root *os.Root, name, prefix string) (string, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.Join(ErrRootChanged, err)
	}
	const lineLimit = pinnedVerificationPathMax + len("gitdir: ") + 2
	data, err := io.ReadAll(io.LimitReader(file, int64(lineLimit+1)))
	if err != nil {
		return "", err
	}
	value, found := strings.CutPrefix(strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r"), prefix)
	if len(data) > lineLimit || !found || value == "" || strings.ContainsAny(value, "\x00\r\n") {
		return "", ErrRootChanged
	}
	return value, nil
}

func CheckRepositoryRoot(ctx context.Context, source, common string) error {
	root, err := exactWorktreeRoot(ctx, source)
	if err != nil || source != root {
		return errors.Join(ErrRootChanged, err)
	}
	if common != filepath.Join(root, ".git") {
		gitDir, err := git(ctx, root, "rev-parse", "--absolute-git-dir")
		if err != nil || filepath.Dir(strings.TrimSuffix(gitDir, "\n")) != filepath.Join(common, "worktrees") {
			return ErrRootChanged
		}
	}
	return nil
}
