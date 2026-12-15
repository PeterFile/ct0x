package provider

import (
	"path/filepath"

	"agentworkspace/internal/domain"
)

func buildClaudeSandboxCommand(spec claudeSandboxSpec) (claudeSandboxLaunch, error) {
	if !offlineSandboxAvailable() {
		return claudeSandboxLaunch{}, domain.Problem{Code: domain.Unavailable, Message: "找不到 macOS Seatbelt 启动器"}
	}
	readTrees := []string{spec.dir, spec.homeDir, spec.configDir, spec.tmpDir, spec.workDir}
	if spec.binding != nil && len(spec.binding.files) > 0 {
		readTrees = append(readTrees, filepath.Dir(spec.binding.files[0].path))
	}
	var readFiles, denyWrites []string
	if spec.binding != nil {
		for _, f := range spec.binding.files {
			readFiles = append(readFiles, f.path)
			denyWrites = append(denyWrites, f.path)
		}
	}
	if spec.settingsReal != "" {
		readFiles = append(readFiles, spec.settingsReal)
		denyWrites = append(denyWrites, spec.settingsReal, filepath.Join(spec.configDir, "settings.json"))
	}
	if spec.claudeJSON != "" {
		readFiles = append(readFiles, spec.claudeJSON)
		denyWrites = append(denyWrites, spec.claudeJSON, filepath.Join(spec.homeDir, ".claude.json"))
	}
	if spec.mcpConfig != "" {
		readFiles = append(readFiles, spec.mcpConfig)
		denyWrites = append(denyWrites, spec.mcpConfig)
	}
	writeTrees := []string{spec.homeDir, spec.configDir, spec.tmpDir}
	policyPath := filepath.Join(spec.dir, "claude.sb")
	denyWrites = append(denyWrites, policyPath)

	profile := darwinNativeProfile{
		readTrees:  readTrees,
		readFiles:  readFiles,
		writeTrees: writeTrees,
		denyWrites: denyWrites,

		cfprefsRead:  true,
		keychainRead: spec.allowKeychain,
	}
	bin := spec.binding.selection.Path
	cmd, err := profile.sandboxedCommand(policyPath, bin, spec.workDir, spec.env, spec.args)
	if err != nil {
		return claudeSandboxLaunch{}, err
	}
	return claudeSandboxLaunch{cmd: cmd}, nil
}
