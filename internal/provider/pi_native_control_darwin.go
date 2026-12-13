package provider

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

type nativePiOptions struct {
	dial          nativeModelDial
	publicDial    *darwinPublicEgressDial
	modelCA       []byte
	toolchainRoot string
}

type darwinPiRun struct {
	request        domain.RunRequest
	controller     *exec.Cmd
	worker         *exec.Cmd
	controlID      domain.ProcessIdentity
	workerID       domain.ProcessIdentity
	workerDone     chan struct{}
	workerErr      error
	lease          *domain.WorktreeVolumeLease
	nativeLease    *domain.NativeWorkerLease
	verification   *domain.DarwinVerificationLease
	permitTried    bool
	workerAbsent   bool
	broker         *piNativeBroker
	egress         *nativeModelEgress
	publicEgress   *nativeModelEgress
	modelTarget    *piModelTarget
	mcp            *http.Server
	closeHome      func()
	extension      string
	bindingDir     string
	scratch        string
	activationHash string
	closeOnce      sync.Once
	closeErr       error
}

func nativePiReadiness(binding *executableBinding) *domain.NativeExecutionReadiness {
	switch {
	case !nativePiCandidate(binding) || binding.contentSHA256 == "" || !binding.piNative.ready || !binding.current():
		return &domain.NativeExecutionReadiness{Reason: "当前 Pi 安装尚未通过 macOS 原生控制握手"}
	case !binding.accountReady || !binding.piAccount.model.Valid():
		return &domain.NativeExecutionReadiness{Reason: "Pi 原生工作树需要已检测的可用登录配置"}
	case !offlineSandboxAvailable():
		return &domain.NativeExecutionReadiness{Reason: "找不到 macOS Seatbelt 启动器"}
	default:
		return &domain.NativeExecutionReadiness{Ready: true}
	}
}

func nativePiAccount(binding *executableBinding, req domain.RunRequest) (piAccountBinding, error) {
	if binding == nil || !binding.selection.Bound() || !binding.current() {
		return piAccountBinding{}, *executableChanged
	}
	account := binding.piAccount
	if !binding.accountReady || account.source == "" {
		return piAccountBinding{}, piAccountUnavailable
	}
	if !account.model.Valid() {
		return piAccountBinding{}, domain.Problem{Code: domain.Unavailable, Message: "Pi 原生执行需要已核验的可用登录模型"}
	}
	return account, nil
}

