package provider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
	"agentworkspace/internal/workspacefs"

	"golang.org/x/sys/unix"
)

const linuxCodexPublicProxyPort = 31808

type nativeCodexOptions struct {
	egress     func(context.Context, string) (*nativeModelEgress, error)
	publicDial *linuxPublicEgressDial
	modelCA    []byte
}

type codexKernelRun struct {
	cmd          *exec.Cmd
	workerHome   string
	protection   []string
	request      domain.RunRequest
	worker       *nativeWorker
	relay        *nativeWorkerRelay
	codeMode     *linuxCodexMode
	egress       *nativeModelEgress
	publicEgress *nativeModelEgress
	publicRelay  *localsandbox.PrivateLoopback
	stopMCP      func() error
}

func (*Provider) SupportsNativeExecution(id string) bool {
	return id == "codex" || id == "pi"
}

func codexNativeReadiness(_, _ string) *domain.NativeExecutionReadiness {
	return linuxCodexKernelReadiness()
}

func linuxCodexKernelReadiness() *domain.NativeExecutionReadiness {
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		return &domain.NativeExecutionReadiness{Reason: "未找到 Linux 内核执行所需的 bubblewrap"}
	}
	abi, _, err := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if err != 0 || abi < 4 {
		return &domain.NativeExecutionReadiness{Reason: "Linux 内核执行需要 Landlock ABI 4 或更新版本"}
	}
	return &domain.NativeExecutionReadiness{Ready: true}
}

func codexInstalledNativeReadiness(ctx context.Context, version, path, _ string) *domain.NativeExecutionReadiness {
	status := linuxCodexKernelReadiness()
	if !status.Ready {
		return status
	}
	installation, err := linuxCodexModeFiles(ctx, path, version)
	if err != nil {
		return &domain.NativeExecutionReadiness{Reason: linuxCodexModeUnavailable.Message}
	}
	if err := probeLinuxCodexInstallation(ctx, installation); err != nil {
		return &domain.NativeExecutionReadiness{Reason: "Codex 工具宿主未在 Linux 内核隔离中完成离线协议核验"}
	}
	return status
}

func prepareNativeCodex(ctx context.Context, binary domain.ProviderSelection, dir string, req domain.RunRequest) (nativeCodexRun, error) {
	return prepareNativeCodexWithOptions(ctx, binary, dir, req, nativeCodexOptions{})
}

