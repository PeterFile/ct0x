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
	offlineAdapterTimeout      = 2 * time.Minute
)

type productionAdapter struct {
	root     string
	hash     [sha256.Size]byte
	verified bool
}

func NewProductionRegistry(base domain.Provider, runtimeDir, config string) (*Registry, error) {
	if !filepath.IsAbs(runtimeDir) {
		return nil, domain.Invalid
	}
	if config == "" {
		return NewRegistry(base)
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
		var checksum string
		if err := decodeExactJSONObject(raw, map[string]any{
			"id": &descriptor.ID, "path": &descriptor.Path, "version": &descriptor.Version,
			"transport": &descriptor.Transport, "sha256": &checksum,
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
	r, err := NewRegistry(base, descriptors...)
	if err != nil {
		return nil, err
	}
	for id, policy := range policies {
		d := r.selected[id]
		if f, err := openOfflineExecutable(d.Path); err == nil {
			policy.verified = verifyOfflineContents(f, io.Discard, policy.hash) == nil && offlineExecutableFormat(f)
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
	if err := os.MkdirAll(d.production.root, 0700); err != nil {
		return nil, "", nil, err
	}
	dir, err := os.MkdirTemp(d.production.root, "offline-")
	if err != nil {
		return nil, "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		cleanup()
		return nil, "", nil, err
	}
	dir = canonical
	prepared := false
	defer func() {
		if !prepared {
			cleanup()
		}
	}()
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0700); err != nil {
		return nil, "", nil, err
	}
	binary := filepath.Join(dir, "adapter")
	if err := stageOfflineExecutable(ctx, d.Path, binary, d.production.hash); err != nil {
		return nil, "", nil, err
	}
	cmd, err := offlineSandboxCommand(dir, work, binary)
	if err != nil {
		return nil, "", nil, err
	}
	cmd.Dir = work
	cmd.Env = []string{"HOME=" + work, "TMPDIR=" + work, "XDG_CONFIG_HOME=" + work, "XDG_DATA_HOME=" + work,
		"XDG_CACHE_HOME=" + work, "LANG=C", "LC_ALL=C", "TZ=UTC"}
	prepared = true
	return cmd, work, cleanup, nil
}

func openOfflineExecutable(path string) (*os.File, error) {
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
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Size() <= 0 || info.Size() > maxOfflineExecutable {
		_ = f.Close()
		return nil, domain.Problem{Code: domain.Invalid, Message: "离线适配器须为已核验的本机可执行程序"}
	}
	return f, nil
}

func verifyOfflineContents(source io.Reader, target io.Writer, expected [sha256.Size]byte) error {
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(target, digest), io.LimitReader(source, maxOfflineExecutable+1))
	if err != nil {
		return err
	}
	if size > maxOfflineExecutable || [sha256.Size]byte(digest.Sum(nil)) != expected {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "离线适配器文件摘要与启动配置不一致"}
	}
	return nil
}

func stageOfflineExecutable(ctx context.Context, source, target string, expected [sha256.Size]byte) error {
	f, err := openOfflineExecutable(source)
	if err != nil {
		return err
	}
	defer f.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0500)
	if err != nil {
		return err
	}
	err = verifyOfflineContents(f, out, expected)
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
	if !offlineExecutableFormat(staged) {
		return domain.Problem{Code: domain.Invalid, Message: "离线适配器的本机可执行格式不受支持"}
	}
	return nil
}
