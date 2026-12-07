package provider

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

const darwinCodexHelperName = "codex-code-mode-host"
const darwinCodexHelperFD = "AW_CODEX_CODE_MODE_FD"

func init() {
	if filepath.Base(os.Args[0]) != darwinCodexHelperName {
		return
	}
	if len(os.Args) != 3 || os.Args[1] != "--listen" || os.Args[2] != "grpc+stdio://" {
		os.Exit(125)
	}
	fd, err := strconv.Atoi(os.Getenv(darwinCodexHelperFD))
	os.Clearenv()
	if err != nil || fd < 3 || os.Chdir("/") != nil {
		os.Exit(125)
	}
	raw := os.NewFile(uintptr(fd), darwinCodexHelperName)
	conn, err := net.FileConn(raw)
	_ = raw.Close()
	if err != nil {
		os.Exit(125)
	}
	peer, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		os.Exit(125)
	}
	go func() {
		_, _ = io.Copy(peer, os.Stdin)
		_ = peer.CloseWrite()
	}()
	_, err = io.Copy(os.Stdout, peer)
	_ = peer.Close()
	if err != nil {
		os.Exit(125)
	}
	os.Exit(0)
}

type darwinCodexHelper struct {
	controllerPath string
	manifestPath   string
	executablePath string
	probePolicy    string
	scratch        string
	trampolinePath string
	controllerEnd  *os.File
	helperEnd      *os.File
	cmd            *exec.Cmd
	done           chan struct{}
}

func darwinCodexHelperPath(codex string) (string, error) {
	helper := filepath.Join(filepath.Dir(filepath.Dir(codex)), "codex-resources", darwinCodexHelperName)
	if _, err := os.Lstat(helper); os.IsNotExist(err) {
		helper = filepath.Join(filepath.Dir(codex), darwinCodexHelperName)
	}
	info, err := os.Lstat(helper)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 {
		return "", domain.Problem{Code: domain.Unavailable, Message: "无法核验此 Codex 安装附带的 Code Mode 工具宿主"}
	}
	if resolved, err := filepath.EvalSymlinks(helper); err != nil || resolved != helper {
		return "", domain.Problem{Code: domain.Unavailable, Message: "无法核验此 Codex 安装附带的 Code Mode 工具宿主"}
	}
	return helper, nil
}

func prepareDarwinCodexHelper(ctx context.Context, controlDir, launcher string, proof *darwinCodexProof) (*darwinCodexHelper, error) {
	bundle, scratch := filepath.Join(controlDir, "application"), filepath.Join(filepath.Dir(controlDir), "code-mode")
	for _, path := range []string{bundle, scratch} {
		if err := os.Mkdir(path, 0700); err != nil {
			return nil, err
		}
	}
	entrypoint, trampoline := filepath.Join(bundle, "codex"), filepath.Join(bundle, darwinCodexHelperName)
	helper := filepath.Join(scratch, darwinCodexHelperName)
	var manifest string
	for _, artifact := range []struct {
		source executableFile
		dest   string
		digest *string
	}{
		{proof.key.binary, entrypoint, &proof.binarySHA},
		{proof.key.helper, helper, &proof.helperSHA},
	} {
		if err := stageDarwinCodexArtifact(ctx, artifact.source, artifact.dest, artifact.digest); err != nil {
			return nil, err
		}
	}
	if proof.key.manifest.mode != 0 {
		manifest = filepath.Join(controlDir, "codex-package.json")
		if err := stageDarwinCodexArtifact(ctx, proof.key.manifest, manifest, &proof.manifestSHA); err != nil {
			return nil, err
		}
	}
	if err := os.Symlink(launcher, trampoline); err != nil {
		return nil, err
	}
	cmd, err := darwinCodexHelperCommand(filepath.Join(controlDir, "code-mode.sbpl"), helper, scratch, "--listen", "grpc+stdio://")
	if err != nil {
		return nil, err
	}
	syscall.ForkLock.RLock()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err == nil {
		unix.CloseOnExec(fds[0])
		unix.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	return &darwinCodexHelper{controllerPath: entrypoint, manifestPath: manifest, trampolinePath: trampoline, cmd: cmd,
		executablePath: helper, scratch: scratch, probePolicy: filepath.Join(controlDir, "code-mode-probe.sbpl"),
		controllerEnd: os.NewFile(uintptr(fds[0]), "codex-code-mode-control"),
		helperEnd:     os.NewFile(uintptr(fds[1]), "codex-code-mode-helper")}, nil
}

func darwinCodexHelperCommand(ruleFile, executable, scratch string, args ...string) (*exec.Cmd, error) {
	policy := darwinNativeProfile{readTrees: []string{scratch}, readFiles: []string{executable},
		writeTrees: []string{scratch}, denyWrites: []string{executable}, execFiles: []string{executable}}
	env := []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + scratch, "TMPDIR=" + scratch, "CODEX_HOME=" + scratch}
	return policy.sandboxedCommand(ruleFile, executable, scratch, env, args)
}

func (helper *darwinCodexHelper) attachController(cmd *exec.Cmd) {
	cmd.Env = append(cmd.Env, darwinCodexHelperFD+"="+strconv.Itoa(3+len(cmd.ExtraFiles)))
	cmd.ExtraFiles = append(cmd.ExtraFiles, helper.controllerEnd)
}

func (helper *darwinCodexHelper) start(worker domain.ProcessIdentity) error {
	defer helper.closeFiles()
	helper.cmd.Stdin, helper.cmd.Stdout = helper.helperEnd, helper.helperEnd
	helper.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: worker.PGID}
	if err := helper.cmd.Start(); err != nil {
		return domain.Problem{Code: domain.Unavailable, Message: "无法启动 macOS 隔离的 Codex Code Mode 工具宿主"}
	}
	helper.done = make(chan struct{})
	go func() {
		_ = helper.cmd.Wait()
		close(helper.done)
	}()
	identity, err := identify(helper.cmd.Process.Pid)
	if err != nil || identity.PID == worker.PID || identity.PGID != worker.PGID ||
		identity.BootID != worker.BootID || identity.StartedAt == "" {
		return domain.Problem{Code: domain.Unavailable, Message: "无法核验 Codex Code Mode 宿主所在的执行进程组"}
	}
	return nil
}

func (helper *darwinCodexHelper) requireRunning() error {
	if helper == nil {
		return nil
	}
	select {
	case <-helper.done:
		return domain.Problem{Code: domain.Unavailable, Message: "macOS 隔离的 Codex Code Mode 工具宿主已断开"}
	default:
		return nil
	}
}

func (helper *darwinCodexHelper) closeFiles() {
	_ = helper.controllerEnd.Close()
	_ = helper.helperEnd.Close()
}

func (helper *darwinCodexHelper) close() error {
	if helper == nil {
		return nil
	}
	helper.closeFiles()
	if helper.done == nil {
		return nil
	}
	select {
	case <-helper.done:
		return nil
	case <-time.After(time.Second):
	}
	if err := helper.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	select {
	case <-helper.done:
		return nil
	case <-time.After(time.Second):
		return protocolError
	}
}
