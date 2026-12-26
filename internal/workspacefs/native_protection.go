package workspacefs

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

func NativeHostCredentialPaths() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		account, lookupErr := user.Current()
		if lookupErr != nil {
			return nil, ErrRootChanged
		}
		home = account.HomeDir
	}
	if !filepath.IsAbs(home) {
		return nil, ErrRootChanged
	}
	roots := make([]string, 0, 28)
	for _, name := range strings.Fields(".ssh .config .gnupg .aws .kube .netrc .gitconfig .git-credentials .claude.json .opencode") {
		roots = append(roots, filepath.Join(home, name))
	}
	for _, candidate := range []struct{ environment, fallback string }{
		{"CODEX_HOME", ".codex"}, {"PI_CODING_AGENT_DIR", ".pi/agent"}, {"CLAUDE_CONFIG_DIR", ".claude"},
	} {
		path := os.Getenv(candidate.environment)
		if path == "" {
			path = filepath.Join(home, candidate.fallback)
		}
		path, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		roots = append(roots, path, filepath.Join(path, "auth.json"))
	}
	for _, path := range roots {
		real, err := filepath.EvalSymlinks(path)
		if err == nil && real != path {
			roots = append(roots, real)
		} else if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return roots, nil
}
