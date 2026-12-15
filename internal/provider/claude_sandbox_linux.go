package provider

import (
	"os"
	"path/filepath"
	"strings"

	"agentworkspace/internal/localsandbox"
)

func buildClaudeSandboxCommand(spec claudeSandboxSpec) (claudeSandboxLaunch, error) {
	privateDir := filepath.Join(spec.dir, "profile")
	if err := os.MkdirAll(privateDir, 0700); err != nil {
		return claudeSandboxLaunch{}, err
	}
	var roRoots []string
	if spec.binding != nil && len(spec.binding.files) > 0 {
		roRoots = append(roRoots, filepath.Dir(spec.binding.files[0].path))
	}

	var roBinds []localsandbox.ReadOnlyBind
	if spec.settingsReal != "" {
		roBinds = append(roBinds, localsandbox.ReadOnlyBind{
			Source: spec.settingsReal,
			Target: filepath.Join(privateDir, "settings.json"),
		})
	}
	if spec.claudeJSON != "" {
		roBinds = append(roBinds, localsandbox.ReadOnlyBind{
			Source: spec.claudeJSON,
			Target: filepath.Join(privateDir, ".claude.json"),
		})
	}
	if spec.mcpConfig != "" {
		roBinds = append(roBinds, localsandbox.ReadOnlyBind{
			Source: spec.mcpConfig,
			Target: filepath.Join(privateDir, "mcp.json"),
		})
	}
	args := rewriteLinuxClaudeArgs(spec.args, spec.mcpConfig, privateDir)
	roRoots = append(roRoots, spec.workDir)
	sSpec := localsandbox.Spec{
		WorkingDir:    spec.workDir,
		PrivateDir:    privateDir,
		ReadOnlyRoots: roRoots,

		ReadOnlyBinds: roBinds,
	}
	bin := spec.binding.selection.Path
	execCmd, err := localsandbox.Command(bin, args, sSpec)
	if err != nil {
		return claudeSandboxLaunch{}, err
	}
	fence, err := attachPolicySandboxFence(execCmd)
	if err != nil {
		return claudeSandboxLaunch{}, err
	}
	fence.env = rewriteLinuxClaudeEnv(spec.env, privateDir)
	return claudeSandboxLaunch{cmd: execCmd, fence: fence}, nil
}

func rewriteLinuxClaudeArgs(args []string, mcpConfig, privateDir string) []string {
	out := make([]string, len(args))
	copy(out, args)
	mcpTarget := filepath.Join(privateDir, "mcp.json")
	for i := 0; i+1 < len(out); i++ {
		if out[i] == "--mcp-config" && mcpConfig != "" && out[i+1] == mcpConfig {
			out[i+1] = mcpTarget
		}
	}
	return out
}

func rewriteLinuxClaudeEnv(env []string, privateDir string) []string {
	const containerTmp = "/.agent-workspace/tmp"
	out := make([]string, 0, len(env)+2)
	for _, entry := range env {
		switch {
		case strings.HasPrefix(entry, "HOME="):
			out = append(out, "HOME="+privateDir)
		case strings.HasPrefix(entry, "CLAUDE_CONFIG_DIR="):
			out = append(out, "CLAUDE_CONFIG_DIR="+privateDir)
		case strings.HasPrefix(entry, "TMPDIR="):
			out = append(out, "TMPDIR="+containerTmp)
		case strings.HasPrefix(entry, "CLAUDE_CODE_TMPDIR="):
			out = append(out, "CLAUDE_CODE_TMPDIR="+containerTmp)
		default:
			out = append(out, entry)
		}
	}
	return out
}
