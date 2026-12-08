package provider

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"agentworkspace/internal/localsandbox"
)

func startClaudeProxy(ctx context.Context, rtDir string, cfg adapterProxyConfig, loopbackTarget *url.URL) (*adapterProxy, string, string, uint16, error) {
	port := linuxAdapterProxyPort
	if loopbackTarget != nil && loopbackTarget.Port() != "" {
		if parsed, err := strconv.ParseUint(loopbackTarget.Port(), 10, 16); err == nil && parsed > 0 {
			port = uint16(parsed)
		}
	}
	sock := filepath.Join(rtDir, "claude-proxy.sock")
	proxy, err := startLinuxAdapterProxyWithPort(ctx, sock, port, cfg)
	if err != nil {
		return nil, "", "", 0, err
	}
	addr := "127.0.0.1:" + strconv.Itoa(int(port))
	return proxy, addr, sock, port, nil
}

func buildClaudeSandboxCommand(spec claudeSandboxSpec) (claudeSandboxLaunch, error) {
	privateDir := filepath.Join(spec.dir, "profile")
	if err := os.MkdirAll(privateDir, 0700); err != nil {
		return claudeSandboxLaunch{}, err
	}
	var roRoots []string
	if spec.binding != nil && len(spec.binding.files) > 0 {
		roRoots = append(roRoots, filepath.Dir(spec.binding.files[0].path))
	}
	useProxy := spec.proxySock != "" && spec.proxyPort != 0
	var roBinds []localsandbox.ReadOnlyBind
	if spec.settingsReal != "" {
		settingsTarget := filepath.Join(privateDir, ".claude", "settings.json")
		if useProxy {
			settingsTarget = filepath.Join(privateDir, "settings.json")
		} else if err := os.MkdirAll(filepath.Dir(settingsTarget), 0700); err != nil {
			return claudeSandboxLaunch{}, err
		}
		roBinds = append(roBinds, localsandbox.ReadOnlyBind{
			Source: spec.settingsReal,
			Target: settingsTarget,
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
	if spec.systemPromptFile != "" {
		roBinds = append(roBinds, localsandbox.ReadOnlyBind{
			Source: spec.systemPromptFile,
			Target: filepath.Join(privateDir, "system.md"),
		})
	}
	args := rewriteLinuxClaudeArgs(spec.args, spec.mcpConfig, spec.systemPromptFile, privateDir)
	var writableRoots []string
	if spec.writableCWD {
		writableRoots = append(writableRoots, spec.workDir)
	} else {
		roRoots = append(roRoots, spec.workDir)
	}
	sSpec := localsandbox.Spec{
		WorkingDir:    spec.workDir,
		PrivateDir:    privateDir,
		ReadOnlyRoots: roRoots,
		WritableRoots: writableRoots,
		ReadOnlyBinds: roBinds,
	}
	bin := spec.binding.selection.Path
	var execCmd *exec.Cmd
	var err error
	if useProxy {
		envBytes, marshalErr := json.Marshal(rewriteLinuxClaudeEnv(spec.env, privateDir))
		if marshalErr != nil {
			return claudeSandboxLaunch{}, marshalErr
		}
		envFile := filepath.Join(privateDir, "proxy-env.json")
		if writeErr := os.WriteFile(envFile, envBytes, 0400); writeErr != nil {
			return claudeSandboxLaunch{}, writeErr
		}
		execCmd, err = localsandbox.CommandWithPrivateLoopback(bin, args, sSpec, localsandbox.PrivateLoopback{
			Socket:  spec.proxySock,
			Port:    spec.proxyPort,
			EnvFile: envFile,
			Tunnel:  true,
		})
	} else {
		execCmd, err = localsandbox.Command(bin, args, sSpec)
	}
	if err != nil {
		return claudeSandboxLaunch{}, err
	}
	fence, err := attachPolicySandboxFence(execCmd)
	if err != nil {
		return claudeSandboxLaunch{}, err
	}
	return claudeSandboxLaunch{cmd: execCmd, fence: fence}, nil
}

func rewriteLinuxClaudeArgs(args []string, mcpConfig, systemPromptFile, privateDir string) []string {
	out := make([]string, len(args))
	copy(out, args)
	mcpTarget := filepath.Join(privateDir, "mcp.json")
	promptTarget := filepath.Join(privateDir, "system.md")
	for i := 0; i+1 < len(out); i++ {
		switch out[i] {
		case "--mcp-config":
			if mcpConfig != "" && out[i+1] == mcpConfig {
				out[i+1] = mcpTarget
			}
		case "--append-system-prompt-file":
			if systemPromptFile != "" && out[i+1] == systemPromptFile {
				out[i+1] = promptTarget
			}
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
