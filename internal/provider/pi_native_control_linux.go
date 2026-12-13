package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
	"agentworkspace/internal/workspacefs"
	"golang.org/x/sys/unix"
)

const (
	nativePiToolsPort   = 31804
	nativePiPublicPort  = 31809
	nativePiToolsSocket = "/.agent-workspace/pi-tools.sock"
	nativePiModelCA     = "/.agent-workspace/pi-test-ca.pem"
	nativePiProfile     = "/.agent-workspace/pi-profile"
)

type nativePiOptions struct {
	dial          nativeModelDial
	egress        func(context.Context, string) (*nativeModelEgress, error)
	publicDial    *linuxPublicEgressDial
	modelCA       []byte
	toolchainRoot string
}

type piKernelRun struct {
	cmd               *exec.Cmd
	req               domain.RunRequest
	tools             *piNativeTools
	egress            *nativeModelEgress
	publicEgress      *nativeModelEgress
	publicRelay       *localsandbox.PrivateLoopback
	modelTarget       *piModelTarget
	mcp               *nativeControlMCPBridge
	spec              localsandbox.Spec
	stage, bindingDir string
	activationHash    string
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

func piKernelStatus(binding *executableBinding) *domain.NativeExecutionReadiness {
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		return &domain.NativeExecutionReadiness{Reason: "Pi 原生执行需要 bubblewrap"}
	}
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 || abi < 4 {
		return &domain.NativeExecutionReadiness{Reason: "Pi 原生执行需要 Landlock ABI 4 或更新版本"}
	}
	if !nativePiCandidate(binding) || binding.contentSHA256 == "" || !binding.piNative.ready || !binding.current() {
		return &domain.NativeExecutionReadiness{Reason: "当前 Pi 安装尚未通过 Linux 原生控制握手"}
	}
	if !binding.accountReady || !binding.piAccount.model.Valid() {
		return &domain.NativeExecutionReadiness{Reason: "Pi 原生执行需要已检测的可用登录配置"}
	}
	return &domain.NativeExecutionReadiness{Ready: true}
}

func nativePiReadiness(binding *executableBinding) *domain.NativeExecutionReadiness {
	return piKernelStatus(binding)
}

