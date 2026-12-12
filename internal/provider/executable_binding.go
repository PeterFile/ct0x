package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

type executableKey struct {
	id, path string
}

type executableBinding struct {
	selection     domain.ProviderSelection
	piAccount     piAccountBinding
	piModels      []domain.PiModelCandidate
	piNative      piNativeBinding
	files         []executableFile
	contentSHA256 string
	fromMetadata  bool
	accountReady  bool
	codexSteer    bool
}

type executableFile struct {
	path              string
	device, inode     uint64
	mode              uint32
	size              int64
	modified, changed unix.Timespec
}

type piNativeAsset struct {
	file   executableFile
	digest [32]byte
}

type piNativeBinding struct {
	assets    [3]piNativeAsset
	candidate bool
	ready     bool
}

func (p *piNativeBinding) bound() bool {
	return p.assets[0].file.path != ""
}

func (a piNativeAsset) current() bool {
	path := a.file.path
	if path == "" {
		return true
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return false
	}
	current, err := executableStat(path)
	return err == nil && current == a.file
}

func executableStat(path string) (executableFile, error) {
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return executableFile{}, err
	}
	return executableFileFromStat(path, stat), nil
}

func executableFileFromStat(path string, stat unix.Stat_t) executableFile {
	return executableFile{path, uint64(stat.Dev), stat.Ino, uint32(stat.Mode), stat.Size, stat.Mtim, stat.Ctim}
}

func (f executableFile) fingerprint() string {
	fields := fmt.Sprintf("%x:%x:%x:%x:%x:%x:%x:%x", f.device, f.inode, f.mode, f.size,
		f.modified.Sec, f.modified.Nsec, f.changed.Sec, f.changed.Nsec)
	sum := sha256.Sum256([]byte(fields))
	return "stat:" + hex.EncodeToString(sum[:])
}

func (b *executableBinding) identity(contentSHA256 string) string {
	var identity string
	if contentSHA256 != "" {
		identity = "sha256:" + contentSHA256
	} else {
		identity = b.files[0].fingerprint()
	}
	for _, file := range b.files[1:] {
		identity += "/" + file.fingerprint()
	}
	if b.piNative.bound() {
		digest := sha256.New()
		for _, asset := range b.piNative.assets {
			fmt.Fprintln(digest, asset.file.path, asset.file.fingerprint(), hex.EncodeToString(asset.digest[:]))
		}
		identity += "/pi-assets:" + hex.EncodeToString(digest.Sum(nil))
	}
	return identity
}

func inspectExecutable(id, path string) *executableBinding {
	file, err := executableStat(path)
	if err != nil {
		return nil
	}
	version, paths := proc.ExecutableMetadata(id, path)
	if len(paths) == 0 || paths[0] != path {
		return nil
	}
	files := []executableFile{file}
	for _, path := range paths[1:] {
		file, err := executableStat(path)
		if err != nil {
			return nil
		}
		files = append(files, file)
	}
	return &executableBinding{
		selection: domain.ProviderSelection{ID: id, Path: path, Version: version},
		files:     files, fromMetadata: version != "",
	}
}

func (b *executableBinding) current() bool {
	if b.contentSHA256 != "" {
		path := b.files[0].path
		if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
			return false
		}
	}
	for _, prior := range b.files {
		file, err := executableStat(prior.path)
		if err != nil || file != prior {
			return false
		}
	}
	if b.piNative.bound() {
		for _, asset := range b.piNative.assets {
			if !asset.current() {
				return false
			}
		}
	}
	return true
}

func (b *executableBinding) digest(ctx context.Context) string {
	prior := b.files[0]
	fd, err := unix.Open(prior.path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	file := os.NewFile(uintptr(fd), prior.path)
	defer file.Close()
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || executableFileFromStat(prior.path, stat) != prior ||
		stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0111 == 0 {
		return ""
	}
	hash := sha256.New()
	if _, err := io.CopyN(hash, file, prior.size); err != nil || ctx.Err() != nil || !b.current() {
		return ""
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (b executableBinding) version() string {
	return strings.TrimPrefix(b.selection.Version, "codex-cli ")
}

func (b *executableBinding) matchesMetadata(ctx context.Context) bool {
	version := proc.Version(ctx, b.selection.ID, b.selection.Path, proc.MetadataOnly)
	if b.fromMetadata {
		return version == b.version()
	}
	return version == ""
}

var executableChanged = &domain.Problem{Code: domain.Unavailable, Message: "所选提供方版本尚未通过检测或已经变化，请重新检测"}

func (b *executableBinding) check() error {
	if b != nil && !b.current() {
		return executableChanged
	}
	return nil
}

func (b *executableBinding) launchGate(forward func(domain.ProviderEvent) error) func(domain.ProviderEvent) error {
	if b == nil {
		return forward
	}
	return func(event domain.ProviderEvent) error {
		if err := b.check(); err != nil {
			return err
		}
		if forward != nil {
			if err := forward(event); err != nil {
				return err
			}
		}
		return b.check()
	}
}

func (p *Provider) beginExecutableProbe(id string) {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	if p.observed == nil {
		p.observed = make(map[string]*executableBinding)
	}
	if _, observed := p.observed[id]; !observed {
		p.observed[id] = nil
	}
}

func (p *Provider) rememberExecutable(binding *executableBinding) {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	if p.bindings == nil {
		p.bindings = make(map[executableKey]*executableBinding)
	}
	key := executableKey{binding.selection.ID, binding.selection.Path}
	if prior := p.bindings[key]; prior != nil && prior.selection == binding.selection && prior.piAccount == binding.piAccount && prior.accountReady == binding.accountReady &&
		prior.piNative == binding.piNative && prior.codexSteer == binding.codexSteer &&
		prior.contentSHA256 == binding.contentSHA256 && slices.Equal(prior.files, binding.files) {
		binding = prior
	}
	p.bindings[key] = binding
	p.observed[key.id] = binding
}

func (p *Provider) observedExecutable(id string) (*executableBinding, bool) {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	binding, observed := p.observed[id]
	return binding, observed
}

func (p *Provider) executableBinding(id, path string) *executableBinding {
	p.bindingMu.Lock()
	binding := p.bindings[executableKey{id, path}]
	p.bindingMu.Unlock()
	if binding != nil && binding.current() {
		return binding
	}
	return nil
}

func (p *Provider) forgetExecutable(id, path string) {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	delete(p.bindings, executableKey{id, path})
	p.observed[id] = nil
}
