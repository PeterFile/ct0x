package workspacefs

import (
	"context"
	"io/fs"
	"os"
	"strings"
	"unicode"
)

func referencePath(path string) bool {
	if !fs.ValidPath(path) || len(path) > 2048 || strings.IndexFunc(path, unicode.IsControl) >= 0 || privateChangePath(path) {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		switch strings.ToLower(part) {
		case ".local", ".claude", ".claude.json", ".opencode", "node_modules", ".venv", "auth.json", "credentials.json", "id_rsa", "id_ed25519":
			return false
		}
	}
	return true
}

func IsReferenceFile(root string, identity os.FileInfo, path string) bool {
	if !referencePath(path) {
		return false
	}
	dir, err := Open(root, identity)
	if err != nil {
		return false
	}
	defer dir.Close()
	for i, c := range path {
		if c != '/' {
			continue
		}
		info, err := dir.root.Lstat(path[:i])
		if err != nil || !info.IsDir() {
			return false
		}
	}
	info, err := dir.root.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func ReferencePaths(ctx context.Context, root string, identity os.FileInfo, query string) (paths []string, partial bool, err error) {
	dir, err := Open(root, identity)
	if err != nil {
		return nil, false, err
	}
	defer dir.Close()
	query = strings.ToLower(strings.TrimSpace(query))
	visited := 0
	err = fs.WalkDir(dir.root.FS(), ".", func(path string, d fs.DirEntry, problem error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		visited++
		if visited > 100000 || len(paths) >= 100 {
			partial = true
			return fs.SkipAll
		}
		if problem != nil {
			partial = true
			return nil
		}
		if !referencePath(path) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && strings.Contains(strings.ToLower(path), query) {
			paths = append(paths, path)
		}
		return nil
	})
	return
}
