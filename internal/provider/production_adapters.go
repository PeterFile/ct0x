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
	"syscall"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

const (
	maxProductionAdapterConfig = 16 << 10
	maxProductionAdapters      = 16
	maxOfflineExecutable       = 64 << 20
	maxOpenCodeExecutable      = 512 << 20
)

type adapterMode uint8

const (
	adapterIsolated adapterMode = iota
	adapterScoped
	adapterDirect
)

type productionAdapter struct {
	root                 string
	hash                 [sha256.Size]byte
	pinnedHash, verified bool
	openCode             *openCodeLocalModel
	mode                 adapterMode
}

func (p productionAdapter) executableLimit() int64 {
	if p.openCode != nil || p.mode != adapterIsolated || !p.pinnedHash {
		return maxOpenCodeExecutable
	}
	return maxOfflineExecutable
}

func (p productionAdapter) available() bool {
	if p.mode == adapterDirect {
		return true
	}
	if p.openCode != nil {
		return openCodeSandboxAvailable()
	}
	return offlineSandboxAvailable()
}

func (p productionAdapter) checkFormat(file *os.File) bool {
	if p.mode == adapterDirect {
		return true
	}
	if p.openCode != nil || p.mode != adapterIsolated || !p.pinnedHash {
		return policyExecutableFormat(file)
	}
	return offlineExecutableFormat(file)
}

func (r *DriverRegistry) registerAdapters(paths map[string]string, offlineDir, config string) error {
	if len(config) > maxProductionAdapterConfig {
		return domain.Invalid
	}
	var entries []json.RawMessage
	if config != "" {
		if err := json.Unmarshal([]byte(config), &entries); err != nil || entries == nil || len(entries) > maxProductionAdapters {
			return domain.Invalid
		}
	}
	for _, raw := range entries {
		var descriptor AdapterDescriptor
		var checksum, profile, modelEndpoint, modelID string
		var account json.RawMessage
		var models []json.RawMessage
		caps := &descriptor.Capabilities
		if err := decodeExactJSONObject(raw, map[string]any{
			"id": &descriptor.ID, "name": &descriptor.DisplayName, "path": &descriptor.Path, "version": &descriptor.Version,
			"transport": &descriptor.Transport, "sha256": &checksum, "profile": &profile,
			"model_endpoint": &modelEndpoint, "model_id": &modelID, "models": &models,
			"workspace": &caps.Workspace, "mcp": &caps.MCPToolRoute, "network": &caps.Network,
			"resume": &caps.Resume, "compact": &caps.Compact, "compact_method": &descriptor.ACP.CompactMethod,
			"direct": &caps.Direct, "args": &descriptor.Args, "env": &descriptor.Env,
			"accounts": &caps.Accounts, "account_spec": &account, "native_skill_dir": &descriptor.NativeSkillDir,
			"protected_home_env_vars": &descriptor.ProtectedHomeEnvVars,
		}, false); err != nil {
			return domain.Invalid
		}
		if len(account) > 0 {
			a := new(domain.AccountSpec)
			if err := decodeExactJSONObject(account, map[string]any{
				"home_env_var": &a.HomeEnvVar, "credential_file": &a.CredentialFile,
				"login_command_template": &a.LoginCommandTemplate, "login_hint": &a.LoginHint,
			}, false); err != nil {
				return domain.Problem{Code: domain.Invalid, Message: "请检查服务商的账号配置"}
			}
			descriptor.AccountSpec = a
		}
		for _, item := range models {
			var m domain.ProviderModel
			if err := decodeExactJSONObject(item, map[string]any{
				"id": &m.ID, "name": &m.Name, "is_default": &m.IsDefault, "is_hidden": &m.IsHidden,
				"thinking_levels": &m.ThinkingLevels, "default_thinking_level": &m.DefaultThinkingLevel,
			}, false); err != nil {
				return domain.Problem{Code: domain.Invalid, Message: "请检查服务商的模型列表"}
			}
			descriptor.Models = append(descriptor.Models, m)
		}
		if path, ok := paths[descriptor.ID]; ok {
			descriptor.Path = path
		}
		if !filepath.IsAbs(descriptor.Path) || strings.ContainsRune(descriptor.Path, '\x00') {
			return domain.Invalid
		}
		canonical, err := filepath.EvalSymlinks(descriptor.Path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return domain.Invalid
		}
		if err == nil {
			descriptor.Path = canonical
		}
		if descriptor.Version == "" {
			descriptor.Version = proc.Version(context.Background(), descriptor.ID, descriptor.Path, proc.MetadataOnly)
		}
		if descriptor.Version == "" || len(descriptor.Version) > 64 || strings.ContainsAny(descriptor.Version, "\x00\r\n") ||
			strings.TrimSpace(descriptor.Version) != descriptor.Version {
			return domain.Invalid
		}
		policy := productionAdapter{root: offlineDir}
		if checksum != "" {
			if len(checksum) != sha256.Size*2 || checksum != strings.ToLower(checksum) {
				return domain.Invalid
			}
			if _, err := hex.Decode(policy.hash[:], []byte(checksum)); err != nil {
				return domain.Invalid
			}
			policy.pinnedHash = true
		}
		switch profile {
		case "":
			if modelEndpoint != "" || modelID != "" {
				return domain.Invalid
			}
		case openCodeProfile:
			if descriptor.Transport != TransportACP || len(descriptor.Models) != 0 {
				return domain.Invalid
			}
			var err error
			policy.openCode, err = parseOpenCodeLocalModel(modelEndpoint, modelID)
			if err != nil {
				return err
			}
		case ptyAgentProfile:
			if descriptor.Transport != TransportPTY || modelEndpoint != "" || modelID != "" {
				return domain.Invalid
			}
			descriptor.PTYAgent = true
		default:
			return domain.Invalid
		}
		descriptor.Timeout, descriptor.NoAccount = runIdleTimeout, true
		driver, err := newAdapterDriver(descriptor, &policy)
		if err != nil {
			return err
		}
		if err := r.Register(driver); err != nil {
			return err
		}
	}
	return nil
}

