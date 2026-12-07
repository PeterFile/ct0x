package provider

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
	"golang.org/x/sys/unix"
)

type darwinCodexRun struct {
	controller      *exec.Cmd
	worker          *exec.Cmd
	control         domain.ProcessIdentity
	workerID        domain.ProcessIdentity
	lease           *domain.WorktreeVolumeLease
	nativeLease     *domain.NativeWorkerLease
	verification    *domain.DarwinVerificationLease
	workerDone      chan struct{}
	workerErr       error
	workerAbsent    bool
	helper          *darwinCodexHelper
	relay           *darwinWorkerRelay
	egress          *nativeModelEgress
	publicEgress    *nativeModelEgress
	mcp             *http.Server
	profile         string
	environments    string
	scratch         string
	request         domain.RunRequest
	permitAttempted bool
	closeOnce       sync.Once
	closed          bool
	closeErr        error
}

func (*Provider) SupportsNativeExecution(id string) bool { return id == "codex" || id == "pi" }

func (p *Provider) InspectNativeWorker(ctx context.Context, want domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !want.Valid() || want.Sandbox != "darwin-seatbelt" {
		return domain.ProcessMismatch, nil
	}
	return p.Inspect(ctx, domain.ProcessIdentity{PID: want.PID, PGID: want.PGID, BootID: want.BootID, StartedAt: want.StartedAt})
}

func prepareNativeCodex(ctx context.Context, binary domain.ProviderSelection, dir string, req domain.RunRequest) (nativeCodexRun, error) {
	return prepareDarwinCodex(ctx, binary, dir, req, nativeModelDialer(), nil)
}

func prepareDarwinCodex(ctx context.Context, binary domain.ProviderSelection, dir string, req domain.RunRequest,
	dial nativeModelDial, extraCA []byte, public ...*darwinPublicEgressDial) (_ nativeCodexRun, err error) {
	if !binary.Bound() {
		return nil, *executableChanged
	}
	if req.NetworkMode != "" && !req.NetworkMode.Valid() {
		return nil, domain.Invalid
	}
	if err := verifyDarwinCodexRequest(req, dir); err != nil {
		return nil, err
	}
	proof, err := requireDarwinCodexCapability(ctx, binary.Path, filepath.Dir(dir))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, darwinCodexCapabilityError(err)
	}
	if proof.binarySHA == "" || proof.helperSHA == "" || (proof.key.manifest.mode != 0 && proof.manifestSHA == "") {
		return nil, domain.PreconditionFailed
	}
	auth, err := darwinCodexAuth()
	if err != nil {
		return nil, err
	}
	run, err := prepareDarwinCodexStage(ctx, &proof, dir, req, auth, dial, extraCA, public...)
	if errors.Is(err, executableChanged) {
		return nil, *executableChanged
	}
	return run, err
}

