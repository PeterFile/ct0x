package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
	"agentworkspace/internal/workspacefs"
	"golang.org/x/sys/unix"
)

const (
	nativePiVersion       = "1.5.2"
	nativePiProvider      = "openai-codex"
	nativePiToolsPort     = 31804
	nativePiToolsSocket   = "/.agent-workspace/pi-tools.sock"
	nativePiModelCA       = "/.agent-workspace/pi-test-ca.pem"
	nativePiProfile       = "/.agent-workspace/pi-profile"
	nativePiToolExtension = "pi_native_tools.ts"
	nativePiToolToken     = "pi-native-token"
	nativePiToolAck       = "pi-native-tools.ack"
	nativePiToolCommand   = "aw-pi-native-tools"
)

var nativePiArtifacts = []struct {
	name, checksum string
	access         uint64
}{
	{"pi", "6a2ac1c5b0d08b91ce6095591c1960b469d0665c7fc5f32812960a4a17ca0c57", nativeControlFileExec},
	{"package.json", "18b422b7d80f2caa2551d253c0a8409e1caa54b954bfb7d18252e507bb8a0318", nativeControlFileRead},
	{"photon_rs_bg.wasm", "10468181565c56004c867f3a4af96f89a0ef5a63a72f2b5fb12c1f1992a3615c", nativeControlFileRead},
	{"native/linux/prebuilds/linux-x64/linux-platform-x11.node", "522d2550f7fa5d0d5bd204f45983f786ce2be9cf80f27f00179640d31d0689d6", nativeControlFileRead},
}

type nativePiOptions struct {
	egress        func(context.Context, string) (*nativeModelEgress, error)
	modelCA       []byte
	toolchainRoot string
}

type piKernelRun struct {
	cmd               *exec.Cmd
	req               domain.RunRequest
	tools             *piNativeTools
	egress            *nativeModelEgress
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
	if !account.model.Valid() || account.model.Provider != nativePiProvider ||
		(req.Model != "" && !piModelMatches(account.model, req.Model)) {
		return piAccountBinding{}, domain.Problem{Code: domain.Unavailable, Message: "Pi 原生执行仅支持已核验的 OpenAI Codex 登录模型"}
	}
	return account, nil
}

func nativePiCandidate(binding *executableBinding) bool {
	return runtime.GOARCH == "amd64" && binding != nil && binding.fromMetadata && binding.selection.Version == nativePiVersion
}