func prepareNativePi(ctx context.Context, p *Provider, run *piRun, req domain.RunRequest, account piAccountBinding,
	options nativePiOptions) (_ nativePiRun, err error) {
	if check := piKernelStatus(run.scope.binding); !check.Ready {
		return nil, domain.Problem{Code: domain.Unavailable, Message: check.Reason}
	}
	if req.NetworkMode != "" && !req.NetworkMode.Valid() {
		return nil, domain.Invalid
	}
	auth, err := filepath.EvalSymlinks(filepath.Join(account.source, "auth.json"))
	if os.IsNotExist(err) && strings.HasPrefix(account.baseURL, "http://") {
		auth = filepath.Join(run.dir, "auth.json")
		err = os.WriteFile(auth, []byte("{}"), 0400)
	}
	if err != nil || nativeControlPrivate(auth, unix.S_IFREG) != nil {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "Pi 原生执行需要可只读绑定的登录凭据"}
	}
	var authStat unix.Stat_t
	if err := unix.Lstat(auth, &authStat); err != nil || authStat.Nlink != 1 {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "Pi 登录凭据不是可核验的物理文件"}
	}
	if err := nativeControlCheckCanonical(req.CWD); err != nil {
		return nil, err
	}
	installation := filepath.Dir(run.scope.binary.Path)
	for _, path := range []string{req.CWD, run.dir, run.bindingDir, installation} {
		if !nativePiMountRoot(path) {
			return nil, domain.Forbidden
		}
	}
	for _, path := range []string{run.dir, run.bindingDir, auth, installation} {
		if nativeControlOverlap(req.CWD, path) {
			return nil, domain.Forbidden
		}
	}
	modelsPath, err := piOptionalModelsJSON(account.source)
	if err != nil {
		return nil, err
	}
	if modelsPath != "" && nativeControlOverlap(req.CWD, modelsPath) {
		return nil, domain.Forbidden
	}
	stage := filepath.Join(run.dir, "control")
	profile := nativePiProfile
	emptyCWD := filepath.Join(stage, "cwd")
	workerHome := filepath.Join(run.dir, "worker")
	for _, path := range []string{stage, emptyCWD, workerHome} {
		if err := os.Mkdir(path, 0700); err != nil {
			return nil, err
		}
	}
	target := &piModelTarget{}
	ker := &piKernelRun{req: req, stage: stage, bindingDir: run.bindingDir, modelTarget: target}
	defer func() {
		if err != nil {
			_, closeErr := ker.close()
			err = errors.Join(err, closeErr)
		}
	}()
	ker.tools, err = newPiNativeTools(stage)
	if err != nil {
		return nil, err
	}
	token := sha256.Sum256([]byte(ker.tools.Token))
	ker.activationHash = hex.EncodeToString(token[:])
	makeEgress := options.egress
	if makeEgress == nil {
		dial := options.dial
		if dial == nil {
			dial = nativeModelDialer()
		}
		makeEgress = func(ctx context.Context, stage string) (*nativeModelEgress, error) {
			return newNativeModelEgressWithDial(ctx, stage, target.destination, dial)
		}
	}
	ker.egress, err = makeEgress(ctx, stage)
	if err != nil {
		return nil, err
	}
	run.egress = ker.egress
	ker.egress.piBypass = []string{nativeControlAddress(nativePiToolsPort), nativeControlAddress(nativeControlMCPPort)}
	readOnly := !hasWritableNativeRoot(req.NativeScope)
	plan := nativeControlPlan{Profile: profile, Egress: true, PiReadOnly: readOnly, PiStage: run.dir, PiFixtureCA: len(options.modelCA) > 0}
	if req.MCPURL != "" {
		endpoint, err := nativeControlMCPEndpoint(req.MCPURL)
		if err != nil {
			return nil, err
		}
		plan.MCP, plan.PiMCPPath = true, endpoint.Path
		mcpSocket := filepath.Join(stage, "member.sock")
		ker.mcp, err = startNativeControlMCPBridge(ctx, mcpSocket, req.MCPURL)
		if err != nil {
			return nil, err
		}
		if err := plan.add(mcpSocket, nativeControlMCPSocket, unix.S_IFSOCK, 0, false); err != nil {
			return nil, err
		}
	}

	sessionDir := filepath.Join(run.dir, "session")
	if readOnly {
		err = os.Mkdir(sessionDir, 0700)
	} else {
		sessionDir, err = preparePiSessionDir(p.runtimeDir, req.SessionID)
	}
	if err != nil {
		return nil, err
	}
	if !nativePiMountRoot(sessionDir) || nativeControlOverlap(req.CWD, sessionDir) {
		return nil, domain.Forbidden
	}
	for _, mount := range []struct {
		source, target string
		kind           uint32
		access         uint64
		writable       bool
	}{
		{emptyCWD, req.CWD, unix.S_IFDIR, nativeControlDirRead, false},
		{run.bindingDir, run.dir, unix.S_IFDIR, nativeControlDirRead | nativeControlDirWrite, true},
		{sessionDir, sessionDir, unix.S_IFDIR, nativeControlDirRead | nativeControlDirWrite, true},
		{auth, filepath.Join(profile, "auth.json"), unix.S_IFREG, nativeControlFileRead, false},
		{ker.egress.SocketPath, nativeControlEgressSocket, unix.S_IFSOCK, 0, false},
		{ker.tools.SocketPath, nativePiToolsSocket, unix.S_IFSOCK, 0, false},
	} {
		if err := nativeControlCheckCanonical(mount.source); err != nil {
			return nil, err
		}
		if err := plan.add(mount.source, mount.target, mount.kind, mount.access, mount.writable); err != nil {
			return nil, err
		}
	}
	if modelsPath != "" {
		if err := plan.add(modelsPath, filepath.Join(profile, "models.json"), unix.S_IFREG, nativeControlFileRead, false); err != nil {
			return nil, err
		}
	}
	if err := addNativePiSystemFiles(&plan); err != nil {
		return nil, err
	}
	if err := addLinuxPiExecutableAndLoader(ctx, &plan, run.scope.binding); err != nil {
		return nil, err
	}
	toolExtension := filepath.Join(run.dir, nativePiToolExtension)
	thinExtension := filepath.Join(run.dir, "pi_thin_mcp.mjs")
	files := []struct {
		name, target string
		value        []byte
	}{
		{nativePiToolExtension, toolExtension, piNativeExtension},
		{filepath.Base(thinExtension), thinExtension, piExtension},
		{nativePiToolToken, filepath.Join(run.dir, nativePiToolToken), []byte(ker.tools.Token)},
		{"settings.json", filepath.Join(profile, "settings.json"), []byte(`{"transport":"sse","retry":{"enabled":false}}`)},
		{"mcp.json", filepath.Join(profile, "mcp.json"), []byte(`{"mcpServers":{},"autoEnableCodemode":false}`)},
	}
	if plan.PiFixtureCA {
		files = append(files, struct {
			name, target string
			value        []byte
		}{"fixture-ca.pem", nativePiModelCA, options.modelCA})
	}
	for _, file := range files {
		if err := stageNativePiFile(&plan, stage, file.name, file.target, file.value); err != nil {
			return nil, err
		}
	}

	args := piRPCArgs(sessionDir, thinExtension, run.questions)
	args = append(args, "-e", toolExtension)
	args, err = appendPiSessionArgs(args, sessionDir, req.NativeSessionID)
	if err != nil {
		return nil, err
	}
	if req.SystemPrompt != "" {
		promptPath := filepath.Join(run.dir, "instructions.md")
		if err := stageNativePiFile(&plan, stage, "instructions.md", promptPath, []byte(req.SystemPrompt)); err != nil {
			return nil, err
		}
		args = append(args, "--system-prompt", promptPath)
	}
	args = append(args, "--provider", account.model.Provider, "--model", account.model.Model)
	if req.ThinkingLevel != "" {
		args = append(args, "--thinking", req.ThinkingLevel)
	}
	ker.cmd, err = nativeControlCommand(run.scope.binary.Path, args, req.CWD, plan)
	if err != nil {
		return nil, err
	}

	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return nil, err
	}
	protected = append(protected, stage, run.bindingDir, sessionDir, auth, installation)
	if modelsPath != "" {
		protected = append(protected, modelsPath)
	}
	if allowPublicEgress(req) {
		ker.publicEgress, ker.publicRelay, err = prepareLinuxWorkerPublicEgress(ctx, filepath.Join(run.dir, "public-egress"), workerHome, nativePiPublicPort, options.publicDial)
		if err != nil {
			return nil, err
		}
	}
	ker.spec = localsandbox.Spec{
		PrivateDir:     workerHome,
		ProtectedPaths: protected,
		ToolchainRoots: discoverLinuxToolchainRoots(options.toolchainRoot, protected),
	}
	return ker, nil
}

