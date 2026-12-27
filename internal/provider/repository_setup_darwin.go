package provider

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"
)

func setupCommand(setup domain.RepositorySetup, private, home string) (setupLaunch, error) {
	tmp := filepath.Join(private, "tmp")
	if err := os.Mkdir(tmp, 0700); err != nil {
		return setupLaunch{}, err
	}
	var profile strings.Builder
	profile.WriteString(`(version 1)
(deny default)
(deny network*)
(deny syscall-unix (syscall-number SYS_setpgid) (syscall-number SYS_setsid) (syscall-number SYS_posix_spawn))
(allow sysctl-read process-fork)
(allow signal process-info* (target same-sandbox))
(allow file-read* (literal "/") (literal "/System/Volumes/Data") (subpath "/System/Library") (subpath "/Library/Apple/System/Library") (subpath "/usr/lib") (literal "/dev/null") (literal "/dev/random") (literal "/dev/urandom") (subpath "/dev/fd"))
(allow file-write* (literal "/dev/null"))
`)
	trees := []string{setup.Worktree, home, tmp}
	tools := append([]string{setupShell}, setupTools...)
	darwinFileRule(&profile, "allow", "process-exec file-read*", "literal", tools)
	darwinFileRule(&profile, "allow", "file-read* file-write*", "subpath", trees)
	darwinFileRule(&profile, "deny", "file-read* file-write*", "subpath", []string{filepath.Join(setup.Worktree, ".git")})
	profile.WriteString("(deny file-link)\n")
	r, w, err := os.Pipe()
	if err != nil {
		return setupLaunch{}, err
	}
	cmd := exec.Command(darwinSandbox, append([]string{"-p", profile.String(), setupShell}, setupArgs("/dev/fd/3")...)...)
	cmd.Dir = setup.Worktree
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + tmp, "PATH=/usr/bin:/bin", "LC_ALL=C"}
	cmd.ExtraFiles = []*os.File{r}
	return setupLaunch{cmd: cmd, input: w}, nil
}