func prepareDarwinCodexStage(ctx context.Context, proof *darwinCodexProof, dir string, req domain.RunRequest,
	auth string, dial nativeModelDial, extraCA []byte, public ...*darwinPublicEgressDial) (_ *darwinCodexRun, err error) {
	readOnly := req.DarwinVerification != nil || !hasWritableNativeRoot(req.NativeScope)
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil || realDir != dir {
		return nil, domain.PreconditionFailed
	}
	if err := checkDarwinInstallationOverlap(filepath.Dir(proof.key.binary.path), req); err != nil {
		return nil, err
	}
	launcher, err := os.Executable()
	if err != nil {
		return nil, err
	}
	launcher, err = darwinNativeModelPath(launcher)
	if err != nil {
		return nil, err
	}
	controlDir, workerDir := filepath.Join(dir, "control"), filepath.Join(dir, "worker")
	for _, path := range []string{controlDir, filepath.Join(controlDir, "tmp"), workerDir, filepath.Join(workerDir, "tmp")} {
		if err := os.Mkdir(path, 0700); err != nil {
			return nil, err
		}
	}
	profilePath := codexHome(dir, req.SessionID)
	if readOnly {
		profilePath = filepath.Join(controlDir, "profile")
	}
	run := &darwinCodexRun{request: req, profile: profilePath, environments: filepath.Join(controlDir, "environments.toml"), scratch: dir}
	defer func() {
		if err != nil {
			_, _ = run.close()
			err = errors.Join(err, os.RemoveAll(filepath.Join(controlDir, "application")))
		}
	}()
	run.helper, err = prepareDarwinCodexHelper(ctx, controlDir, launcher, proof)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(run.profile, 0700); err != nil {
		return nil, err
	}
	profile, err := filepath.EvalSymlinks(run.profile)
	if err != nil || profile != run.profile {
		return nil, domain.PreconditionFailed
	}
	for _, root := range req.NativeScope.Roots {
		if darwinPathsOverlap(profile, root.Path) {
			return nil, domain.PreconditionFailed
		}
	}
	if !readOnly {
		if err := clearCodexVolumeEnvironment(dir, req.SessionID); err != nil {
			return nil, err
		}
	}
	authLink := filepath.Join(profile, "auth.json")
	run.relay, err = newDarwinWorkerRelay(ctx, dir)
	if err != nil {
		return nil, err
	}
	var caPath, proxyAddress string
	var loopback []string
	if auth != "" {
		if err := darwinCodexLink(auth, authLink); err != nil {
			return nil, err
		}
		caPath = filepath.Join(controlDir, "proxy-ca.pem")
		run.egress, err = startDarwinModelEgress(ctx, caPath, extraCA, nativeChatGPTAndAPI, dial)
		if err != nil {
			return nil, err
		}
		proxyAddress = run.egress.listener.Addr().String()
		loopback = append(loopback, proxyAddress)
	}
	workerPolicy := darwinNativeProfile{readTrees: []string{workerDir},
		readFiles:  []string{run.helper.controllerPath},
		writeTrees: []string{workerDir}}
	if run.helper.manifestPath != "" {
		workerPolicy.readFiles = append(workerPolicy.readFiles, run.helper.manifestPath)
	}
	applyDarwinWorkerRoots(&workerPolicy, req, readOnly)
	path := darwinSystemPath
	if auth != "" {
		path, err = installDarwinWorkerTools(ctx, workerDir, "", &workerPolicy)
		if err != nil {
			return nil, err
		}
	}
	workerEnv := []string{"PATH=" + path, "LC_ALL=C", "SHELL=/bin/bash", "HOME=" + workerDir,
		"TMPDIR=" + filepath.Join(workerDir, "tmp"), "GIT_OPTIONAL_LOCKS=0", "GOTOOLCHAIN=local"}
	if auth != "" && allowPublicEgress(req) {
		publicDial := defaultDarwinPublicEgressDial()
		if len(public) != 0 && public[0] != nil {
			publicDial = *public[0]
		}
		publicCA := filepath.Join(workerDir, "public-egress-ca.pem")
		run.publicEgress, err = startDarwinPublicEgress(ctx, publicCA, publicDial)
		if err != nil {
			return nil, err
		}
		address := run.publicEgress.listener.Addr().String()
		proxy := "https://" + address
		curlConfig := filepath.Join(workerDir, ".curlrc")
		if err := os.WriteFile(curlConfig, fmt.Appendf(nil, "proxy-cacert = %q\n", publicCA), 0400); err != nil {
			return nil, err
		}
		workerPolicy.loopback = append(workerPolicy.loopback, address)
		workerPolicy.denyWrites = append(workerPolicy.denyWrites, publicCA, curlConfig)
		workerEnv = append(workerEnv, publicEgressEnv(proxy, publicCA)...)
	} else {
		workerEnv = append(workerEnv, "GOPROXY=off", "GOSUMDB=off")
	}
	if readOnly {
		workerEnv = append(workerEnv, "GOCACHE="+filepath.Join(workerDir, "gocache"), "GOENV=off")
	}
	config := nativeCodexTOMLConfig(req, "code_mode_host = true\n", "") + codexWorkerShellConfig("none", workerEnv)
	if req.MCPURL != "" {
		server, endpoint, err := startDarwinNativeMCP(ctx, req.MCPURL)
		if err != nil {
			return nil, err
		}
		run.mcp = server
		loopback = append(loopback, endpoint.Host)
		mcp := req
		mcp.MCPURL = endpoint.String()
		config += codexMCPConfig(mcp)
	}
	configPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(configPath, []byte(config), 0400); err != nil {
		return nil, err
	}
	if err := darwinCodexConfigLink(dir, profile, configPath); err != nil {
		return nil, err
	}
	em := fmt.Sprintf(`default = %q
include_local = false
[[environments]]
id = %q
program = %q
args = [%q, %q]
cwd = %q
initialize_timeout_sec = 8.0
`, codexWorkerEnvironment, codexWorkerEnvironment, launcher, darwinWorkerRelayArg, run.relay.socket, req.CWD)
	if err := os.WriteFile(run.environments, []byte(em), 0400); err != nil {
		return nil, err
	}
	envLink := filepath.Join(profile, "environments.toml")
	if err := darwinCodexLink(run.environments, envLink); err != nil {
		return nil, err
	}
	controlPolicy := darwinNativeProfile{readTrees: []string{controlDir, profile, req.CWD},
		readFiles:  []string{configPath, launcher, run.helper.trampolinePath, run.relay.socket},
		writeTrees: []string{profile, filepath.Join(controlDir, "tmp")},
		denyWrites: []string{req.CWD, authLink, filepath.Join(profile, "config.toml"), envLink, run.environments, configPath},
		loopback:   loopback, workerRelay: run.relay.socket, managedPreferences: true}
	for _, root := range req.NativeScope.Roots {
		if root.Path != req.CWD {
			controlPolicy.metadataTrees = append(controlPolicy.metadataTrees, root.Path)
		}
	}
	controlEnv := []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "SHELL=/bin/bash", "HOME=" + controlDir,
		"TMPDIR=" + filepath.Join(controlDir, "tmp"), "CODEX_HOME=" + profile}
	if auth != "" {
		controlPolicy.readFiles = append(controlPolicy.readFiles, auth)
		controlPolicy.denyWrites = append(controlPolicy.denyWrites, auth, caPath)
		controlEnv = append(controlEnv, "CODEX_CA_CERTIFICATE="+caPath, "HTTPS_PROXY=https://"+proxyAddress, "NO_PROXY=127.0.0.1",
			"CODEX_REFRESH_TOKEN_URL_OVERRIDE=https://127.0.0.1:1/oauth/token",
			"CODEX_REVOKE_TOKEN_URL_OVERRIDE=https://127.0.0.1:1/oauth/revoke")
	}
	run.controller, err = controlPolicy.sandboxedCommand(filepath.Join(controlDir, "control.sbpl"), run.helper.controllerPath, req.CWD, controlEnv,
		[]string{"app-server", "--strict-config", "--listen", "stdio://"})
	if err != nil {
		return nil, err
	}
	run.helper.attachController(run.controller)
	run.worker, err = workerPolicy.sandboxedCommand(filepath.Join(controlDir, "worker.sbpl"), run.helper.controllerPath, req.CWD, append(workerEnv, "CODEX_HOME="+workerDir),
		[]string{"exec-server", "--listen", "stdio"})
	if err != nil {
		return nil, err
	}
	return run, nil
}