func piKernelStatus(binding *executableBinding) *domain.NativeExecutionReadiness {
	if !nativePiCandidate(binding) || binding.contentSHA256 != nativePiArtifacts[0].checksum || !binding.current() {
		return &domain.NativeExecutionReadiness{Reason: "Pi 原生执行需要已检测的官方 Linux x86-64 Pi " + nativePiVersion}
	}
	if !binding.accountReady || binding.piAccount.model.Provider != nativePiProvider {
		return &domain.NativeExecutionReadiness{Reason: "Pi 原生执行需要已检测的 OpenAI Codex 登录配置"}
	}
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		return &domain.NativeExecutionReadiness{Reason: "Pi 原生执行需要 bubblewrap"}
	}
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 || abi < 4 {
		return &domain.NativeExecutionReadiness{Reason: "Pi 原生执行需要 Landlock ABI 4 或更新版本"}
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
	auth, err := filepath.EvalSymlinks(filepath.Join(account.source, "auth.json"))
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
	stage := filepath.Join(run.dir, "control")
	profile := nativePiProfile
	emptyCWD := filepath.Join(stage, "cwd")
	workerHome := filepath.Join(run.dir, "worker")
	for _, path := range []string{stage, emptyCWD, workerHome} {
		if err := os.Mkdir(path, 0700); err != nil {
			return nil, err
		}
	}
	ker := &piKernelRun{req: req, stage: stage, bindingDir: run.bindingDir}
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
		makeEgress = func(ctx context.Context, stage string) (*nativeModelEgress, error) {
			return newScopedNativeModelEgress(ctx, stage, nativeChatGPTOnly)
		}
	}
	ker.egress, err = makeEgress(ctx, stage)
	if err != nil {
		return nil, err
	}
	plan := nativeControlPlan{Profile: profile, PiStage: run.dir, PiFixtureCA: len(options.modelCA) > 0}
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

	sessionDir, err := preparePiSessionDir(p.runtimeDir, req.SessionID)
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
	for _, part := range nativePiArtifacts {
		file := filepath.Join(installation, part.name)
		if err := addPinnedNativePiFile(&plan, file, part.checksum, part.access); err != nil {
			return nil, err
		}
	}
	if err := addNativePiSystem(&plan); err != nil {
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

	args := piRPCArgs(sessionDir, thinExtension)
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
	args = append(args, "--provider", nativePiProvider, "--model", account.model.Model)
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
	ker.spec = localsandbox.Spec{PrivateDir: workerHome, ProtectedPaths: append(protected, stage, run.bindingDir, sessionDir, auth, installation)}
	goRoot := options.toolchainRoot
	if goRoot == "" {
		if info, err := os.Stat("/usr/local/go/bin/go"); err == nil && info.Mode().IsRegular() {
			goRoot = "/usr/local/go"
		}
	}
	if goRoot != "" {
		ker.spec.ToolchainRoots = []string{goRoot}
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

func addNativePiSystem(plan *nativeControlPlan) error {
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
	loader, err := filepath.EvalSymlinks("/lib64/ld-linux-x86-64.so.2")
	if err != nil {
		return err
	}
	systemLoader := strings.HasPrefix(loader, "/usr/lib/") || strings.HasPrefix(loader, "/usr/lib64/") ||
		strings.HasPrefix(loader, "/lib/") || strings.HasPrefix(loader, "/lib64/")
	if !systemLoader || filepath.Base(loader) != "ld-linux-x86-64.so.2" {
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

func addPinnedNativePiFile(plan *nativeControlPlan, path, checksum string, access uint64) error {
	if err := nativeControlCheckCanonical(path); err != nil {
		return err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var before, after unix.Stat_t
	if err := unix.Fstat(fd, &before); err != nil || before.Mode&unix.S_IFMT != unix.S_IFREG {
		return domain.Forbidden
	}
	hash := sha256.New()
	if _, err := io.CopyN(hash, file, before.Size); err != nil || hex.EncodeToString(hash.Sum(nil)) != checksum ||
		unix.Fstat(fd, &after) != nil || executableFileFromStat(path, before) != executableFileFromStat(path, after) {
		return *executableChanged
	}
	if err := plan.add(path, path, unix.S_IFREG, access, false); err != nil {
		return err
	}
	mount := plan.Mounts[len(plan.Mounts)-1]
	if mount.Device != uint64(before.Dev) || mount.Inode != before.Ino {
		return *executableChanged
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
		"NO_PROXY=127.0.0.1", "NODE_EXTRA_CA_CERTS=" + cert,
		"AW_PI_NATIVE_URL=http://" + nativeControlAddress(nativePiToolsPort) + piNativeToolPath,
		"AW_PI_NATIVE_TOKEN_FILE=" + filepath.Join(plan.PiStage, nativePiToolToken),
		"AW_PI_NATIVE_ACK_FILE=" + filepath.Join(plan.PiStage, nativePiToolAck)}
	if plan.MCP {
		env = append(env, "AW_MEMBER_MCP_URL=http://"+nativeControlAddress(nativeControlMCPPort)+plan.PiMCPPath,
			"AW_MEMBER_MCP_BINDING_FILE="+filepath.Join(plan.PiStage, "member-binding"))
	}
	return env
}

func (r *piKernelRun) command() *exec.Cmd { return r.cmd }

func (r *piKernelRun) start(ctx context.Context, notify func(domain.ProviderEvent) error) error {
	return r.tools.start(ctx, r.req, r.spec, nil, notify)
}

func (r *piKernelRun) requireWorker() error { return r.tools.RequireWorker() }

func (r *piKernelRun) activate(w *wire) error {
	if err := r.requireWorker(); err != nil {
		return err
	}
	parent := w.ctx
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	w.ctx = ctx
	defer func() { w.ctx = parent }()
	data, err := piResponse(w, "get_commands", map[string]any{})
	if err != nil {
		return err
	}
	var catalog struct {
		Commands []struct {
			Name, Source string
			SourceInfo   struct{ Path, Source, Scope, Origin string }
		}
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		return protocolError
	}
	matches := 0
	for _, item := range catalog.Commands {
		if item.Name != nativePiToolCommand {
			continue
		}
		if item.Source != "extension" || item.SourceInfo.Path != filepath.Join(filepath.Dir(r.stage), nativePiToolExtension) ||
			item.SourceInfo.Source != "cli" || item.SourceInfo.Scope != "temporary" || item.SourceInfo.Origin != "top-level" {
			return protocolError
		}
		matches++
	}
	if matches != 1 {
		return protocolError
	}
	data, err = piResponse(w, "prompt", map[string]any{"message": "/" + nativePiToolCommand})
	var reply struct{ Disposition string }
	if err != nil || json.Unmarshal(data, &reply) != nil || reply.Disposition != "handled" {
		return protocolError
	}
	path := filepath.Join(r.bindingDir, nativePiToolAck)
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return protocolError
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Size != int64(len(r.activationHash)) {
		return protocolError
	}
	var record [64]byte
	if _, err := io.ReadFull(file, record[:]); err != nil || string(record[:]) != r.activationHash {
		return protocolError
	}
	return r.requireWorker()
}

func (r *piKernelRun) oauthDenied() bool { return r.egress != nil && r.egress.oauthBlock.Load() }

func (r *piKernelRun) close() (*domain.NativeWorkerReceipt, error) {
	var receipt *domain.NativeWorkerReceipt
	var err error
	if r.tools != nil {
		receipt, err = r.tools.Close()
	}
	if r.egress != nil {
		err = errors.Join(err, r.egress.Close())
	}
	if r.mcp != nil {
		err = errors.Join(err, r.mcp.Close())
	}
	return receipt, err
}
