package provider

import (
	"os"
	"path/filepath"
	"runtime"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
)

func setupCommand(setup domain.RepositorySetup, private, home string) (setupLaunch, error) {
	source, target := filepath.Join(private, "script"), filepath.Join(home, "setup.sh")
	if err := os.WriteFile(source, setup.Script, 0400); err != nil {
		return setupLaunch{}, err
	}
	mask := filepath.Join(private, "empty")
	if err := os.WriteFile(mask, nil, 0400); err != nil {
		return setupLaunch{}, err
	}
	spec := localsandbox.Spec{
		WorkingDir: setup.Worktree, PrivateDir: home, WritableRoots: []string{setup.Worktree},
		ExpectedRootKeys:   map[string]string{setup.Worktree: setup.RootKey},
		ProtectedPaths:     []string{setup.Source, setup.Common},
		ReadOnlyBinds:      []localsandbox.ReadOnlyBind{{Source: source, Target: target}},
		WorktreeMarkerMask: mask, RestrictExecutables: true, IsolateCompanion: true,
	}
	loader := "/lib64/ld-linux-x86-64.so.2"
	if runtime.GOARCH == "arm64" {
		loader = "/lib/ld-linux-aarch64.so.1"
	}
	for _, tool := range append([]string{loader}, setupTools...) {
		path, err := filepath.EvalSymlinks(tool)
		if err != nil {
			return setupLaunch{}, err
		}
		spec.AuxiliaryExecutables = append(spec.AuxiliaryExecutables, path)
	}
	cmd, err := localsandbox.Command(setupShell, setupArgs(target), spec)
	if err != nil {
		return setupLaunch{}, err
	}
	input, err := os.Open(source)
	if err != nil {
		return setupLaunch{}, err
	}
	gate, err := localsandbox.Attach(cmd)
	if err != nil {
		input.Close()
		return setupLaunch{}, err
	}
	return setupLaunch{cmd: cmd, gate: gate, input: input}, nil
}