func prepareNativePi(ctx context.Context, p *Provider, run *piRun, req domain.RunRequest, account piAccountBinding,
	opts nativePiOptions) (_ nativePiRun, err error) {
	if check := nativePiReadiness(run.scope.binding); !check.Ready {
		return nil, domain.Problem{Code: domain.Unavailable, Message: check.Reason}
	}
	if req.NetworkMode != "" && !req.NetworkMode.Valid() {
		return nil, domain.Invalid
	}
	readOnly := req.DarwinVerification != nil || !hasWritableNativeRoot(req.NativeScope)
	switch {
	case req.DarwinVerification != nil:
		if err := verifyDarwinPinnedRequest(req, run.dir, "pi"); err != nil {
			return nil, err
		}
	case req.WorktreeVolume != nil:
		if err := verifyDarwinVolumeRequest(req, "pi"); err != nil {
			return nil, err
		}
	default:
		if err := verifyDarwinNativeScopeRequest(req, run.dir, "pi"); err != nil {
			return nil, err
		}
	}
	executable := run.scope.binding.selection.Path
	if err := checkDarwinInstallationOverlap(filepath.Dir(executable), req); err != nil {
		return nil, err
	}
	resources, err := checkedDarwinPiArtifacts(ctx, run.scope.binding)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	self, err = darwinNativeModelPath(self)
	if err != nil {
		return nil, err
	}
	control, worker := filepath.Join(run.dir, "control"), filepath.Join(run.dir, "worker")
	for _, path := range []string{control, filepath.Join(control, "tmp"),
		worker, filepath.Join(worker, "tmp"), filepath.Join(worker, "go-cache")} {
		if err := os.Mkdir(path, 0700); err != nil {
			return nil, err
		}
	}

	modelsPath, err := piOptionalModelsJSON(account.source)
	if err != nil {
		return nil, err
	}
	target := &piModelTarget{}
	native := &darwinPiRun{request: req, bindingDir: run.bindingDir, scratch: run.dir, modelTarget: target}
	defer func() {
		if err != nil {
			_, closeErr := native.close()
			err = errors.Join(err, closeErr)
		}
	}()
	home, auth, alias, cleanup, err := prepareDarwinNativePiHome(control, account.source, strings.HasPrefix(account.baseURL, "http://"))
	if err != nil {
		return nil, err
	}
	native.closeHome = cleanup
	sessionDir := filepath.Join(run.dir, "session")
	if readOnly {
		err = os.Mkdir(sessionDir, 0700)
	} else {
		sessionDir, err = preparePiSessionDir(p.runtimeDir, req.SessionID)
	}
	if err != nil {
		return nil, err
	}
	for _, directory := range []string{run.dir, run.bindingDir, home, sessionDir} {
		actual, err := filepath.EvalSymlinks(directory)
		if err != nil || actual != directory || darwinPathsOverlap(directory, req.CWD) {
			return nil, domain.PreconditionFailed
		}
		for _, root := range req.NativeScope.Roots {
			if darwinPathsOverlap(directory, root.Path) {
				return nil, domain.PreconditionFailed
			}
		}
	}
	toolsListener, err := newDarwinLoopbackListener()
	if err != nil {
		return nil, err
	}
	native.broker, err = newPiNativeBroker(toolsListener, native.inspectWorker, native.signalWorker)
	if err != nil {
		return nil, err
	}
	modelListener, err := newDarwinLoopbackListener()
	if err != nil {
		return nil, err
	}
	cert, ca, err := nativeControlTLS()
	if err != nil {
		return nil, errors.Join(err, modelListener.Close())
	}
	dial := opts.dial
	if dial == nil {
		dial = nativeModelDialer()
	}
	native.egress = modelEgressOnListener(ctx, tls.NewListener(modelListener, &tls.Config{
		Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12,
	}), "", target.destination, dial)

	run.egress = native.egress
	native.extension = filepath.Join(control, nativePiToolExtension)
	thin := filepath.Join(run.bindingDir, "pi_thin_mcp.mjs")
	settings, mcpConfig := filepath.Join(home, "settings.json"), filepath.Join(home, "mcp.json")
	tokenPath, caPath := filepath.Join(control, nativePiToolToken), filepath.Join(control, "proxy-ca.pem")
	files := []struct {
		path string
		data []byte
	}{
		{native.extension, piNativeExtension}, {thin, piExtension}, {tokenPath, []byte(native.broker.Token)},
		{settings, []byte(`{"transport":"sse","retry":{"enabled":false}}`)},
		{mcpConfig, []byte(`{"mcpServers":{},"autoEnableCodemode":false}`)}, {caPath, append(ca, opts.modelCA...)},
	}
	var modelsCopy string
	if modelsPath != "" {
		raw, err := readDarwinPiModelsJSON(modelsPath)
		if err != nil {
			return nil, err
		}
		modelsCopy = filepath.Join(home, "models.json")
		files = append(files, struct {
			path string
			data []byte
		}{modelsCopy, raw})
	}
	for _, file := range files {
		if err := os.WriteFile(file.path, file.data, 0400); err != nil {
			return nil, err
		}
	}
	sum := sha256.Sum256([]byte(native.broker.Token))
	native.activationHash = hex.EncodeToString(sum[:])
	args, err := appendPiSessionArgs(append(piRPCArgs(sessionDir, thin, run.questions), "-e", native.extension), sessionDir, req.NativeSessionID)
	if err != nil {
		return nil, err
	}
	if req.SystemPrompt != "" {
		prompt := filepath.Join(control, "instructions.md")
		if err := os.WriteFile(prompt, []byte(req.SystemPrompt), 0400); err != nil {
			return nil, err
		}
		args = append(args, "--system-prompt", prompt)
	}
	args = append(args, "--provider", account.model.Provider, "--model", account.model.Model)
	if req.ThinkingLevel != "" {
		args = append(args, "--thinking", req.ThinkingLevel)
	}
	modelAddress, toolsAddress := modelListener.Addr().String(), toolsListener.Addr().String()
	proxy := native.egress.piProxy(modelAddress)
	controlEnv := []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + control, "TMPDIR=" + filepath.Join(control, "tmp"),
		"PI_CODING_AGENT_DIR=" + home, "PI_OFFLINE=1", "DO_NOT_TRACK=1", "HTTP_PROXY=" + proxy, "HTTPS_PROXY=" + proxy,
		"NODE_EXTRA_CA_CERTS=" + caPath,
		"AW_PI_NATIVE_URL=http://" + toolsAddress + piNativeToolPath, "AW_PI_NATIVE_TOKEN_FILE=" + tokenPath,
		"AW_PI_NATIVE_ACK_FILE=" + filepath.Join(run.bindingDir, nativePiToolAck)}
	if readOnly {
		controlEnv = append(controlEnv, "AW_PI_NATIVE_READ_ONLY=1")
	}
	loopback := []string{modelAddress, toolsAddress}
	bypass := toolsAddress
	if req.MCPURL != "" {
		server, endpoint, err := startDarwinNativeMCP(ctx, req.MCPURL)
		if err != nil {
			return nil, err
		}
		native.mcp = server
		controlEnv = append(controlEnv, "AW_MEMBER_MCP_URL="+endpoint.String(), "AW_MEMBER_MCP_BINDING_FILE="+run.bindingPath())
		loopback = append(loopback, endpoint.Host)
		bypass += "," + endpoint.Host
	}
	native.egress.piBypass = strings.Split(bypass, ",")
	controlEnv = append(controlEnv, "NO_PROXY="+bypass)
	denyWrites := []string{auth, alias, settings, mcpConfig, thin}
	if modelsCopy != "" {
		denyWrites = append(denyWrites, modelsCopy)
	}
	controlProfile := darwinNativeProfile{
		readTrees:  []string{home, control, run.bindingDir, sessionDir, req.CWD},
		readFiles:  append([]string{executable, auth}, resources...),
		writeTrees: []string{home, filepath.Join(control, "tmp"), run.bindingDir, sessionDir},
		denyWrites: denyWrites,
		execFiles:  []string{executable}, loopback: loopback,
	}
	for _, root := range req.NativeScope.Roots {
		if root.Path != req.CWD {
			controlProfile.metadataTrees = append(controlProfile.metadataTrees, root.Path)
		}
	}
	native.controller, err = controlProfile.sandboxedCommand(filepath.Join(control, "pi.sbpl"), executable, req.CWD, controlEnv, args)
	if err != nil {
		return nil, err
	}
	workerProfile := darwinNativeProfile{
		readTrees: []string{worker}, readFiles: []string{self}, writeTrees: []string{worker},
	}
	applyDarwinWorkerRoots(&workerProfile, req, readOnly)
	shellPath, err := installDarwinWorkerTools(ctx, worker, opts.toolchainRoot, &workerProfile)
	if err != nil {
		return nil, err
	}
	workerEnv := []string{"PATH=" + shellPath, "LC_ALL=C", "SHELL=/bin/bash", "HOME=" + worker,
		"TMPDIR=" + filepath.Join(worker, "tmp"), "GOCACHE=" + filepath.Join(worker, "go-cache"),
		"GIT_OPTIONAL_LOCKS=0", "GOTOOLCHAIN=local"}
	if allowPublicEgress(req) {
		publicDial := defaultDarwinPublicEgressDial()
		if opts.publicDial != nil {
			publicDial = *opts.publicDial
		}
		publicCA := filepath.Join(worker, "public-egress-ca.pem")
		native.publicEgress, err = startDarwinPublicEgress(ctx, publicCA, publicDial)
		if err != nil {
			return nil, err
		}
		address := native.publicEgress.listener.Addr().String()
		proxy := "https://" + address
		curlConfig := filepath.Join(worker, ".curlrc")
		if err := os.WriteFile(curlConfig, fmt.Appendf(nil, "proxy-cacert = %q\n", publicCA), 0400); err != nil {
			return nil, err
		}
		workerProfile.loopback = append(workerProfile.loopback, address)
		workerProfile.denyWrites = append(workerProfile.denyWrites, publicCA, curlConfig)
		workerEnv = append(workerEnv, publicEgressEnv(proxy, publicCA)...)
	} else {
		workerEnv = append(workerEnv, "GOPROXY=off", "GOSUMDB=off")
	}
	native.worker, err = workerProfile.sandboxedCommand(filepath.Join(control, "worker.sbpl"), self, req.CWD, workerEnv, []string{piNativeWorkerArg})
	if err != nil {
		return nil, err
	}
	return native, nil
}