func verifyDarwinCodexRequest(req domain.RunRequest, scratch string) error {
	switch {
	case req.DarwinVerification != nil:
		return verifyDarwinPinnedRequest(req, scratch, "codex")
	case req.WorktreeVolume != nil:
		return verifyDarwinVolumeRequest(req, "codex")
	default:
		return verifyDarwinNativeScopeRequest(req, scratch, "codex")
	}
}

func checkDarwinInstallationOverlap(installDir string, req domain.RunRequest) error {
	if darwinPathsOverlap(installDir, req.CWD) {
		return domain.Forbidden
	}
	for _, root := range req.NativeScope.Roots {
		if root.Writable && darwinPathsOverlap(installDir, root.Path) {
			return domain.Forbidden
		}
	}
	return nil
}

func applyDarwinWorkerRoots(profile *darwinNativeProfile, req domain.RunRequest, readOnly bool) {
	if req.WorktreeVolume != nil {
		mirror := filepath.Join(filepath.Dir(req.CWD), "mirror")
		profile.readTrees = append(profile.readTrees, mirror)
		profile.writeTrees = append(profile.writeTrees, req.CWD)
		profile.denyWrites = append(profile.denyWrites, filepath.Join(req.CWD, ".git"), mirror, req.WorktreeVolume.ReviewRoot)
		for _, root := range req.NativeScope.Roots {
			if !root.Writable {
				profile.denyWrites = append(profile.denyWrites, root.Path)
			}
		}
	} else {
		if readOnly {
			profile.denyWrites = append(profile.denyWrites, req.CWD)
		}
		for _, root := range req.NativeScope.Roots {
			if !readOnly && root.Writable {
				profile.writeTrees = append(profile.writeTrees, root.Path)
			} else {
				profile.denyWrites = append(profile.denyWrites, root.Path)
			}
		}
	}
	for _, root := range req.NativeScope.Roots {
		profile.readTrees = append(profile.readTrees, root.Path)
	}
}

