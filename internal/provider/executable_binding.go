package provider

import (
	"context"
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
	selection    domain.ProviderSelection
	piAccount    piAccountBinding
	files        []executableFile
	fromMetadata bool
	accountReady bool
}

type executableFile struct {
	path              string
	device, inode     uint64
	mode              uint32
	size              int64
	modified, changed unix.Timespec
}

func executableStat(path string) (executableFile, error) {
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return executableFile{}, err
	}
	return executableFile{path, uint64(stat.Dev), stat.Ino, uint32(stat.Mode), stat.Size, stat.Mtim, stat.Ctim}, nil
}

func inspectExecutable(id, path string) (string, *executableBinding) {
	file, err := executableStat(path)
	if err != nil {
		return "", nil
	}
	version, paths := proc.ExecutableMetadata(id, path)
	if len(paths) == 0 || paths[0] != path {
		return "", nil
	}
	files := []executableFile{file}
	for _, path := range paths[1:] {
		file, err := executableStat(path)
		if err != nil {
			return "", nil
		}
		files = append(files, file)
	}
	return version, &executableBinding{files: files, fromMetadata: version != ""}
}

func (b *executableBinding) current() bool {
	for _, prior := range b.files {
		file, err := executableStat(prior.path)
		if err != nil || file != prior {
			return false
		}
	}
	return true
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
		slices.Equal(prior.files, binding.files) {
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