func (d *adapterDriver) bindProductionExecutable() {
	policy := d.production
	limit := policy.executableLimit()
	if f, err := openAdapterExecutable(d.Path, limit); err == nil {
		if policy.pinnedHash {
			policy.verified = verifyAdapterContents(f, io.Discard, policy.hash, limit) == nil && policy.checkFormat(f)
		} else {
			policy.verified = digestAdapterExecutable(f, &policy.hash, limit) == nil && policy.checkFormat(f)
		}
		_ = f.Close()
	}
	if policy.verified || policy.pinnedHash {
		d.executableIdentity = "sha256:" + hex.EncodeToString(policy.hash[:])
	}
}

type adapterTerminal struct {
	size  domain.TerminalSize
	slave string
}

type adapterSandbox struct {
	root, profile, work, binary          string
	args, readOnly, writable, ports, env []string
	readOnlyFiles                        []string
	restrictExecutables                  bool
	proxySock                            string
	proxyPort                            uint16
	terminal                             *adapterTerminal
	scoped                               bool
}

type adapterCommand struct {
	cmd         *exec.Cmd
	request     domain.RunRequest
	cleanup     func()
	environment []string
	proxy       *adapterProxy
	boundary    boundaryResult
}

func (p *adapterCommand) revoke() {
	if p.proxy != nil {
		_ = p.proxy.Close()
	}
}

func adapterSessionDirectory(root, driver string, req domain.RunRequest) (string, error) {
	key, _ := json.Marshal([]any{driver, req.AccountID, req.AccountRevision, req.SessionID})
	digest := sha256.Sum256(key)
	sessions := filepath.Join(root, "sessions")
	dir := filepath.Join(sessions, hex.EncodeToString(digest[:]))
	for _, path := range []string{sessions, dir} {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() || info.Mode().Perm()&0077 != 0 || stat.Uid != uint32(os.Geteuid()) {
			return "", domain.Problem{Code: domain.Unavailable, Message: "服务商会话目录必须由当前用户独占"}
		}
	}
	return dir, nil
}

func (d *adapterDriver) sessionHome(root string, req domain.RunRequest, fallback string) (string, error) {
	if d.production == nil || req.SessionID == "" || !(d.Capabilities.Resume || d.Capabilities.Compact) {
		return fallback, nil
	}
	return adapterSessionDirectory(root, d.ID, req)
}