func verifyDarwinNativeScopeRequest(req domain.RunRequest, scratch, providerID string) error {
	scope := req.NativeScope
	if scope == nil || req.ProviderID != providerID || req.DarwinVerification != nil || req.WorktreeVolume != nil ||
		scope.NodeID == "" || scope.WorkingDir != req.CWD || len(scope.Roots) == 0 ||
		scope.WorktreeGit != nil || scope.GitControlFile != "" {
		return domain.PreconditionFailed
	}
	cwdPath, _, _, err := workspacefs.ResolveRoot(req.CWD)
	if err != nil || cwdPath != req.CWD {
		return domain.PreconditionFailed
	}
	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return err
	}
	protected = append(protected, "/System", "/usr", "/bin", "/sbin", "/private/etc", "/private/var/db", "/dev")
	seen := make(map[string]bool, len(scope.Roots))
	cwdGranted := false
	for _, root := range scope.Roots {
		path, key, _, err := workspacefs.ResolveRoot(root.Path)
		if err != nil || path != root.Path || key == "" || key != root.ResourceKey {
			return domain.PreconditionFailed
		}
		if seen[key] {
			return domain.PreconditionFailed
		}
		seen[key] = true
		if scratch != "" && darwinPathsOverlap(path, scratch) {
			return domain.PreconditionFailed
		}
		for _, private := range protected {
			if darwinPathsOverlap(path, private) {
				return domain.Forbidden
			}
		}
		if path == req.CWD || strings.HasPrefix(req.CWD, path+"/") {
			cwdGranted = true
		}
	}
	if !cwdGranted {
		return domain.PreconditionFailed
	}
	return nil
}

func verifyDarwinPinnedRequest(req domain.RunRequest, scratch, providerID string) error {
	if req.DarwinVerification == nil {
		return domain.PreconditionFailed
	}
	target, scope := *req.DarwinVerification, req.NativeScope
	endpoint, err := url.Parse(req.MCPURL)
	if err != nil || endpoint.Path != domain.VerifierMCPPath || req.MCPToken == "" || req.ProviderID != providerID ||
		req.WorktreeVolume != nil || req.NativeSessionID != "" || !validDarwinVerificationTarget(target) || scope == nil ||
		scope.NodeID == "" || scope.WorkingDir != req.CWD || scope.GitControlFile != "" || len(scope.Roots) != 1 {
		return domain.PreconditionFailed
	}
	root := scope.Roots[0]
	if root.Writable || root.Path != req.CWD || root.GrantID != target.RequestID || darwinPathsOverlap(root.Path, scratch) {
		return domain.PreconditionFailed
	}
	path, key, info, err := workspacefs.ResolveRoot(root.Path)
	if err != nil || path != root.Path || key != root.ResourceKey || info.Mode().Perm()&0077 != 0 {
		return domain.PreconditionFailed
	}
	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return err
	}
	for _, private := range protected {
		if darwinPathsOverlap(path, private) {
			return domain.Forbidden
		}
	}
	return nil
}

