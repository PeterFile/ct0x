package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
	"golang.org/x/sys/unix"
)

const darwinCodexColdProbeLimit = 3 * time.Minute
const darwinCodexSandboxABI = "seatbelt-app-server-exec-server-code-mode-stdio/v1"

var darwinCodexProofs darwinCodexProofCache
var darwinCodexProbeNotStopped = errors.New("无法核验 Codex 探测进程组已退出")

type darwinCodexProbeKey struct {
	binary, manifest, helper executableFile
	abi                      string
	stageDevice              uint64
}

type darwinCodexProof struct {
	key                               darwinCodexProbeKey
	binarySHA, manifestSHA, helperSHA string
	staging, helperRPC, appRPC        time.Duration
}

func darwinCodexProbeIdentity(path, root string) (darwinCodexProbeKey, error) {
	fail := domain.Problem{Code: domain.Unavailable, Message: "无法核验 Codex 原生安装及其 Code Mode 工具宿主"}
	var rootStat unix.Stat_t
	osBuild, err := unix.Sysctl("kern.osversion")
	if err != nil || !filepath.IsAbs(root) || unix.Stat(root, &rootStat) != nil || rootStat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return darwinCodexProbeKey{}, fail
	}
	if _, err := os.Stat(darwinSandbox); err != nil {
		return darwinCodexProbeKey{}, domain.Problem{Code: domain.Unavailable, Message: "找不到 macOS Seatbelt 启动器"}
	}
	resolved, err := darwinNativeModelPath(path)
	if err != nil {
		return darwinCodexProbeKey{}, fail
	}
	helper, err := darwinCodexHelperPath(resolved)
	if err != nil {
		return darwinCodexProbeKey{}, fail
	}
	manifest := filepath.Join(filepath.Dir(filepath.Dir(resolved)), "codex-package.json")
	paths := []string{resolved, manifest, helper}
	files := make([]executableFile, len(paths))
	for i, path := range paths {
		if path == manifest && darwinCodexArtifactMissing(path) {
			files[i] = executableFile{path: path}
			continue
		}
		stamp, err := executableStat(path)
		canonical, pathErr := filepath.EvalSymlinks(path)
		if err != nil || pathErr != nil || canonical != path || stamp.mode&unix.S_IFMT != unix.S_IFREG {
			return darwinCodexProbeKey{}, fail
		}
		files[i] = stamp
	}
	return darwinCodexProbeKey{binary: files[0], manifest: files[1], helper: files[2], abi: darwinCodexSandboxABI + "/" + runtime.GOARCH + "/" + osBuild, stageDevice: uint64(rootStat.Dev)}, nil
}

func darwinCodexArtifactMissing(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}

func (key darwinCodexProbeKey) current() bool {
	for _, f := range []executableFile{key.binary, key.manifest, key.helper} {
		if f == key.manifest && f.mode == 0 && darwinCodexArtifactMissing(f.path) {
			continue
		}
		current, err := executableStat(f.path)
		real, pathErr := filepath.EvalSymlinks(f.path)
		if err != nil || pathErr != nil || real != f.path || current != f {
			return false
		}
	}
	return true
}

func openDarwinCodexArtifact(stamp executableFile) (*os.File, error) {
	fd, err := unix.Open(stamp.path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), stamp.path)
	if !matchesDarwinCodexArtifact(f, stamp) {
		_ = f.Close()
		return nil, executableChanged
	}
	return f, nil
}

func matchesDarwinCodexArtifact(f *os.File, stamp executableFile) bool {
	var st unix.Stat_t
	return unix.Fstat(int(f.Fd()), &st) == nil && executableFileFromStat(stamp.path, st) == stamp
}

type darwinCodexArtifactReader struct {
	ctx context.Context
	io.Reader
}

func (r darwinCodexArtifactReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(buf)
}