func prepareNativeCodexWithOptions(ctx context.Context, binary domain.ProviderSelection, dir string, req domain.RunRequest,
	options nativeCodexOptions) (_ nativeCodexRun, err error) {
	if !binary.Bound() {
		return nil, *executableChanged
	}
	if req.NetworkMode != "" && !req.NetworkMode.Valid() {
		return nil, domain.Invalid
	}
	if preflight := linuxCodexKernelReadiness(); !preflight.Ready {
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
	installDir := filepath.Join(dir, "install")
	if err := os.Mkdir(stage, 0700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(worker, 0700); err != nil {
		return nil, err
	}
	run := &codexKernelRun{workerHome: worker, request: req}
	run.protection = append(protected, stage)
	defer func() {
		if err != nil {
			_, _ = run.close()
			_ = os.RemoveAll(installDir)
		}
	}()
	run.codeMode, err = prepareLinuxCodexMode(ctx, binary, worker, installDir, run.protection)
	if err != nil {
		return nil, err
	}
	run.relay, err = newNativeWorkerRelay(stage)
	if err != nil {
		return nil, err
	}
	egress := options.egress
	if egress == nil {
		dial := nativeModelDialer()
		egress = func(ctx context.Context, stage string) (*nativeModelEgress, error) {
			return newScopedNativeModelEgressWithDial(ctx, stage, nativeChatGPTAndAPI,
				func(ctx context.Context, network, address string) (net.Conn, error) {
					if !run.codeMode.ready.Load() || run.requireWorker() != nil {
						return nil, linuxCodexModeUnavailable
					}
					return dial(ctx, network, address)
				})
		}
	}
	run.egress, err = egress(ctx, stage)
	if err != nil {
		return nil, err
	}
	control := nativeCodexControlSpec{
		Profile: codexHome(dir, req.SessionID), ProjectDir: req.CWD, AuthPath: auth,
		ConfigPath: filepath.Join(stage, "config.toml"), EnvironmentsPath: filepath.Join(stage, "environments.toml"),
		EgressSocket: run.egress.SocketPath, WorkerSocket: filepath.Join(stage, "executor.sock"),
		CodeMode: run.codeMode,
	}
	if len(options.modelCA) != 0 {
		if options.egress == nil {
			return nil, domain.Invalid
		}
		control.FixtureCA = filepath.Join(stage, "fixture-ca.pem")
		if err := os.WriteFile(control.FixtureCA, options.modelCA, 0400); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(control.Profile, 0700); err != nil {
		return nil, err
	}
	shellEnv := []string{"GOTOOLCHAIN=local", "GIT_OPTIONAL_LOCKS=0"}
	if allowPublicEgress(req) {
		run.publicEgress, run.publicRelay, err = prepareLinuxWorkerPublicEgress(ctx, filepath.Join(dir, "public-egress"), worker, linuxCodexPublicProxyPort, options.publicDial)
		if err != nil {
			return nil, err
		}
		shellEnv = append(shellEnv, publicEgressEnv("https://"+nativeControlAddress(linuxCodexPublicProxyPort), "/.agent-workspace/public-egress-ca.pem")...)
	} else {
		shellEnv = append(shellEnv, "GOPROXY=off", "GOSUMDB=off")
	}
	config := nativeCodexTOMLConfig(req, "", "\n[features.code_mode_host]\nenabled = true\ndisable_in_process_fallback = true\n") +
		codexWorkerShellConfig("all", shellEnv)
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
	run.cmd, err = nativeCodexControlCommand(run.codeMode.main.path, []string{"app-server", "--strict-config", "--listen", "stdio://"}, control)
	if err != nil {
		return nil, err
	}
	return run, nil
}

func (run *codexKernelRun) command() *exec.Cmd {
	return run.cmd
}

func (run *codexKernelRun) start(ctx context.Context, event func(domain.ProviderEvent) error) error {
	if run.codeMode == nil {
		return linuxCodexModeUnavailable
	}
	spec := localsandbox.Spec{
		PrivateDir:     run.workerHome,
		ProtectedPaths: run.protection,
		ToolchainRoots: discoverLinuxToolchainRoots("", run.protection),
	}
	_ = run.codeMode.controlEnd.Close()
	binary, args, err := run.codeMode.workerCommand(&spec)
	if err != nil {
		return err
	}
	files := []*os.File{run.codeMode.workerEnd, run.codeMode.readyWriter}
	run.worker, err = startNativeWorkerWithRelay(ctx, run.request, binary, args, spec, run.publicRelay, run.relay.worker, run.relay.worker, nil, event, files...)
	_ = run.relay.worker.Close()
	for _, file := range files {
		_ = file.Close()
	}
	if err != nil {
		return domain.Problem{Code: domain.Unavailable, Message: "无法启动并核验 Linux 内核执行端"}
	}
	if err := run.codeMode.waitReady(ctx); err != nil {
		return err
	}
	return run.requireWorker()
}

func (run *codexKernelRun) requireWorker() error {
	if run.worker != nil && run.codeMode != nil && run.codeMode.ready.Load() {
		if alive, err := run.worker.attestation.Alive(); alive && err == nil {
			return nil
		}
	}
	return domain.Problem{Code: domain.Unavailable, Message: "Linux 内核执行端已断开，停止提交执行请求"}
}

func (run *codexKernelRun) close() (*domain.NativeWorkerReceipt, error) {
	if run.publicEgress != nil {
		run.publicEgress.quiesce()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	receipt, err := run.worker.stop(ctx)
	if run.publicEgress != nil {
		err = errors.Join(err, run.publicEgress.Close())
	}
	if run.codeMode != nil {
		run.codeMode.close()
	}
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
	if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, unix.ESRCH) {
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