func verifyDarwinVolumeRequest(req domain.RunRequest, providerID string) error {
	volume := req.WorktreeVolume
	if volume == nil || req.NativeScope == nil || req.ProviderID != providerID ||
		req.CWD != req.NativeScope.WorkingDir || req.CWD != volume.WritableRoot || volume.VolumeUUID == "" ||
		!darwinHexField(volume.Generation, 16) || !darwinHexField(volume.RootIdentity, 32) ||
		!filepath.IsAbs(volume.ReviewRoot) || filepath.Clean(volume.ReviewRoot) != volume.ReviewRoot || volume.ReviewRoot == req.CWD {
		return domain.PreconditionFailed
	}
	writeMount := filepath.Dir(filepath.Dir(req.CWD))
	reviewMount := filepath.Dir(filepath.Dir(volume.ReviewRoot))
	if filepath.Base(req.CWD) != "worktree" || filepath.Base(filepath.Dir(req.CWD)) != "checkout" ||
		filepath.Base(volume.ReviewRoot) != "worktree" || filepath.Base(filepath.Dir(volume.ReviewRoot)) != "checkout" ||
		filepath.Dir(writeMount) != filepath.Dir(reviewMount) || writeMount == reviewMount {
		return domain.PreconditionFailed
	}
	var mount unix.Statfs_t
	if err := unix.Statfs(req.CWD, &mount); err != nil || unix.ByteSliceToString(mount.Fstypename[:]) != "apfs" ||
		unix.ByteSliceToString(mount.Mntonname[:]) != writeMount || mount.Flags&unix.MNT_RDONLY != 0 {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "没有找到本次授权的 macOS 可写工作树卷"}
	}
	mirror := filepath.Join(filepath.Dir(req.CWD), "mirror")
	physical, _, _, err := workspacefs.ResolveRoot(mirror)
	var mirrorVolume unix.Statfs_t
	if err != nil || physical != mirror || unix.Statfs(mirror, &mirrorVolume) != nil || mirrorVolume.Fsid != mount.Fsid {
		return domain.PreconditionFailed
	}
	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return err
	}
	protected = append(protected, filepath.Dir(writeMount))
	writes := 0
	for _, root := range req.NativeScope.Roots {
		path, key, _, err := workspacefs.ResolveRoot(root.Path)
		if err != nil || path != root.Path || key != root.ResourceKey {
			return domain.PreconditionFailed
		}
		if root.Writable {
			if root.Path != req.CWD {
				return domain.Forbidden
			}
			writes++
			continue
		}
		for _, private := range protected {
			if darwinPathsOverlap(path, private) {
				return domain.Forbidden
			}
		}
	}
	if writes != 1 {
		return domain.Forbidden
	}
	return nil
}

func darwinPathsOverlap(left, right string) bool {
	return left == "/" || right == "/" || left == right || strings.HasPrefix(left, right+"/") || strings.HasPrefix(right, left+"/")
}

func darwinHexField(value string, bytes int) bool {
	if len(value) != bytes*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func darwinCodexAuth() (string, error) {
	path, err := filepath.EvalSymlinks(filepath.Join(hostDir("CODEX_HOME", ".codex"), "auth.json"))
	if err != nil {
		return "", domain.Problem{Code: domain.Unavailable, Message: "原生执行需要可只读访问的 Codex 登录凭据"}
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 || st.Nlink != 1 {
		return "", domain.Problem{Code: domain.Unavailable, Message: "无法核验 Codex 登录凭据文件的所有权和权限"}
	}
	return path, nil
}

func darwinCodexLink(target, path string) error {
	if err := os.Symlink(target, path); err != nil && !os.IsExist(err) {
		return err
	}
	link, err := os.Readlink(path)
	if err != nil || link != target {
		return protocolError
	}
	return nil
}

func darwinCodexConfigLink(dir, profile, target string) error {
	path := filepath.Join(profile, "config.toml")
	prior, err := os.Readlink(path)
	if err == nil {
		if !filepath.IsAbs(prior) || filepath.Clean(prior) != prior || filepath.Base(prior) != "config.toml" ||
			filepath.Dir(filepath.Dir(prior)) != filepath.Dir(dir) || !strings.HasPrefix(filepath.Base(filepath.Dir(prior)), "codex-") {
			return protocolError
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return protocolError
	}
	return darwinCodexLink(target, path)
}

func startDarwinNativeMCP(ctx context.Context, raw string) (*http.Server, *url.URL, error) {
	return startDarwinMCPBridge(ctx, raw, "")
}

func startDarwinMCPBridge(ctx context.Context, raw, requiredToken string) (*http.Server, *url.URL, error) {
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "http" || target.User != nil || target.Fragment != "" ||
		target.RawQuery != "" || target.ForceQuery || target.RawPath != "" || !mcpLoopback(target.Hostname()) ||
		(target.Path != domain.MemberMCPPath && target.Path != domain.VerifierMCPPath) {
		return nil, nil, domain.Invalid
	}
	port, err := strconv.Atoi(target.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, nil, domain.Invalid
	}
	listener, err := newDarwinLoopbackListener()
	if err != nil {
		return nil, nil, err
	}
	endpoint := *target
	endpoint.Host = listener.Addr().String()
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target)
			request.Out.URL.Path = target.Path
			request.Out.Host = target.Host
		},
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, FlushInterval: -1,
	}
	server := &http.Server{
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8 << 10,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodPost || req.Host != endpoint.Host || req.URL.Path != target.Path ||
				req.URL.RawPath != "" || req.URL.RawQuery != "" || req.URL.ForceQuery || req.URL.IsAbs() {
				http.NotFound(w, req)
				return
			}
			if requiredToken != "" {
				auth := req.Header.Values("Authorization")
				if len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+requiredToken)) != 1 {
					http.Error(w, "成员工具凭据不匹配", http.StatusForbidden)
					return
				}
			}
			proxy.ServeHTTP(w, req)
		}),
	}
	go func() { _ = server.Serve(listener) }()
	return server, &endpoint, nil
}

