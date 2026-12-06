//go:build unix

package workspacefs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

var ErrProtected = fmt.Errorf("禁止访问宿主凭据文件: %w", fs.ErrPermission)

func checkHostCredentialTarget(parent *os.Root, name string, leaf os.FileInfo) error {
	protected, err := NativeHostCredentialPaths()
	if err != nil {
		return err
	}
	target := filepath.Join(parent.Name(), name)
	if leaf == nil {
		leaf, err = parent.Lstat(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	var protectedDirs []os.FileInfo
	for _, candidate := range protected {
		relative, err := filepath.Rel(candidate, target)
		if err == nil && filepath.IsLocal(relative) {
			return ErrProtected
		}
		info, err := os.Stat(candidate)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if leaf != nil && os.SameFile(info, leaf) {
			return ErrProtected
		}
		if info.IsDir() {
			protectedDirs = append(protectedDirs, info)
		}
	}
	if len(protectedDirs) == 0 {
		return nil
	}
	held, err := parent.Stat(".")
	if err != nil {
		return err
	}
	for directory := parent.Name(); ; {
		for _, protected := range protectedDirs {
			if os.SameFile(protected, held) {
				return ErrProtected
			}
		}
		up := filepath.Dir(directory)
		if up == directory {
			return nil
		}
		directory = up
		held, err = os.Stat(directory)
		if err != nil {
			return err
		}
	}
}