func (d *adapterDriver) launchDirectory(req domain.RunRequest, fallback string) (string, error) {
	if req.CWD == "" || !d.Capabilities.Workspace {
		return fallback, nil
	}
	dir, err := filepath.EvalSymlinks(req.CWD)
	if err != nil || !filepath.IsAbs(dir) {
		return "", domain.Problem{Code: domain.Invalid, Message: "工作目录不存在或路径无效"}
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", domain.Problem{Code: domain.Invalid, Message: "所选工作目录不可用"}
	}
	return dir, nil
}

func (d *adapterDriver) relay(req domain.RunRequest) (mcp, public bool) {
	return d.Capabilities.MCPToolRoute && req.MCPURL != "", d.Capabilities.Network && (req.NetworkMode == "" || req.NetworkMode == domain.NetworkPublicEgress)
}

func (d *adapterDriver) workspaceBoundary(req domain.RunRequest, work string) *domain.RunBoundary {
	if req.Boundary == nil || d.Capabilities.Workspace {
		return req.Boundary
	}
	b := *req.Boundary
	b.ProjectWorkDir = work
	b.ReadOnlyRoots, b.WritableRoots = nil, nil
	return &b
}

func (d *adapterDriver) workspaceGrants(req domain.RunRequest, writable []string) ([]string, []string, []string) {
	if req.Boundary == nil || !d.Capabilities.Workspace {
		return nil, writable, nil
	}
	writable = append(writable, req.Boundary.WritableRoots...)
	var readOnly []string
	for _, root := range req.Boundary.ReadOnlyRoots {
		if !boundaryContainedByAny(root, writable) {
			readOnly = append(readOnly, root)
		}
	}
	return readOnly, writable, req.Boundary.WorktreeMarkers
}

func (d *adapterDriver) directCommand(ctx context.Context, req domain.RunRequest, terminal bool) (*adapterCommand, error) {
	root := ""
	if d.production != nil {
		root = d.production.root
		if err := os.MkdirAll(root, 0700); err != nil {
			return nil, err
		}
	}
	dir, err := os.MkdirTemp(root, "host-")
	if err != nil {
		return nil, err
	}
	capsule := offlineCapsule{root: dir, work: dir}
	home, err := d.sessionHome(root, req, dir)
	if err != nil {
		capsule.cleanup()
		return nil, err
	}
	work, err := d.launchDirectory(req, home)
	if err != nil {
		capsule.cleanup()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		capsule.cleanup()
		return nil, err
	}
	cmd := exec.Command(d.Path, d.Args...)
	cmd.Dir = work
	cmd.Env = []string{}
	if d.production != nil {
		cmd.Env = append((offlineCapsule{work: home}).env(terminal), "PATH="+proc.UserPath())
	} else if terminal {
		cmd.Env = []string{"TERM=xterm-256color"}
	}
	cmd.Env = append(cmd.Env, d.Env...)
	if home != dir {
		cmd.Env = append(cmd.Env, "AW_SESSION_DIR="+home)
	}
	cmd.Env = append(cmd.Env, d.accountEnvironment(req)...)
	cmd.Env = cleanProcessEnv(cmd.Env, work)
	req.CWD = work
	var boundary boundaryResult
	if req.Boundary != nil {
		rwRoots := []string{dir, work}
		if home != dir && home != work {
			rwRoots = append(rwRoots, home)
		}
		if req.AccountHome != "" {
			rwRoots = append(rwRoots, req.AccountHome)
		}
		file := d.file
		if file.path == "" {
			file.path = d.Path
		}
		var wrapErr error
		boundary, wrapErr = wrapBoundaryCommand(cmd, d.workspaceBoundary(req, work), boundaryLaunch{
			PolicyDir:       dir,
			ExecutableFiles: []executableFile{file},
			WritableRoots:   rwRoots,
		})
		if wrapErr != nil {
			capsule.cleanup()
			return nil, wrapErr
		}
		if terminal && boundary.gate != nil {
			capsule.cleanup()
			return nil, domain.Problem{Code: domain.Unavailable, Message: "直跑终端无法核实工作树只读指针的执行进程，请选择受限适配器"}
		}
	}
	return &adapterCommand{cmd: cmd, request: req, cleanup: capsule.cleanup, boundary: boundary}, nil
}