func (run *darwinCodexRun) command() *exec.Cmd { return run.controller }

func (run *darwinCodexRun) bindControl(process domain.ProcessIdentity) { run.control = process }

func (run *darwinCodexRun) volumeLease() *domain.WorktreeVolumeLease { return run.lease }

func (run *darwinCodexRun) verificationStopped(ctx context.Context) (*domain.DarwinVerificationReceipt, bool) {
	if !run.closed || run.closeErr != nil {
		return nil, false
	}
	observer := &Provider{}
	if run.verification != nil {
		state, err := observer.InspectDarwinVerification(ctx, *run.verification)
		if err != nil || state != domain.ProcessAbsent {
			return nil, false
		}
		return &domain.DarwinVerificationReceipt{Lease: *run.verification}, true
	}
	if run.permitAttempted || (run.worker != nil && run.worker.Process != nil && run.workerID.PID == 0) {
		return nil, false
	}
	for _, process := range []domain.ProcessIdentity{run.control, run.workerID} {
		if process.PID == 0 {
			continue
		}
		if state, err := observer.Inspect(ctx, process); err != nil || state != domain.ProcessAbsent {
			return nil, false
		}
	}
	return nil, true
}

func (run *darwinCodexRun) volumeLaunchStopped(ctx context.Context) *domain.WorktreeVolumeLaunchStopped {
	if !run.closed || run.permitAttempted {
		return nil
	}
	return inspectDarwinVolumeLaunchStopped(ctx, run.request, run.control, run.worker, run.workerID, run.workerDone)
}

func inspectDarwinVolumeLaunchStopped(ctx context.Context, request domain.RunRequest, control domain.ProcessIdentity,
	worker *exec.Cmd, workerID domain.ProcessIdentity, workerDone <-chan struct{},
) *domain.WorktreeVolumeLaunchStopped {
	if request.WorktreeVolume == nil || request.NativeScope == nil {
		return nil
	}
	p := &Provider{}
	if state, err := p.Inspect(ctx, control); err != nil || state != domain.ProcessAbsent {
		return nil
	}
	proof := &domain.WorktreeVolumeLaunchStopped{Generation: request.WorktreeVolume.Generation,
		ScopeHash: request.NativeScope.Fingerprint(), Control: control}
	if worker != nil && worker.Process != nil {
		select {
		case <-workerDone:
		default:
			return nil
		}
		if workerID.PID != worker.Process.Pid || workerID.PID == control.PID || workerID.BootID != control.BootID {
			return nil
		}
		if state, err := p.Inspect(ctx, workerID); err != nil || state != domain.ProcessAbsent {
			return nil
		}
		proof.Worker = &workerID
	}
	return proof
}

func (run *darwinCodexRun) start(ctx context.Context, emit func(domain.ProviderEvent) error) error {
	if emit == nil || run.control.PID <= 1 || run.control.PGID != run.control.PID || run.control.BootID == "" ||
		run.control.StartedAt == "" {
		return domain.PreconditionFailed
	}
	if err := verifyDarwinCodexRequest(run.request, run.scratch); err != nil {
		return err
	}
	return run.launchWorker(ctx, func() error { return run.armWorker(emit) })
}

