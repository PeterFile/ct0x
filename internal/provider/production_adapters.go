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

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

const (
	maxProductionAdapterConfig = 16 << 10
	maxProductionAdapters      = 16
	maxOfflineExecutable       = 64 << 20
	maxOpenCodeExecutable      = 512 << 20
	offlineAdapterTimeout      = 2 * time.Minute
)

type productionAdapter struct {
	root           string
	displayName    string
	hash           [sha256.Size]byte
	pinnedHash     bool
	verified       bool
	openCode       *openCodeLocalModel
	ptyAgent       bool
	allowWorkspace bool
	allowMCP       bool
	allowNetwork   bool
}

func (p productionAdapter) policyEnabled() bool {
	return p.allowWorkspace || p.allowMCP || p.allowNetwork
}

func (p productionAdapter) executableLimit() int64 {
	if p.openCode != nil || p.policyEnabled() || !p.pinnedHash {
		return maxOpenCodeExecutable
	}
	return maxOfflineExecutable
}

func (p productionAdapter) available() bool {
	if p.openCode != nil {
		return openCodeSandboxAvailable()
	}
	return offlineSandboxAvailable()
}

func (p productionAdapter) checkFormat(file *os.File) bool {
	if p.openCode != nil || p.policyEnabled() || !p.pinnedHash {
		return policyExecutableFormat(file)
	}
	return offlineExecutableFormat(file)
}

func NewProductionRegistry(base domain.Provider, runtimeDir, config string) (*Registry, error) {
	if !filepath.IsAbs(runtimeDir) {
		return nil, domain.Invalid
	}
	if len(config) > maxProductionAdapterConfig {
		return nil, domain.Invalid
	}
	var paths map[string]string
	if native, ok := base.(*Provider); ok {
		if native == nil {
			return nil, domain.Invalid
		}
		paths = native.paths
	}
	var entries []json.RawMessage
	if config != "" {
		if err := json.Unmarshal([]byte(config), &entries); err != nil || entries == nil || len(entries) > maxProductionAdapters {
			return nil, domain.Invalid
		}
	}
	descriptors := make([]AdapterDescriptor, 0, len(entries))
	policies := make(map[string]productionAdapter, len(entries))
	for _, raw := range entries {
		var descriptor AdapterDescriptor
		var name, checksum, profile, modelEndpoint, modelID string
		var allowWorkspace, allowMCP, allowNetwork bool
		if err := decodeExactJSONObject(raw, map[string]any{
			"id": &descriptor.ID, "name": &name, "path": &descriptor.Path, "version": &descriptor.Version,
			"transport": &descriptor.Transport, "sha256": &checksum, "profile": &profile,
			"model_endpoint": &modelEndpoint, "model_id": &modelID,
			"workspace": &allowWorkspace, "mcp": &allowMCP, "network": &allowNetwork,
		}, false); err != nil {
			return nil, domain.Invalid
		}
		if path, ok := paths[descriptor.ID]; ok {
			descriptor.Path = path
		}
		if !filepath.IsAbs(descriptor.Path) || strings.ContainsRune(descriptor.Path, '\x00') {
			return nil, domain.Invalid
		}
		if allowMCP && descriptor.Transport != TransportACP {
			return nil, domain.Invalid
		}
		canonical, err := filepath.EvalSymlinks(descriptor.Path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, domain.Invalid
		}
		if err == nil {
			descriptor.Path = canonical
		}
		if descriptor.Version == "" {
			descriptor.Version = proc.Version(context.Background(), descriptor.ID, descriptor.Path, proc.MetadataOnly)
		}
		if descriptor.Version == "" || len(descriptor.Version) > 64 || strings.ContainsAny(descriptor.Version, "\x00\r\n") ||
			strings.TrimSpace(descriptor.Version) != descriptor.Version {
			return nil, domain.Invalid
		}
		policy := productionAdapter{
			root:           runtimeDir,
			displayName:    strings.TrimSpace(name),
			allowWorkspace: allowWorkspace,
			allowMCP:       allowMCP,
			allowNetwork:   allowNetwork,
		}
		if checksum != "" {
			if len(checksum) != sha256.Size*2 || checksum != strings.ToLower(checksum) {
				return nil, domain.Invalid
			}
			if _, err := hex.Decode(policy.hash[:], []byte(checksum)); err != nil {
				return nil, domain.Invalid
			}
			policy.pinnedHash = true
		}
		switch profile {
		case "":
			if modelEndpoint != "" || modelID != "" {
				return nil, domain.Invalid
			}
		case openCodeProfile:
			if descriptor.Transport != TransportACP || allowWorkspace || allowMCP || allowNetwork || !policy.pinnedHash {
				return nil, domain.Invalid
			}
			var err error
			policy.openCode, err = parseOpenCodeLocalModel(modelEndpoint, modelID)
			if err != nil {
				return nil, err
			}
		case ptyAgentProfile:
			if descriptor.Transport != TransportPTY || modelEndpoint != "" || modelID != "" || allowMCP {
				return nil, domain.Invalid
			}
			policy.ptyAgent = true
		default:
			return nil, domain.Invalid
		}
		if allowMCP {
			descriptor.Capabilities.MCP = true
		}
		descriptor.Timeout, descriptor.NoAccount = offlineAdapterTimeout, true
		policies[descriptor.ID] = policy
		descriptors = append(descriptors, descriptor)
	}
	for id := range paths {
		if _, configured := policies[id]; !configured {
			if _, builtin := managedCLIByID(id); !builtin {
				return nil, domain.Problem{Code: domain.Invalid, Message: "--provider-path 指定了未注册的服务商 " + id}
			}
		}
	}
	r, err := newRegistry(base, true, descriptors...)
	if err != nil {
		return nil, err
	}
	r.productionRoot = runtimeDir
	for id, policy := range policies {
		d := r.selected[id]
		if f, err := openAdapterExecutable(d.Path, policy.executableLimit()); err == nil {
			if policy.pinnedHash {
				policy.verified = verifyAdapterContents(f, io.Discard, policy.hash, policy.executableLimit()) == nil && policy.checkFormat(f)
			} else {
				policy.verified = digestAdapterExecutable(f, &policy.hash, policy.executableLimit()) == nil && policy.checkFormat(f)
			}
			_ = f.Close()
		}
		d.production = &policy
		if policy.verified {
			d.executableIdentity = "sha256:" + hex.EncodeToString(policy.hash[:])
		} else if policy.pinnedHash {
			d.executableIdentity = "sha256:" + hex.EncodeToString(policy.hash[:])
		}
		r.selected[id] = d
	}
	return r, nil
}