func (d *adapterDriver) command(ctx context.Context, req domain.RunRequest, terminal *adapterTerminal) (*adapterCommand, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.direct() {
		return d.directCommand(ctx, req, terminal != nil)
	}
	if d.production == nil || !offlineSandboxAvailable() {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "此系统不支持已配置的适配器隔离"}
	}
	capsule, err := d.stage(ctx)
	if err != nil {
		return nil, err
	}
	if d.production.mode == adapterIsolated && terminal == nil {
		cmd, err := offlineSandboxCommand(capsule.root, capsule.work, capsule.executable)
		if err != nil {
			capsule.cleanup()
			return nil, err
		}
		cmd.Dir, cmd.Env = capsule.work, cleanProcessEnv(capsule.env(false), capsule.work)
		req.CWD = capsule.work
		var boundary boundaryResult
		if req.Boundary != nil {
			boundary.Enforcement = domain.BoundaryEnforced
		}
		return &adapterCommand{cmd: cmd, request: req, cleanup: capsule.cleanup, boundary: boundary}, nil
	}
	plan := &adapterCommand{cleanup: capsule.cleanup}
	prepared := false
	defer func() {
		if !prepared {
			plan.revoke()
			plan.cleanup()
		}
	}()
	profileDir := filepath.Join(capsule.root, "profile")
	if err := os.Mkdir(profileDir, 0700); err != nil {
		return nil, err
	}
	home, err := d.sessionHome(filepath.Dir(capsule.root), req, profileDir)
	if err != nil {
		return nil, err
	}
	work := capsule.work
	if home != profileDir {
		work = home
	}
	workDir, err := d.launchDirectory(req, work)
	if err != nil {
		return nil, err
	}
	writableRoots := []string{workDir}
	if home != profileDir && home != workDir {
		writableRoots = append(writableRoots, home)
	}
	if req.AccountHome != "" {
		writableRoots = append(writableRoots, req.AccountHome)
	}
	env := (offlineCapsule{work: home}).env(terminal != nil)
	env = append(env, d.Env...)
	if home != profileDir {
		env = append(env, "AW_SESSION_DIR="+home)
	}
	env = append(env, d.accountEnvironment(req)...)
	wantMCP, wantPublic := d.relay(req)
	var loopbackPorts []string
	var proxySock string
	var proxyPort uint16
	if wantMCP || wantPublic {
		proxyCfg := adapterProxyConfig{allowPublicEgress: wantPublic}
		if wantMCP {
			proxyCfg.mcpURL, proxyCfg.mcpToken = req.MCPURL, req.MCPToken
		}
		var addr string
		if runtime.GOOS == "darwin" {
			plan.proxy, addr, err = startDarwinAdapterProxy(ctx, proxyCfg)
			if err == nil {
				loopbackPorts = append(loopbackPorts, addr)
			}
		} else {
			proxySock = filepath.Join(capsule.root, "proxy.sock")
			plan.proxy, proxyPort, err = startLinuxAdapterProxy(ctx, proxySock, proxyCfg)
			if err == nil {
				addr = "127.0.0.1:" + itoa(int(proxyPort))
			}
		}
		if err != nil {
			return nil, err
		}
		if wantMCP {
			req.MCPURL = "http://" + addr + domain.MemberMCPPath
		}
		if wantPublic {
			proxyEnv := []string{
				"HTTP_PROXY=http://" + addr,
				"HTTPS_PROXY=http://" + addr,
				"http_proxy=http://" + addr,
				"https_proxy=http://" + addr,
			}
			env = append(env, proxyEnv...)
		}
	}
	env = cleanProcessEnv(env, workDir)
	readOnlyRoots, writableRoots, readOnlyFiles := d.workspaceGrants(req, writableRoots)
	relay := req.Boundary != nil && req.Boundary.Relay != nil
	if relay {
		if workDir != req.CWD || terminal != nil {
			return nil, domain.Invalid
		}
		if input := req.Boundary.Relay.Input; input != "" {
			readOnlyFiles = []string{filepath.Join(workDir, input)}
		}
	}
	cmd, err := policySandboxCommand(adapterSandbox{
		root: capsule.root, profile: profileDir, work: workDir, binary: capsule.executable,
		args: d.Args, readOnly: readOnlyRoots, writable: writableRoots, readOnlyFiles: readOnlyFiles, ports: loopbackPorts, env: env,
		proxySock: proxySock, proxyPort: proxyPort, terminal: terminal, scoped: d.production.mode == adapterScoped, restrictExecutables: relay,
	})
	if err != nil {
		return nil, err
	}
	req.CWD = workDir
	if d.production.mode == adapterScoped {
		plan.environment = env
	}
	if req.Boundary != nil {
		plan.boundary.Enforcement = domain.BoundaryEnforced
	}
	plan.cmd, plan.request = cmd, req
	prepared = true
	return plan, nil
}

