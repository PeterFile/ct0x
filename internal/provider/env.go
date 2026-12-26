package provider

import "strings"

var leakedProcessEnvKeys = map[string]bool{
	"PWD":            true,
	"OLDPWD":         true,
	"INIT_CWD":       true,
	"GIT_DIR":        true,
	"GIT_WORK_TREE":  true,
	"GIT_COMMON_DIR": true,
}

func cleanProcessEnv(env []string, cwd string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || leakedProcessEnvKeys[key] {
			continue
		}
		out = append(out, entry)
	}
	if cwd != "" {
		out = append(out, "PWD="+cwd)
	}
	return out
}
