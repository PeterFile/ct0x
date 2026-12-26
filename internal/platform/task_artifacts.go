package platform

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
)

func safeArtifactSegment(name string) bool {
	return fs.ValidPath(name) && name != "." && len(name) <= 255 &&
		!strings.ContainsAny(name, "/\\") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func taskArtifactSlot(assignmentID, delegationID domain.ID) string {
	if delegationID == "" {
		return "owner-" + string(assignmentID)
	}
	return "delegation-" + string(delegationID)
}

func taskArtifactReadDir(dataDir string, projectID, taskID domain.ID) (string, error) {
	if dataDir == "" || !safeArtifactSegment(string(projectID)) || !safeArtifactSegment(string(taskID)) {
		return "", domain.Invalid
	}
	return filepath.Join(dataDir, "task-artifacts", string(projectID), string(taskID)), nil
}

func (s *Service) prepareTaskArtifactSpace(projectID, taskID domain.ID, writeSlot string) (*domain.TaskArtifactSpace, error) {
	readDir, err := taskArtifactReadDir(s.cfg.DataDir, projectID, taskID)
	if err != nil {
		return nil, err
	}
	space := &domain.TaskArtifactSpace{ReadDir: readDir}
	parts := []string{"task-artifacts", string(projectID), string(taskID)}
	if writeSlot != "" {
		if !safeArtifactSegment(writeSlot) {
			return nil, domain.Invalid
		}
		parts = append(parts, writeSlot)
		space.WriteDir = filepath.Join(readDir, writeSlot)
	}
	root, err := os.OpenRoot(s.cfg.DataDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var dir string
	for _, part := range parts {
		dir = filepath.Join(dir, part)
		if err := root.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return nil, domain.Problem{Code: domain.Unavailable, Message: "任务产物目录不可用，请检查目录位置和访问权限"}
		}
	}
	space.Files = scanTaskArtifacts(readDir, "")
	return space, nil
}

func scanTaskArtifacts(readDir, slot string) []domain.TaskArtifactFile {
	if readDir == "" || slot != "" && !safeArtifactSegment(slot) {
		return nil
	}
	path := filepath.Join(readDir, slot)
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || canonical != path {
		return nil
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil
	}
	defer root.Close()
	var files []domain.TaskArtifactFile
	remaining, visited := 8192-2, 0
	fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		visited++
		if visited > 4096 || len(files) >= 64 {
			return fs.SkipAll
		}
		if err != nil || name == "." {
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".") || !safeArtifactSegment(entry.Name()) || strings.Count(name, "/") >= 8 {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		file := domain.TaskArtifactFile{Path: filepath.ToSlash(filepath.Join(slot, name)), SizeBytes: info.Size()}
		encoded, err := json.Marshal(file)
		if err != nil || len(encoded)+1 > remaining {
			return fs.SkipAll
		}
		remaining -= len(encoded) + 1
		files = append(files, file)
		return nil
	})
	return files
}
