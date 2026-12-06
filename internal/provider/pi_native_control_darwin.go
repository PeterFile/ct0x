package provider

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"

	"agentworkspace/internal/domain"

	"golang.org/x/sys/unix"
)

var darwinPiReleases = map[string]struct {
	binaryHash string
	platform   string
	digest     string
}{
	"amd64": {
		"8b77c6dc77e0700be1c4fd7588e59ffdad1b5a032ed521c1a07a3db6ef370b3b", "darwin-x64",
		"7ec59a02fff9562f6354274ad070ba35f8e0998b3b111eb27ad3de579ffb6c65",
	},
	"arm64": {
		"a9e9d1f07b9a36f40948e67cd242952d0dea40a625167996b72b13db810b4cdc", "darwin-arm64",
		"36e909adf35c2734a2a52b3d65b7dbfb83f2278f306d51b7e32c5045516dfb7f",
	},
}

type darwinPiArtifact struct {
	name   string
	digest string
}

type nativePiOptions struct {
	dial          nativeModelDial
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
	verification   *domain.DarwinVerificationLease
	permitTried    bool
	workerAbsent   bool
	broker         *piNativeBroker
	egress         *nativeModelEgress
	mcp            *http.Server
	closeHome      func()
	extension      string
	bindingDir     string
	scratch        string
	activationHash string
	closeOnce      sync.Once
	closeErr       error
}

func nativePiCandidate(binding *executableBinding) bool {
	_, supportedArch := darwinPiReleases[runtime.GOARCH]
	return supportedArch && binding != nil && binding.fromMetadata && binding.selection.Version == nativePiVersion
}

