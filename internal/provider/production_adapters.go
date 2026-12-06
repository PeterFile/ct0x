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
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

const (
	maxProductionAdapterConfig = 16 << 10
	maxProductionAdapters      = 16
	maxOfflineExecutable       = 64 << 20
	maxOpenCodeExecutable      = 512 << 20
	offlineAdapterTimeout      = 2 * time.Minute
)

type productionAdapter struct {
	root     string
	hash     [sha256.Size]byte
	verified bool
	openCode *openCodeLocalModel
	ptyAgent bool
}

func (p productionAdapter) executableLimit() int64 {
	if p.openCode != nil {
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
	if p.openCode != nil {
		return openCodeExecutableFormat(file)
	}
	return offlineExecutableFormat(file)
}

func NewProductionRegistry(base domain.Provider, runtimeDir, config string) (*Registry, error) {
	if !filepath.IsAbs(runtimeDir) {
		return nil, domain.Invalid
	}
	if config == "" {
		registry, err := NewRegistry(base)
		if err == nil {
			registry.productionRoot = runtimeDir
		}
		return registry, err
	}
	if len(config) > maxProductionAdapterConfig {
		return nil, domain.Invalid
	}
	var entries []json.RawMessage
	if err := json.Unmarshal([]byte(config), &entries); err != nil || entries == nil || len(entries) > maxProductionAdapters {
		return nil, domain.Invalid
	}
	descriptors := make([]AdapterDescriptor, 0, len(entries))
	policies := make(map[string]productionAdapter, len(entries))
	for _, raw := range entries {
		var descriptor AdapterDescriptor
		var checksum, profile, modelEndpoint, modelID string
		if err := decodeExactJSONObject(raw, map[string]any{
			"id": &descriptor.ID, "path": &descriptor.Path, "version": &descriptor.Version,
			"transport": &descriptor.Transport, "sha256": &checksum, "profile": &profile,
			"model_endpoint": &modelEndpoint, "model_id": &modelID,
		}, false); err != nil {
			return nil, domain.Invalid
		}
		if slices.ContainsFunc(discoveryCLIs, func(cli struct{ id, name string }) bool { return cli.id == descriptor.ID }) {
			return nil, domain.Conflict
		}
		if descriptor.Version == "" || len(descriptor.Version) > 64 || strings.ContainsAny(descriptor.Version, "\x00\r\n") ||
			strings.TrimSpace(descriptor.Version) != descriptor.Version || len(checksum) != sha256.Size*2 || checksum != strings.ToLower(checksum) ||
			!filepath.IsAbs(descriptor.Path) || strings.ContainsRune(descriptor.Path, '\x00') {
			return nil, domain.Invalid
		}
		var policy productionAdapter
		switch profile {
		case "":
			if modelEndpoint != "" || modelID != "" {
				return nil, domain.Invalid
			}
		case openCodeProfile:
			if descriptor.Version != openCodeVersion || descriptor.Transport != TransportACP {
				return nil, domain.Invalid
			}
			var err error
			policy.openCode, err = parseOpenCodeLocalModel(modelEndpoint, modelID)
			if err != nil {
				return nil, err
			}
		case ptyAgentProfile:
			if descriptor.Transport != TransportPTY || modelEndpoint != "" || modelID != "" {
				return nil, domain.Invalid
			}
			policy.ptyAgent = true
		default:
			return nil, domain.Invalid
		}
		if _, err := hex.Decode(policy.hash[:], []byte(checksum)); err != nil {
			return nil, domain.Invalid
		}
		canonical, err := filepath.EvalSymlinks(descriptor.Path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, domain.Invalid
		}
		if err == nil {
			descriptor.Path = canonical
		}
		descriptor.Timeout, descriptor.NoAccount = offlineAdapterTimeout, true
		policy.root = runtimeDir
		policies[descriptor.ID] = policy
		descriptors = append(descriptors, descriptor)
	}
	r, err := newRegistry(base, true, descriptors...)
	if err != nil {
		return nil, err
	}
	r.productionRoot = runtimeDir
	for id, policy := range policies {
		d := r.selected[id]
		if f, err := openAdapterExecutable(d.Path, policy.executableLimit()); err == nil {
			policy.verified = verifyAdapterContents(f, io.Discard, policy.hash, policy.executableLimit()) == nil && policy.checkFormat(f)
			_ = f.Close()
		}
		d.production = &policy
		d.executableIdentity = "sha256:" + hex.EncodeToString(policy.hash[:])
		r.selected[id] = d
	}
	return r, nil
}

func (d registeredAdapter) command(ctx context.Context, req domain.RunRequest) (*exec.Cmd, string, func(), error) {
	if d.production == nil {
		cmd := exec.Command(d.Path, d.Args...)
		cmd.Dir, cmd.Env = req.CWD, d.Env
		if cmd.Env == nil {
			cmd.Env = []string{}
		}
		return cmd, req.CWD, func() {}, nil
	}
	if !offlineSandboxAvailable() {
		return nil, "", nil, domain.Problem{Code: domain.Unavailable, Message: "此系统不支持已配置的离线适配器隔离"}
	}
	capsule, err := d.stage(ctx)
	if err != nil {
		return nil, "", nil, err
	}
	cmd, err := offlineSandboxCommand(capsule.root, capsule.work, capsule.executable)
	if err != nil {
		capsule.cleanup()
		return nil, "", nil, err
	}
	cmd.Dir, cmd.Env = capsule.work, capsule.env(false)
	return cmd, capsule.work, capsule.cleanup, nil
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