type offlineCapsule struct {
	root, work, executable string
}

func (c offlineCapsule) cleanup() { _ = os.RemoveAll(c.root) }

func (c offlineCapsule) env(terminal bool) []string {
	values := []string{"HOME=" + c.work, "TMPDIR=" + c.work, "XDG_CONFIG_HOME=" + c.work, "XDG_DATA_HOME=" + c.work,
		"XDG_CACHE_HOME=" + c.work, "LANG=C", "LC_ALL=C", "TZ=UTC"}
	if terminal {
		values = append(values, "TERM=xterm-256color")
	}
	return values
}

func (d *adapterDriver) stage(ctx context.Context) (offlineCapsule, error) {
	if err := os.MkdirAll(d.production.root, 0700); err != nil {
		return offlineCapsule{}, err
	}
	dir, err := os.MkdirTemp(d.production.root, "offline-")
	if err != nil {
		return offlineCapsule{}, err
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		return offlineCapsule{}, err
	}
	capsule := offlineCapsule{root: canonical, work: filepath.Join(canonical, "work"), executable: filepath.Join(canonical, "adapter")}
	if err := os.Mkdir(capsule.work, 0700); err != nil {
		capsule.cleanup()
		return offlineCapsule{}, err
	}
	if err := d.production.stageExecutable(ctx, d.Path, capsule.executable); err != nil {
		capsule.cleanup()
		return offlineCapsule{}, err
	}
	return capsule, nil
}

func openAdapterExecutable(path string, limit int64) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Size() <= 0 || info.Size() > limit {
		_ = f.Close()
		return nil, domain.Problem{Code: domain.Invalid, Message: "适配器须为已核验的本机可执行程序"}
	}
	return f, nil
}

func digestAdapterExecutable(source io.Reader, out *[sha256.Size]byte, limit int64) error {
	digest := sha256.New()
	size, err := io.Copy(digest, io.LimitReader(source, limit+1))
	if err != nil {
		return err
	}
	if size > limit {
		return domain.Problem{Code: domain.Invalid, Message: "适配器体积超出限制"}
	}
	*out = [sha256.Size]byte(digest.Sum(nil))
	return nil
}

func verifyAdapterContents(source io.Reader, target io.Writer, expected [sha256.Size]byte, limit int64) error {
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(target, digest), io.LimitReader(source, limit+1))
	if err != nil {
		return err
	}
	if size > limit || [sha256.Size]byte(digest.Sum(nil)) != expected {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "适配器文件摘要与启动配置不一致"}
	}
	return nil
}

func (p productionAdapter) stageExecutable(ctx context.Context, source, target string) error {
	limit := p.executableLimit()
	f, err := openAdapterExecutable(source, limit)
	if err != nil {
		return err
	}
	defer f.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0500)
	if err != nil {
		return err
	}
	err = verifyAdapterContents(f, out, p.hash, limit)
	if err := errors.Join(err, out.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	staged, err := os.Open(target)
	if err != nil {
		return err
	}
	defer staged.Close()
	if !p.checkFormat(staged) {
		return domain.Problem{Code: domain.Invalid, Message: "适配器的本机可执行格式不受支持"}
	}
	return nil
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