func nativePiMountRoot(path string) bool {
	for _, reserved := range []string{"/.agent-workspace", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/dev", "/proc", "/sys"} {
		if nativeControlOverlap(path, reserved) {
			return false
		}
	}
	return true
}

func addNativePiSystemFiles(plan *nativeControlPlan) error {
	for _, path := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc/ssl/certs", "/etc/ld.so.cache", "/etc/passwd", "/etc/group", "/etc/nsswitch.conf"} {
		var st unix.Stat_t
		err := unix.Lstat(path, &st)
		if errors.Is(err, unix.ENOENT) || (err == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK) {
			continue
		}
		if err != nil {
			return err
		}
		kind := st.Mode & unix.S_IFMT
		access := uint64(nativeControlFileRead)
		if kind == unix.S_IFDIR {
			access = nativeControlDirRead
		} else if kind != unix.S_IFREG {
			return domain.Forbidden
		}
		if err := plan.add(path, path, kind, access, false); err != nil {
			return err
		}
	}
	return nil
}

func addNativePiLoader(plan *nativeControlPlan, interpreter string) error {
	loader, err := filepath.EvalSymlinks(interpreter)
	if err != nil {
		return err
	}
	systemLoader := strings.HasPrefix(loader, "/usr/lib/") || strings.HasPrefix(loader, "/usr/lib64/") ||
		strings.HasPrefix(loader, "/lib/") || strings.HasPrefix(loader, "/lib64/")
	if !systemLoader || filepath.Base(loader) != filepath.Base(interpreter) {
		return domain.Forbidden
	}
	var identity unix.Stat_t
	if err := unix.Lstat(loader, &identity); err != nil {
		return err
	}
	if identity.Uid != 0 || identity.Mode&0022 != 0 {
		return domain.Forbidden
	}
	if err := plan.add(loader, loader, unix.S_IFREG, nativeControlFileExec, false); err != nil {
		return err
	}
	added := plan.Mounts[len(plan.Mounts)-1]
	if added.Device != uint64(identity.Dev) || added.Inode != identity.Ino {
		return domain.Forbidden
	}
	return nil
}

