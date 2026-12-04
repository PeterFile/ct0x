package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
	"agentworkspace/internal/workspacefs"

	"golang.org/x/sys/unix"
)

const nativeCodexVersion = "0.172.0"

const nativeCodexConfig = `approval_policy = "never"
check_for_update_on_startup = false
cli_auth_credentials_store = "file"
web_search = "disabled"
notify = []
project_doc_max_bytes = 0
[agents]
enabled = false
[analytics]
enabled = false
[features]
plugins = false
apps = false
hooks = false
shell_tool = true
unified_exec = true
view_image = false
multi_agent_v2 = false
code_mode = false
respect_system_proxy = false
system_proxy_fallback = false
`

type codexKernelRun struct {
	cmd                *exec.Cmd
	binary, workerHome string
	protection         []string
	request            domain.RunRequest
	worker             *nativeWorker
	relay              *nativeWorkerRelay
	egress             *nativeModelEgress
	stopMCP            func() error
}

func (*Provider) SupportsNativeExecution(id string) bool {
	return id == "codex" || id == "pi"
}

func codexNativeReadiness(version, _ string) *domain.NativeExecutionReadiness {
	switch {
	case strings.TrimPrefix(version, "codex-cli ") != nativeCodexVersion:
		return &domain.NativeExecutionReadiness{Reason: "原生执行需要已检测的 Codex " + nativeCodexVersion}
	default:
		if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
			return &domain.NativeExecutionReadiness{Reason: "未找到 Linux 内核执行所需的 bubblewrap"}
		}
		abi, _, err := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
		if err != 0 || abi < 4 {
			return &domain.NativeExecutionReadiness{Reason: "Linux 内核执行需要 Landlock ABI 4 或更新版本"}
		}
		return &domain.NativeExecutionReadiness{Ready: true}
	}
}

func prepareNativeCodex(ctx context.Context, binary domain.ProviderSelection, dir string, req domain.RunRequest) (_ nativeCodexRun, err error) {
	if !binary.Bound() {
		return nil, *executableChanged
	}
	if preflight := codexNativeReadiness(binary.Version, binary.Path); !preflight.Ready {
		return nil, domain.Problem{Code: domain.Unavailable, Message: preflight.Reason}
	}
	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "无法确定宿主机凭据保护范围"}
	}
	codexHost := hostDir("CODEX_HOME", ".codex")
	auth, err := filepath.EvalSymlinks(filepath.Join(codexHost, "auth.json"))
	if err != nil {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "原生执行需要可只读挂载的 Codex 登录凭据"}
	}
	stage := filepath.Join(dir, "control")
	worker := filepath.Join(dir, "worker")
	if err := os.Mkdir(stage, 0700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(worker, 0700); err != nil {
		return nil, err
	}
	run := &codexKernelRun{binary: binary.Path, workerHome: worker, request: req}
	run.protection = append(protected, stage)
	defer func() {
		if err != nil {
			_, _ = run.close()
		}
	}()
	run.relay, err = newNativeWorkerRelay(stage)
	if err != nil {
		return nil, err
	}
	run.egress, err = newScopedNativeModelEgress(ctx, stage, nativeChatGPTAndAPI)
	if err != nil {
		return nil, err
	}
	control := nativeCodexControlSpec{
		Profile: codexHome(dir, req.SessionID), ProjectDir: req.CWD, AuthPath: auth,
		ConfigPath: filepath.Join(stage, "config.toml"), EnvironmentsPath: filepath.Join(stage, "environments.toml"),
		EgressSocket: run.egress.SocketPath, WorkerSocket: filepath.Join(stage, "executor.sock"),
	}
	if err := os.MkdirAll(control.Profile, 0700); err != nil {
		return nil, err
	}
	config := nativeCodexConfig
	if req.MCPURL != "" {
		mcp := req
		mcp.MCPURL, err = nativeControlMCPURL(req.MCPURL)
		if err != nil {
			return nil, err
		}
		control.MCPSocket = filepath.Join(stage, "member.sock")
		bridge, err := startNativeControlMCPBridge(ctx, control.MCPSocket, req.MCPURL)
		if err != nil {
			return nil, err
		}
		run.stopMCP = bridge.Close
		config += codexMCPConfig(mcp)
	}
	if err := os.WriteFile(control.ConfigPath, []byte(config), 0600); err != nil {
		return nil, err
	}
	environments := fmt.Sprintf(`default = %s
include_local = false
[[environments]]
id = %s
program = %s
args = [%s, %s]
cwd = %s
initialize_timeout_sec = 8.0
`, strconv.Quote(codexWorkerEnvironment), strconv.Quote(codexWorkerEnvironment), strconv.Quote(nativeControlProgram),
		strconv.Quote(nativeWorkerRelayArg), strconv.Quote(nativeControlWorkerSocket), strconv.Quote(req.CWD))
	if err := os.WriteFile(control.EnvironmentsPath, []byte(environments), 0600); err != nil {
		return nil, err
	}
	run.cmd, err = nativeCodexControlCommand(binary.Path, []string{"app-server", "--strict-config", "--listen", "stdio://"}, control)
	if err != nil {
		return nil, err
	}
	return run, nil
}

