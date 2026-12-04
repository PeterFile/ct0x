//go:build unix

package workspacefs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func CleanupPinnedVerificationTree(materializeParent, treePath, resourceKey string) error {
	stagePath := filepath.Dir(treePath)
	name := filepath.Base(stagePath)
	suffix, found := strings.CutPrefix(name, pinnedVerificationStagePrefix)
	number, err := strconv.ParseUint(suffix, 10, 32)
	if !found || err != nil || strconv.FormatUint(number, 10) != suffix || !filepath.IsAbs(treePath) ||
		treePath != filepath.Clean(treePath) || filepath.Base(treePath) != "tree" || filepath.Dir(stagePath) != materializeParent || resourceKey == "" {
		return ErrPinnedVerificationInvalid
	}
	parent, err := openPinnedVerificationPrivateRoot(materializeParent)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, statErr := os.Lstat(materializeParent); errors.Is(statErr, os.ErrNotExist) {
				return nil
			}
		}
		return err
	}
	defer parent.Close()
	stage, stageInfo, err := openPinnedVerificationCleanupDir(parent, name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer stage.Close()
	tree, treeInfo, err := openPinnedVerificationCleanupDir(stage, "tree")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer tree.Close()
	stat := treeInfo.Sys().(*syscall.Stat_t)
	if fmt.Sprintf("workspace:%d:%d", stat.Dev, stat.Ino) != resourceKey {
		return ErrRootChanged
	}
	dir, err := tree.Open(".")
	if err != nil {
		return err
	}
	entries, readErr := dir.ReadDir(-1)
	if err := errors.Join(readErr, dir.Close()); err != nil {
		return err
	}
	for _, entry := range entries {
		if err := tree.RemoveAll(entry.Name()); err != nil {
			return err
		}
	}
	if err := removeStage(stage, "tree", treeInfo); err != nil {
		return err
	}
	return removeStage(parent, name, stageInfo)
}

func openPinnedVerificationCleanupDir(parent *os.Root, name string) (*os.Root, os.FileInfo, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !privateStageDir(info) {
		return nil, nil, ErrRootChanged
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, ErrRootChanged
		}
		return nil, nil, errors.Join(ErrRootChanged, err)
	}
	held, err := root.Stat(".")
	if err != nil || !privateStageDir(held) || !os.SameFile(info, held) {
		return nil, nil, errors.Join(ErrRootChanged, err, root.Close())
	}
	return root, held, nil
}