func nativePiReadiness(binding *executableBinding) *domain.NativeExecutionReadiness {
	switch {
	case !nativePiCandidate(binding) || binding.contentSHA256 != darwinPiReleases[runtime.GOARCH].binaryHash || !binding.current():
		return &domain.NativeExecutionReadiness{Reason: "Pi 原生工作树需要已验证的 macOS Pi " + nativePiVersion}
	case !binding.accountReady || binding.piAccount.model.Provider != nativePiProvider:
		return &domain.NativeExecutionReadiness{Reason: "Pi 原生工作树需要已检测的 OpenAI Codex 登录配置"}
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
	if !account.model.Valid() || account.model.Provider != nativePiProvider ||
		(req.Model != "" && !piModelMatches(account.model, req.Model)) {
		return piAccountBinding{}, domain.Problem{Code: domain.Unavailable, Message: "Pi 原生执行仅支持已核验的 OpenAI Codex 登录模型"}
	}
	return account, nil
}

func prepareNativePi(ctx context.Context, p *Provider, run *piRun, req domain.RunRequest, account piAccountBinding,
	opts nativePiOptions) (_ nativePiRun, err error) {
	if check := nativePiReadiness(run.scope.binding); !check.Ready {
		return nil, domain.Problem{Code: domain.Unavailable, Message: check.Reason}
	}
	readOnly := req.DarwinVerification != nil
	if readOnly {
		if err := verifyDarwinPinnedRequest(req, run.dir, "pi"); err != nil {
			return nil, err
		}
	} else if err := verifyDarwinVolumeRequest(req, "pi"); err != nil {
		return nil, err
	}
	executable, err := darwinNativeModelPath(run.scope.binary.Path)
	if err != nil {
		return nil, err
	}
	resources, err := checkedDarwinPiArtifacts(executable)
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

	native := &darwinPiRun{request: req, bindingDir: run.bindingDir, scratch: run.dir}
	defer func() {
		if err != nil {
			_, closeErr := native.close()
			err = errors.Join(err, closeErr)
		}
	}()
	home, auth, alias, cleanup, err := prepareDarwinNativePiHome(control, account.source)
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
		if actual, err := filepath.EvalSymlinks(directory); err != nil || actual != directory || darwinPathsOverlap(directory, req.CWD) {
			return nil, domain.PreconditionFailed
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
	native.egress = nativeModelEgressOnListener(ctx, tls.NewListener(modelListener, &tls.Config{
		Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12,
	}), "", nativeChatGPTOnly, dial)

	native.extension = filepath.Join(control, nativePiToolExtension)
	thin := filepath.Join(run.bindingDir, "pi_thin_mcp.mjs")
	settings, mcpConfig := filepath.Join(home, "settings.json"), filepath.Join(home, "mcp.json")
	tokenPath, caPath := filepath.Join(control, nativePiToolToken), filepath.Join(control, "proxy-ca.pem")
	for _, file := range []struct {
		path string
		data []byte
	}{
		{native.extension, piNativeExtension}, {thin, piExtension}, {tokenPath, []byte(native.broker.Token)},
		{settings, []byte(`{"transport":"sse","retry":{"enabled":false}}`)},
		{mcpConfig, []byte(`{"mcpServers":{},"autoEnableCodemode":false}`)}, {caPath, append(ca, opts.modelCA...)},
	} {
		if err := os.WriteFile(file.path, file.data, 0400); err != nil {
			return nil, err
		}
	}
	sum := sha256.Sum256([]byte(native.broker.Token))
	native.activationHash = hex.EncodeToString(sum[:])
	args, err := appendPiSessionArgs(append(piRPCArgs(sessionDir, thin), "-e", native.extension), sessionDir, req.NativeSessionID)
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
	args = append(args, "--provider", nativePiProvider, "--model", account.model.Model)
	if req.ThinkingLevel != "" {
		args = append(args, "--thinking", req.ThinkingLevel)
	}
	modelAddress, toolsAddress := modelListener.Addr().String(), toolsListener.Addr().String()
	proxy := "https://" + modelAddress
	controlEnv := []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + control, "TMPDIR=" + filepath.Join(control, "tmp"),
		"PI_CODING_AGENT_DIR=" + home, "PI_OFFLINE=1", "DO_NOT_TRACK=1", "HTTP_PROXY=" + proxy, "HTTPS_PROXY=" + proxy,
		"NO_PROXY=127.0.0.1", "NODE_EXTRA_CA_CERTS=" + caPath,
		"AW_PI_NATIVE_URL=http://" + toolsAddress + piNativeToolPath, "AW_PI_NATIVE_TOKEN_FILE=" + tokenPath,
		"AW_PI_NATIVE_ACK_FILE=" + filepath.Join(run.bindingDir, nativePiToolAck)}
	if readOnly {
		controlEnv = append(controlEnv, "AW_PI_NATIVE_READ_ONLY=1")
	}
	loopback := []string{modelAddress, toolsAddress}
	if req.MCPURL != "" {
		server, endpoint, err := startDarwinNativeMCP(ctx, req.MCPURL)
		if err != nil {
			return nil, err
		}
		native.mcp = server
		controlEnv = append(controlEnv, "AW_MEMBER_MCP_URL="+endpoint.String(), "AW_MEMBER_MCP_BINDING_FILE="+run.bindingPath())
		loopback = append(loopback, endpoint.Host)
	}
	controlProfile := darwinNativeProfile{
		readTrees:  []string{home, control, run.bindingDir, sessionDir, req.CWD},
		readFiles:  append([]string{executable, auth}, resources...),
		writeTrees: []string{home, filepath.Join(control, "tmp"), run.bindingDir, sessionDir},
		denyWrites: []string{auth, alias, settings, mcpConfig, thin},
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
	if readOnly {
		workerProfile.denyWrites = []string{req.CWD}
	} else {
		mirror := filepath.Join(filepath.Dir(req.CWD), "mirror")
		workerProfile.readTrees = append(workerProfile.readTrees, mirror)
		workerProfile.writeTrees = append(workerProfile.writeTrees, req.CWD)
		workerProfile.denyWrites = []string{filepath.Join(req.CWD, ".git"), mirror, req.WorktreeVolume.ReviewRoot}
	}
	for _, root := range req.NativeScope.Roots {
		workerProfile.readTrees = append(workerProfile.readTrees, root.Path)
	}
	shellPath, err := installDarwinWorkerTools(ctx, worker, opts.toolchainRoot, &workerProfile)
	if err != nil {
		return nil, err
	}
	workerEnv := []string{"PATH=" + shellPath, "LC_ALL=C", "SHELL=/bin/bash", "HOME=" + worker,
		"TMPDIR=" + filepath.Join(worker, "tmp"), "GOCACHE=" + filepath.Join(worker, "go-cache"),
		"GIT_OPTIONAL_LOCKS=0", "GOTOOLCHAIN=local", "GOPROXY=off"}
	native.worker, err = workerProfile.sandboxedCommand(filepath.Join(control, "worker.sbpl"), self, req.CWD, workerEnv, []string{piNativeWorkerArg})
	if err != nil {
		return nil, err
	}
	return native, nil
}

func checkedDarwinPiArtifacts(executable string) ([]string, error) {
	release := darwinPiReleases[runtime.GOARCH]
	artifacts := []darwinPiArtifact{
		{"package.json", "18b422b7d80f2caa2551d253c0a8409e1caa54b954bfb7d18252e507bb8a0318"},
		{"photon_rs_bg.wasm", "10468181565c56004c867f3a4af96f89a0ef5a63a72f2b5fb12c1f1992a3615c"},
		{filepath.Join("native/darwin/prebuilds", release.platform, "darwin-platform.node"), release.digest},
	}
	files := make([]string, 0, len(artifacts))
	for _, artifact := range artifacts {
		path := filepath.Join(filepath.Dir(executable), artifact.name)
		if canonical, err := filepath.EvalSymlinks(path); err != nil || canonical != path {
			return nil, *executableChanged
		}
		data, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return nil, *executableChanged
		}
		before, statErr := data.Stat()
		if statErr != nil || !before.Mode().IsRegular() || before.Size() > 8<<20 {
			_ = data.Close()
			return nil, *executableChanged
		}
		hash := sha256.New()
		_, readErr := io.CopyN(hash, data, before.Size())
		closeErr := data.Close()
		after, currentErr := os.Lstat(path)
		if readErr != nil || closeErr != nil || currentErr != nil ||
			!os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) ||
			hex.EncodeToString(hash.Sum(nil)) != artifact.digest {
			return nil, *executableChanged
		}
		files = append(files, path)
	}
	return files, nil
}

func prepareDarwinNativePiHome(control, source string) (home, auth, alias string, cleanup func(), _ error) {
	canonical, err := filepath.EvalSymlinks(filepath.Join(source, "auth.json"))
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