func (run *codexKernelRun) command() *exec.Cmd {
	return run.cmd
}

func (run *codexKernelRun) start(ctx context.Context, event func(domain.ProviderEvent) error) error {
	spec := localsandbox.Spec{PrivateDir: run.workerHome, ProtectedPaths: run.protection}
	goToolchain := "/usr/local/go"
	if info, err := os.Stat(filepath.Join(goToolchain, "bin", "go")); err == nil && info.Mode().IsRegular() {
		spec.ToolchainRoots = []string{goToolchain}
	}
	var err error
	run.worker, err = startNativeWorker(ctx, run.request, run.binary, []string{"exec-server", "--listen", "stdio"}, spec,
		run.relay.worker, run.relay.worker, nil, event)
	_ = run.relay.worker.Close()
	if err != nil {
		return domain.Problem{Code: domain.Unavailable, Message: "无法启动并核验 Linux 内核执行端"}
	}
	return run.requireWorker()
}

func (run *codexKernelRun) requireWorker() error {
	if run.worker != nil {
		if alive, err := run.worker.attestation.Alive(); alive && err == nil {
			return nil
		}
	}
	return domain.Problem{Code: domain.Unavailable, Message: "Linux 内核执行端已断开，停止提交执行请求"}
}

func (run *codexKernelRun) close() (*domain.NativeWorkerReceipt, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	receipt, err := run.worker.stop(ctx)
	if run.relay != nil {
		run.relay.close()
	}
	if run.egress != nil {
		err = errors.Join(err, run.egress.Close())
	}
	if run.stopMCP != nil {
		err = errors.Join(err, run.stopMCP())
	}
	return receipt, err
}

func (*Provider) InspectNativeWorker(ctx context.Context, want domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if want.PID <= 1 || want.BootID == "" || want.StartedAt == "" || want.PIDNamespace == "" ||
		want.NetworkNamespace == "" || want.LandlockABI < 4 {
		return domain.ProcessMismatch, nil
	}
	boot, err := bootIdentity()
	if err != nil {
		return "", err
	}
	if boot != want.BootID {
		return domain.ProcessAbsent, nil
	}
	pidfd, err := unix.PidfdOpen(want.PID, 0)
	if errors.Is(err, unix.ESRCH) {
		return domain.ProcessAbsent, nil
	}
	if err != nil {
		return "", err
	}
	defer unix.Close(pidfd)
	start, err := processStart(want.PID)
	if err == nil && start != want.StartedAt {
		return domain.ProcessAbsent, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	fds := []unix.PollFd{{Fd: int32(pidfd), Events: unix.POLLIN}}
	count, err := unix.Poll(fds, 0)
	if err != nil {
		return "", err
	}
	if count > 0 && fds[0].Revents&(unix.POLLIN|unix.POLLHUP) != 0 && fds[0].Revents&(unix.POLLNVAL|unix.POLLERR) == 0 {
		return domain.ProcessAbsent, nil
	}
	if count != 0 || start != want.StartedAt {
		return domain.ProcessMismatch, nil
	}
	return domain.ProcessMatching, nil
}