func codexArtifactDigest(ctx context.Context, stamp executableFile) (string, error) {
	f, err := openDarwinCodexArtifact(stamp)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	written, err := io.CopyN(hash, darwinCodexArtifactReader{ctx: ctx, Reader: f}, stamp.size)
	if err != nil || written != stamp.size {
		return "", errors.Join(executableChanged, err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !matchesDarwinCodexArtifact(f, stamp) {
		return "", executableChanged
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func stageDarwinCodexArtifact(ctx context.Context, source executableFile, dest string, digest *string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	input, err := openDarwinCodexArtifact(source)
	if err != nil {
		return err
	}
	defer input.Close()
	var stagedSHA string
	err = unix.Fclonefileat(int(input.Fd()), unix.AT_FDCWD, dest, 0)
	switch {
	case err == nil:
		err = os.Chmod(dest, 0500)
	case errors.Is(err, unix.EXDEV), errors.Is(err, unix.ENOTSUP):
		var output *os.File
		output, err = os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0500)
		if err == nil {
			hash := sha256.New()
			_, err = io.CopyN(io.MultiWriter(output, hash), darwinCodexArtifactReader{ctx: ctx, Reader: input}, source.size)
			err = errors.Join(err, output.Close())
			stagedSHA = hex.EncodeToString(hash.Sum(nil))
		}
	}
	if err != nil {
		return err
	}
	if !matchesDarwinCodexArtifact(input, source) {
		return executableChanged
	}
	if stagedSHA == "" {
		stamp, err := executableStat(dest)
		if err != nil {
			return err
		}
		stagedSHA, err = codexArtifactDigest(ctx, stamp)
		if err != nil {
			return err
		}
	}
	if *digest != "" && stagedSHA != *digest {
		return executableChanged
	}
	*digest = stagedSHA
	return ctx.Err()
}

func requireDarwinCodexCapability(ctx context.Context, path, root string) (darwinCodexProof, error) {
	key, _, err := darwinCodexProbeTarget(ctx, path, root)
	if err != nil {
		return darwinCodexProof{}, err
	}
	proof, ok := darwinCodexProofs.lookup(key)
	if !ok {
		return darwinCodexProof{}, domain.Problem{Code: domain.Unavailable, Message: "Codex 原生能力尚未通过暂存检测"}
	}
	return proof, nil
}

func darwinCodexProbeTarget(ctx context.Context, path, root string) (darwinCodexProbeKey, string, error) {
	if err := ctx.Err(); err != nil {
		return darwinCodexProbeKey{}, "", err
	}
	if !filepath.IsAbs(root) {
		return darwinCodexProbeKey{}, "", domain.PreconditionFailed
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return darwinCodexProbeKey{}, "", err
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return darwinCodexProbeKey{}, "", err
	}
	key, err := darwinCodexProbeIdentity(path, root)
	return key, root, err
}

func checkDarwinCodexCapability(ctx context.Context, path, root string) (darwinCodexProof, error) {
	key, root, err := darwinCodexProbeTarget(ctx, path, root)
	if err != nil {
		return darwinCodexProof{}, err
	}
	return darwinCodexProofs.check(ctx, key, func(ctx context.Context) (darwinCodexProof, error) {
		proof := darwinCodexProof{key: key}
		if err := probeStagedDarwinCodex(ctx, root, &proof); err != nil {
			return darwinCodexProof{}, err
		}
		if !key.current() {
			return darwinCodexProof{}, executableChanged
		}
		return proof, nil
	})
}

func codexInstalledNativeReadiness(ctx context.Context, _, path, root string) *domain.NativeExecutionReadiness {
	key, _, err := darwinCodexProbeTarget(ctx, path, root)
	if err != nil {
		return &domain.NativeExecutionReadiness{Reason: darwinCodexCapabilityError(err).Error()}
	}
	if _, ok := darwinCodexProofs.lookup(key); ok {
		return &domain.NativeExecutionReadiness{Ready: true}
	}
	return &domain.NativeExecutionReadiness{Pending: true, Reason: "正在检测 Codex 原生暂存执行能力"}
}

func (p *Provider) PrepareNativeCapability(ctx context.Context, selection domain.ProviderSelection) (*domain.NativeExecutionReadiness, error) {
	if selection.ID != "codex" {
		return nil, nil
	}
	binding, _ := p.observedExecutable(selection.ID)
	if binding == nil || binding.selection != selection || !binding.current() {
		return nil, executableChanged
	}
	cold, cancel := context.WithTimeout(ctx, darwinCodexColdProbeLimit)
	defer cancel()
	proof, err := checkDarwinCodexCapability(cold, selection.Path, p.runtimeDir)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	current, _ := p.observedExecutable(selection.ID)
	if current == nil || current.selection != selection || !current.current() || (err == nil && !proof.key.current()) {
		return nil, executableChanged
	}
	if err != nil {
		return &domain.NativeExecutionReadiness{Reason: darwinCodexCapabilityError(err).Message}, nil
	}
	return &domain.NativeExecutionReadiness{Ready: true}, nil
}

func darwinCodexCapabilityError(err error) domain.Problem {
	var problem domain.Problem
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return domain.Problem{Code: domain.Unavailable, Message: "Codex 原生暂存协商超时，请重新检测"}
	case errors.Is(err, executableChanged):
		return *executableChanged
	case errors.As(err, &problem) && problem.Code == domain.Unavailable && problem.Message != protocolError.Message:
		return problem
	default:
		return domain.Problem{Code: domain.Unavailable, Message: "此 Codex 安装未通过 macOS 暂存执行或工具宿主协商"}
	}
}

func probeStagedDarwinCodex(ctx context.Context, root string, proof *darwinCodexProof) (err error) {
	probe, err := os.MkdirTemp(root, "probe-")
	if err != nil {
		return err
	}
	retain := false
	defer func() {
		if !retain {
			err = errors.Join(err, os.RemoveAll(probe))
		}
	}()
	cwd := filepath.Join(probe, "tree")
	if err := os.Mkdir(cwd, 0700); err != nil {
		return err
	}
	_, key, _, err := workspacefs.ResolveRoot(cwd)
	if err != nil {
		return err
	}
	req := domain.RunRequest{ProviderID: "codex", CWD: cwd, NativeScope: &domain.NativeExecutionScope{
		NodeID: "probe", WorkingDir: cwd, Roots: []domain.NativeExecutionRoot{{GrantID: "probe", ResourceKey: key, Path: cwd}},
	}}
	started := time.Now()
	run, err := prepareDarwinCodexStage(ctx, proof, probe, req, "", nil, nil)
	proof.staging = time.Since(started)
	if err != nil {
		return fmt.Errorf("staged assembly after %s: %w", proof.staging, err)
	}
	var w *wire
	defer func() {
		if w != nil {
			exit, absent, _ := w.finish(nil)
			if !absent {
				retain = true
				err = errors.Join(err, protocolError)
			}
			if err != nil {
				err = fmt.Errorf("%w (controller exit %d, absent=%t)", err, exit, absent)
			}
		}
		if _, closeErr := run.close(); closeErr != nil {
			retain = true
			err = errors.Join(err, closeErr)
		}
	}()
	started = time.Now()
	err = probeDarwinCodexHelper(ctx, run.helper)
	proof.helperRPC = time.Since(started)
	if err != nil {
		retain = errors.Is(err, darwinCodexProbeNotStopped)
		return fmt.Errorf("staged Code Mode negotiation after %s, staging %s: %w", proof.helperRPC, proof.staging, err)
	}
	started = time.Now()
	defer func() {
		proof.appRPC = time.Since(started)
		if err != nil {
			err = fmt.Errorf("staged app execution after %s, staging %s, helper %s: %w", proof.appRPC, proof.staging, proof.helperRPC, err)
		}
	}()
	w, err = startWire(ctx, run.controller, func(event domain.ProviderEvent) error {
		if event.Process == nil || !proof.key.current() {
			return executableChanged
		}
		run.bindControl(*event.Process)
		return nil
	})
	if err != nil {
		return fmt.Errorf("staged controller start: %w", err)
	}
	if err := run.launchWorker(ctx, func() error { return nil }); err != nil {
		return fmt.Errorf("staged worker start: %w", err)
	}
	if err := proveDarwinCodexWorker(&codexProtocol{w: w, requireWorker: run.requireWorker}, req); err != nil {
		return fmt.Errorf("staged execution negotiation: %w", err)
	}
	return nil
}

func proveDarwinCodexWorker(protocol *codexProtocol, req domain.RunRequest) error {
	if err := protocol.requireWorker(); err != nil {
		return fmt.Errorf("worker readiness: %w", err)
	}
	if err := protocol.initialize(); err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	info, err := protocol.call("environment/info", map[string]string{"environmentId": codexWorkerEnvironment}, nil)
	if err != nil {
		return fmt.Errorf("environment/info: %w", err)
	}
	var environment struct {
		CWD   string
		Shell struct{ Name, Path string }
	}
	if json.Unmarshal(info, &environment) != nil || environment.Shell.Name == "" || !filepath.IsAbs(environment.Shell.Path) {
		return protocolError
	}
	actual, err := url.Parse(environment.CWD)
	if err != nil || actual.Scheme != "file" || actual.Host != "" || actual.User != nil ||
		actual.Fragment != "" || actual.RawQuery != "" || actual.Path != req.CWD {
		return protocolError
	}
	expected := nativeCodexEnvironment(req.NativeScope)
	open, err := protocol.call("thread/start", map[string]any{"cwd": req.CWD, "approvalPolicy": "never", "environments": []codexEnvironment{*expected}}, nil)
	if err != nil {
		return fmt.Errorf("thread/start: %w", err)
	}
	var result struct {
		Thread struct {
			ID           string
			Ephemeral    *bool
			Status       struct{ Type string }
			Environments []codexEnvironment
		}
	}
	if json.Unmarshal(open, &result) != nil || !nativeID.MatchString(result.Thread.ID) || result.Thread.Ephemeral == nil ||
		*result.Thread.Ephemeral || result.Thread.Status.Type != "idle" || len(result.Thread.Environments) != 1 ||
		!result.Thread.Environments[0].matches(*expected) {
		return protocolError
	}
	const unknown = "00000000-0000-4000-8000-000000000002"
	rejected, err := protocol.callResponse("thread/resume", map[string]string{"threadId": unknown, "cwd": req.CWD}, nil)
	if err != nil {
		return fmt.Errorf("thread/resume: %w", err)
	}
	var rejection struct{ Code int }
	if len(rejected.Result) != 0 || json.Unmarshal(rejected.Error, &rejection) != nil ||
		rejection.Code == 0 || rejection.Code == -32601 || rejection.Code == -32602 {
		return protocolError
	}
	return nil
}

func runProbeHelperProcess(helper *darwinCodexHelper, run func(net.Conn) error) (err error) {
	cmd, err := darwinCodexHelperCommand(helper.probePolicy, helper.executablePath, helper.scratch, "--listen", "grpc+stdio://")
	if err != nil {
		return err
	}
	syscall.ForkLock.RLock()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err == nil {
		unix.CloseOnExec(fds[0])
		unix.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return err
	}
	controller, companion := os.NewFile(uintptr(fds[0]), "probe-control"), os.NewFile(uintptr(fds[1]), "probe-helper")
	defer companion.Close()
	end, err := net.FileConn(controller)
	_ = controller.Close()
	if err != nil {
		return err
	}
	defer end.Close()
	cmd.Stdin, cmd.Stdout, cmd.SysProcAttr = companion, companion, &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	companion.Close()
	identity, identityErr := identify(cmd.Process.Pid)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() {
		end.Close()
		select {
		case wait := <-done:
			if wait != nil && err == nil {
				err = wait
			}
		case <-time.After(time.Second):
			if live, err := identify(cmd.Process.Pid); err == nil && live == identity && live.PID == live.PGID {
				_ = syscall.Kill(-live.PGID, syscall.SIGKILL)
			}
			select {
			case <-done:
			case <-time.After(time.Second):
			}
			err = errors.Join(err, protocolError)
		}
		if !errors.Is(syscall.Kill(-cmd.Process.Pid, 0), syscall.ESRCH) {
			err = errors.Join(err, darwinCodexProbeNotStopped)
		}
	}()
	if identityErr != nil || identity.PID != cmd.Process.Pid || identity.PID != identity.PGID || identity.BootID == "" ||
		identity.StartedAt == "" {
		return protocolError
	}
	return run(end)
}

func probeDarwinCodexHelper(ctx context.Context, helper *darwinCodexHelper) error {
	return runProbeHelperProcess(helper, func(conn net.Conn) error {
		var dialed atomic.Bool
		var protocols http.Protocols
		protocols.SetUnencryptedHTTP2(true)
		transport := &http.Transport{Protocols: &protocols, MaxResponseHeaderBytes: 8192,
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				if !dialed.CompareAndSwap(false, true) {
					return nil, protocolError
				}
				return conn, nil
			}}
		defer transport.CloseIdleConnections()
		opened, err := darwinCodexHelperRPC(ctx, transport, "OpenSession", nil)
		if err != nil {
			return err
		}
		defer opened.Body.Close()
		frame, err := readDarwinCodexHelperFrame(opened.Body)
		if err != nil {
			return err
		}
		lease := darwinCodexFirstProtoBytes(darwinCodexFirstProtoBytes(frame))
		if !nativeID.Match(lease) {
			return protocolError
		}
		leaseField := appendDarwinCodexProtoBytes(nil, 1, lease)
		if err := finishDarwinCodexHelperRPC(ctx, transport, "CloseSession", leaseField, "0"); err != nil {
			return err
		}
		if err := checkDarwinCodexHelperStatus(opened, "0"); err != nil {
			return err
		}
		rejected := appendDarwinCodexProtoBytes(leaseField, 2, []byte("probe"))
		rejected = appendDarwinCodexProtoBytes(rejected, 3, []byte("no-effect"))
		rejected = appendDarwinCodexProtoBytes(rejected, 4, []byte("text(1)"))
		return finishDarwinCodexHelperRPC(ctx, transport, "Execute", rejected, "5")
	})
}

func darwinCodexHelperRPC(ctx context.Context, transport *http.Transport, method string, body []byte) (*http.Response, error) {
	prefix := []byte{0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(prefix[1:], uint32(len(body)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fixture.invalid/codex.code_mode.v1.CodeModeHost/"+method,
		bytes.NewReader(append(prefix, body...)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	res, err := transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if res.ProtoMajor != 2 || res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/grpc" {
		_ = res.Body.Close()
		return nil, protocolError
	}
	return res, nil
}

func readDarwinCodexHelperFrame(r io.Reader) ([]byte, error) {
	var prefix [5]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(prefix[1:])
	if prefix[0] != 0 || size > 4096 {
		return nil, protocolError
	}
	frame := make([]byte, size)
	_, err := io.ReadFull(r, frame)
	return frame, err
}

func appendDarwinCodexProtoBytes(dst []byte, field byte, value []byte) []byte {
	dst = append(dst, field<<3|2)
	dst = binary.AppendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func darwinCodexFirstProtoBytes(frame []byte) []byte {
	if len(frame) < 2 || frame[0] != 10 {
		return nil
	}
	size, consumed := binary.Uvarint(frame[1:])
	if consumed <= 0 || size > uint64(len(frame)-1-consumed) {
		return nil
	}
	return frame[1+consumed : 1+consumed+int(size)]
}

func finishDarwinCodexHelperRPC(ctx context.Context, transport *http.Transport, method string, body []byte, status string) error {
	res, err := darwinCodexHelperRPC(ctx, transport, method, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return checkDarwinCodexHelperStatus(res, status)
}

func checkDarwinCodexHelperStatus(res *http.Response, expected string) error {
	if size, err := io.Copy(io.Discard, io.LimitReader(res.Body, 4096)); err != nil || size >= 4096 {
		return errors.Join(protocolError, err)
	}
	status := res.Trailer.Get("Grpc-Status")
	if status == "" {
		status = res.Header.Get("Grpc-Status")
	}
	if status != expected {
		return protocolError
	}
	return nil
}
