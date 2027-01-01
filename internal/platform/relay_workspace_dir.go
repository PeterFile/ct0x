package platform

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var relayChatIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func relayPrivateDir(root *os.Root, expected os.FileInfo) bool {
	dir, err := root.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	_, err = relayStat(dir, expected, os.ModeDir|0700)
	return err == nil
}

func (s *Service) newRelayWork(chat domain.ID) (string, string, error) {
	if !relayChatIDPattern.MatchString(string(chat)) || runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return "", "", domain.Forbidden
	}
	path, _, current, err := workspacefs.ResolveRoot(s.cfg.DataDir)
	if err != nil || path != s.cfg.DataDir || !os.SameFile(current, s.dataIdentity) {
		return "", "", domain.Forbidden
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return "", "", errRelayFile
	}
	defer root.Close()
	if !relayPrivateDir(root, current) {
		return "", "", errRelayFile
	}
	for _, name := range []string{"direct", string(chat), "work"} {
		if err := root.Mkdir(name, 0700); err != nil && !(name == "direct" && errors.Is(err, os.ErrExist)) {
			return "", "", errRelayFile
		}
		current, err = root.Lstat(name)
		if err != nil || !current.IsDir() {
			return "", "", errRelayFile
		}
		root, err = root.OpenRoot(name)
		if err != nil {
			return "", "", errRelayFile
		}
		defer root.Close()
		if !relayPrivateDir(root, current) {
			return "", "", errRelayFile
		}
		path = filepath.Join(path, name)
	}
	real, key, info, err := workspacefs.ResolveRoot(path)
	if err != nil || real != path || key == "" || !os.SameFile(info, current) {
		return "", "", errRelayFile
	}
	return path, key, nil
}
