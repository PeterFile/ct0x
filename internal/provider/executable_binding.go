package provider

import (
	"os"

	"agentworkspace/internal/domain"
)

type executableKey struct {
	id, path string
}

type executableBinding struct {
	selection    domain.ProviderSelection
	file         os.FileInfo
	fromMetadata bool
}

func (b executableBinding) current() bool {
	if b.file == nil {
		return false
	}
	file, err := os.Stat(b.selection.Path)
	return err == nil && os.SameFile(b.file, file) && b.file.Size() == file.Size() &&
		b.file.ModTime().Equal(file.ModTime()) && b.file.Mode() == file.Mode()
}

func (p *Provider) rememberExecutable(binding executableBinding) bool {
	if !binding.current() {
		return false
	}
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	if p.bindings == nil {
		p.bindings = make(map[executableKey]executableBinding)
	}
	p.bindings[executableKey{binding.selection.ID, binding.selection.Path}] = binding
	return true
}

func (p *Provider) executableBinding(id, path string) executableBinding {
	p.bindingMu.Lock()
	binding := p.bindings[executableKey{id, path}]
	p.bindingMu.Unlock()
	if binding.current() {
		return binding
	}
	return executableBinding{selection: domain.ProviderSelection{ID: id, Path: path}}
}

func (p *Provider) forgetExecutable(id, path string) {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	delete(p.bindings, executableKey{id, path})
}