func (run *darwinCodexRun) launchWorker(ctx context.Context, arm func() error) error {
	run.worker.Stdin, run.worker.Stdout = run.relay.worker, run.relay.worker
	run.worker.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	gate, permit, err := prepareLaunchGate(run.worker)
	if err != nil {
		return err
	}
	defer permit.Close()
	startErr := run.worker.Start()
	_ = gate.Close()
	if startErr != nil {
		return startErr
	}
	run.workerDone = make(chan struct{})
	defer run.relay.worker.Close()
	go func() {
		run.workerErr = run.worker.Wait()
		close(run.workerDone)
	}()
	worker, err := identify(run.worker.Process.Pid)
	if err != nil || worker.PID <= 1 || worker.PGID != worker.PID ||
		worker.StartedAt == "" || worker.BootID != run.control.BootID || worker.PID == run.control.PID {
		return protocolError
	}
	run.workerID = worker
	if err := arm(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := run.helper.start(worker); err != nil {
		return err
	}
	run.permitAttempted = true
	if _, err := permit.Write([]byte{1}); err != nil {
		return err
	}
	return run.requireWorker()
}

func (run *darwinCodexRun) armWorker(emit func(domain.ProviderEvent) error) error {
	scopeHash := run.request.NativeScope.Fingerprint()
	if target := run.request.DarwinVerification; target != nil {
		path, key, info, err := workspacefs.ResolveRoot(run.scratch)
		if err != nil || path != run.scratch || info.Mode().Perm()&0077 != 0 {
			return errors.Join(domain.PreconditionFailed, err)
		}
		lease := domain.DarwinVerificationLease{Target: *target, ScopeHash: scopeHash, Control: run.control,
			Worker: run.workerID, ScratchDir: path, ScratchKey: key}
		if err := emit(domain.ProviderEvent{DarwinVerification: &lease}); err != nil {
			return err
		}
		run.verification = &lease
		return nil
	}
	if run.request.WorktreeVolume != nil {
		run.lease = &domain.WorktreeVolumeLease{Generation: run.request.WorktreeVolume.Generation,
			ScopeHash: scopeHash, Control: run.control, Worker: run.workerID}
		return emit(domain.ProviderEvent{WorktreeVolumeLease: run.lease})
	}
	lease := domain.NativeWorkerLease{
		ScopeHash: scopeHash,
		Worker: domain.NativeWorkerIdentity{
			PID: run.workerID.PID, PGID: run.workerID.PGID,
			StartedAt: run.workerID.StartedAt, BootID: run.workerID.BootID,
			Sandbox: "darwin-seatbelt",
		},
	}
	if err := emit(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
		return err
	}
	run.nativeLease = &lease
	return nil
}

func (run *darwinCodexRun) requireWorker() error {
	select {
	case <-run.workerDone:
		return domain.Problem{Code: domain.Unavailable, Message: "macOS 工作树执行端已断开"}
	default:
	}
	live, err := identify(run.workerID.PID)
	if err != nil || live != run.workerID {
		return domain.Problem{Code: domain.Unavailable, Message: "无法核验 macOS 工作树执行端"}
	}
	return run.helper.requireRunning()
}

func (run *darwinCodexRun) close() (*domain.NativeWorkerReceipt, error) {
	run.closeOnce.Do(func() {
		if run.publicEgress != nil {
			run.publicEgress.quiesce()
		}
		run.relay.close()
		run.closeErr = run.helper.close()
		run.workerAbsent = run.workerDone == nil
		var workerErr error
		if run.workerDone != nil {
			workerErr = run.stopWorker()
			run.workerAbsent = workerErr == nil
			run.closeErr = errors.Join(run.closeErr, workerErr)
		}
		if run.publicEgress != nil && workerErr == nil {
			run.closeErr = errors.Join(run.closeErr, run.publicEgress.Close())
		}
		if run.mcp != nil {
			run.closeErr = errors.Join(run.closeErr, run.mcp.Close())
		}
		if run.egress != nil {
			run.closeErr = errors.Join(run.closeErr, run.egress.Close())
		}
		link := filepath.Join(run.profile, "environments.toml")
		if target, err := os.Readlink(link); err == nil && target == run.environments {
			run.closeErr = errors.Join(run.closeErr, os.Remove(link))
		}
		run.closed = true
	})
	if run.nativeLease != nil {
		return &domain.NativeWorkerReceipt{Lease: *run.nativeLease, Drained: run.workerAbsent && run.closeErr == nil}, run.closeErr
	}
	return nil, run.closeErr
}

func (run *darwinCodexRun) stopWorker() error {
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-run.workerDone:
	case <-timer.C:
		now, err := identify(run.workerID.PID)
		if err != nil || now != run.workerID {
			return protocolError
		}
		if err := syscall.Kill(-now.PGID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		select {
		case <-run.workerDone:
		case <-time.After(time.Second):
			return protocolError
		}
	}
	if run.workerErr != nil {
		var exit *exec.ExitError
		if !errors.As(run.workerErr, &exit) {
			return run.workerErr
		}
	}
	if run.workerID.PGID != 0 && !errors.Is(syscall.Kill(-run.workerID.PGID, 0), syscall.ESRCH) {
		return protocolError
	}
	return nil
}