func checkedDarwinPiArtifacts(ctx context.Context, binding *executableBinding) ([]string, error) {
	files := make([]string, 0, len(binding.piNative.assets))
	for _, asset := range binding.piNative.assets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		current, _, err := readDarwinPiAsset(asset.file.path)
		if err != nil || current != asset {
			return nil, executableChanged
		}
		files = append(files, asset.file.path)
	}
	return files, nil
}

func prepareDarwinNativePiHome(control, source string, local bool) (home, auth, alias string, cleanup func(), _ error) {
	canonical, err := filepath.EvalSymlinks(filepath.Join(source, "auth.json"))
	if local && os.IsNotExist(err) {
		home = filepath.Join(control, "pi-home")
		auth = filepath.Join(home, "auth.json")
		if err := os.Mkdir(home, 0700); err != nil {
			return "", "", "", nil, err
		}
		if err := os.WriteFile(auth, []byte("{}"), 0400); err != nil {
			return "", "", "", nil, err
		}
		return home, auth, auth, func() { _ = os.RemoveAll(home) }, nil
	}
	if err != nil {
		return "", "", "", nil, piAccountUnavailable
	}
	before, err := os.Lstat(canonical)
	if err != nil || !privateDarwinPiAuth(before) {
		return "", "", "", nil, piAccountUnavailable
	}
	home, auth, cleanup, err = preparePiHome(control, source)
	if err != nil {
		return "", "", "", nil, domain.Problem{Code: domain.Unavailable, Message: "无法建立同卷只读 Pi 登录凭据视图"}
	}
	alias = filepath.Join(home, "auth.json")
	view, aliasErr := os.Lstat(alias)
	original, authErr := os.Lstat(auth)
	if auth != canonical || aliasErr != nil || authErr != nil || !privateDarwinPiAuth(view) || !privateDarwinPiAuth(original) ||
		!os.SameFile(before, original) || !os.SameFile(original, view) {
		cleanup()
		return "", "", "", nil, piAccountUnavailable
	}
	return home, auth, alias, cleanup, nil
}

func privateDarwinPiAuth(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

func readDarwinPiModelsJSON(path string) ([]byte, error) {
	const maxModelsJSONBytes = 4 << 20
	handle, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, domain.Unavailable
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	var before, after unix.Stat_t
	if unix.Fstat(handle, &before) != nil || before.Mode&unix.S_IFMT != unix.S_IFREG ||
		before.Mode&0077 != 0 || before.Nlink != 1 || before.Uid != uint32(os.Geteuid()) ||
		before.Size < 0 || before.Size > maxModelsJSONBytes {
		return nil, domain.Forbidden
	}
	data, err := io.ReadAll(io.LimitReader(file, before.Size+1))
	if err != nil || int64(len(data)) != before.Size || unix.Fstat(handle, &after) != nil ||
		executableFileFromStat(path, after) != executableFileFromStat(path, before) {
		return nil, domain.Unavailable
	}
	return data, nil
}