func (d registeredAdapter) command(ctx context.Context, req domain.RunRequest) (*exec.Cmd, domain.RunRequest, func(), error) {
	if d.production == nil {
		cmd := exec.Command(d.Path, d.Args...)
		cmd.Dir, cmd.Env = req.CWD, d.Env
		if cmd.Env == nil {
			cmd.Env = []string{}
		}
		return cmd, req, func() {}, nil
	}
	if !offlineSandboxAvailable() {
		return nil, req, nil, domain.Problem{Code: domain.Unavailable, Message: "此系统不支持已配置的离线适配器隔离"}
	}
	if !d.production.policyEnabled() {
		capsule, err := d.stage(ctx)
		if err != nil {
			return nil, req, nil, err
		}
		cmd, err := offlineSandboxCommand(capsule.root, capsule.work, capsule.executable)
		if err != nil {
			capsule.cleanup()
			return nil, req, nil, err
		}
		cmd.Dir, cmd.Env = capsule.work, capsule.env(false)
		req.CWD = capsule.work
		return cmd, req, capsule.cleanup, nil
	}
	return d.policyCommand(ctx, req)
}

func (d registeredAdapter) policyCommand(ctx context.Context, req domain.RunRequest) (*exec.Cmd, domain.RunRequest, func(), error) {
	if req.NetworkMode != "" && !req.NetworkMode.Valid() {
		return nil, req, nil, domain.Invalid
	}
	capsule, err := d.stage(ctx)
	if err != nil {
		return nil, req, nil, err
	}
	var cleanups []func()
	cleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
		capsule.cleanup()
	}
	profileDir := filepath.Join(capsule.root, "profile")
	if err := os.Mkdir(profileDir, 0700); err != nil {
		cleanup()
		return nil, req, nil, err
	}
	workDir := capsule.work
	var writableRoots []string
	if d.production.allowWorkspace {
		canonical, err := filepath.EvalSymlinks(req.CWD)
		if err != nil || !filepath.IsAbs(canonical) {
			cleanup()
			return nil, req, nil, domain.Unavailable
		}
		info, err := os.Stat(canonical)
		if err != nil || !info.IsDir() {
			cleanup()
			return nil, req, nil, domain.Unavailable
		}
		workDir = canonical
		writableRoots = []string{canonical}
	} else {
		writableRoots = []string{capsule.work}
	}
	env := []string{
		"HOME=" + profileDir, "TMPDIR=" + profileDir,
		"XDG_CONFIG_HOME=" + profileDir, "XDG_DATA_HOME=" + profileDir,
		"XDG_CACHE_HOME=" + profileDir, "LANG=C", "LC_ALL=C", "TZ=UTC",
	}
	wantMCP := d.production.allowMCP && req.MCPURL != ""
	wantPublic := d.production.allowNetwork && req.NetworkMode == domain.NetworkPublicEgress
	var loopbackPorts []string
	var proxySock, envFile string
	var proxyPort uint16
	if wantMCP || wantPublic {
		proxyCfg := adapterProxyConfig{allowPublicEgress: wantPublic}
		if wantMCP {
			proxyCfg.mcpURL, proxyCfg.mcpToken = req.MCPURL, req.MCPToken
		}
		var proxy *adapterProxy
		var addr string
		if runtime.GOOS == "darwin" {
			proxy, addr, err = startDarwinAdapterProxy(ctx, proxyCfg)
			if err == nil {
				cleanups = append(cleanups, func() { _ = proxy.Close() })
				loopbackPorts = append(loopbackPorts, addr)
			}
		} else {
			proxySock = filepath.Join(capsule.root, "proxy.sock")
			proxy, proxyPort, err = startLinuxAdapterProxy(ctx, proxySock, proxyCfg)
			if err == nil {
				cleanups = append(cleanups, func() { _ = proxy.Close() })
				addr = "127.0.0.1:" + itoa(int(proxyPort))
			}
		}
		if err != nil {
			cleanup()
			return nil, req, nil, err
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
		if runtime.GOOS != "darwin" {
			envBytes, err := json.Marshal(env)
			if err != nil {
				cleanup()
				return nil, req, nil, err
			}
			envFile = filepath.Join(profileDir, "proxy-env.json")
			if err := os.WriteFile(envFile, envBytes, 0400); err != nil {
				cleanup()
				return nil, req, nil, err
			}
		}
	}
	cmd, err := policySandboxCommand(capsule.root, profileDir, workDir, capsule.executable,
		nil, writableRoots, loopbackPorts, env, proxySock, proxyPort, envFile)
	if err != nil {
		cleanup()
		return nil, req, nil, err
	}
	req.CWD = workDir
	return cmd, req, cleanup, nil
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

func (d registeredAdapter) stage(ctx context.Context) (offlineCapsule, error) {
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