func stageNativePiFile(plan *nativeControlPlan, stage, name, target string, data []byte) error {
	file := filepath.Join(stage, name)
	if err := os.WriteFile(file, data, 0400); err != nil {
		return err
	}
	return plan.add(file, target, unix.S_IFREG, nativeControlFileRead, false)
}

func nativePiControlEnv(plan nativeControlPlan, cert string) []string {
	proxy := "https://" + nativeControlAddress(nativeControlEgressPort)
	env := []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + nativeControlTmp, "TMPDIR=" + nativeControlTmp,
		"PI_CODING_AGENT_DIR=" + plan.Profile, "PI_OFFLINE=1", "DO_NOT_TRACK=1", "HTTP_PROXY=" + proxy, "HTTPS_PROXY=" + proxy,
		"NO_PROXY=" + nativeControlAddress(nativePiToolsPort) + "," + nativeControlAddress(nativeControlMCPPort), "NODE_EXTRA_CA_CERTS=" + cert,
		"AW_PI_NATIVE_URL=http://" + nativeControlAddress(nativePiToolsPort) + piNativeToolPath,
		"AW_PI_NATIVE_TOKEN_FILE=" + filepath.Join(plan.PiStage, nativePiToolToken),
		"AW_PI_NATIVE_ACK_FILE=" + filepath.Join(plan.PiStage, nativePiToolAck)}
	if plan.PiReadOnly {
		env = append(env, "AW_PI_NATIVE_READ_ONLY=1")
	}
	if plan.MCP {
		env = append(env, "AW_MEMBER_MCP_URL=http://"+nativeControlAddress(nativeControlMCPPort)+plan.PiMCPPath,
			"AW_MEMBER_MCP_BINDING_FILE="+filepath.Join(plan.PiStage, "member-binding"))
	}
	return env
}

func (r *piKernelRun) allowModelDestination(dest string) {
	if r.modelTarget != nil {
		r.modelTarget.allow(dest)
	}
}

func (r *piKernelRun) command() *exec.Cmd { return r.cmd }

func (r *piKernelRun) start(ctx context.Context, notify func(domain.ProviderEvent) error) error {
	if r.req.NativeScope != nil && strings.HasSuffix(r.req.MCPURL, domain.VerifierMCPPath) &&
		len(r.req.NativeScope.Roots) == 1 && !r.req.NativeScope.Roots[0].Writable && r.req.NativeScope.Roots[0].Path == r.req.CWD {
		r.tools.verification = &piNativeVerification{cwd: r.req.CWD, notify: notify}
	}
	return r.tools.startWithRelay(ctx, r.req, r.spec, r.publicRelay, nil, notify)
}

func (r *piKernelRun) requireWorker() error { return r.tools.RequireWorker() }

func (r *piKernelRun) activate(w *wire) error {
	return activatePiNativeTools(w, filepath.Join(filepath.Dir(r.stage), nativePiToolExtension), r.bindingDir, r.activationHash, r.requireWorker)
}

func (r *piKernelRun) oauthDenied() bool { return r.egress != nil && r.egress.oauthBlock.Load() }

func (r *piKernelRun) close() (*domain.NativeWorkerReceipt, error) {
	var receipt *domain.NativeWorkerReceipt
	var err error
	if r.publicEgress != nil {
		r.publicEgress.quiesce()
	}
	if r.tools != nil {
		receipt, err = r.tools.Close()
	}
	if r.publicEgress != nil {
		err = errors.Join(err, r.publicEgress.Close())
	}
	if r.egress != nil {
		err = errors.Join(err, r.egress.Close())
	}
	if r.mcp != nil {
		err = errors.Join(err, r.mcp.Close())
	}
	return receipt, err
}
