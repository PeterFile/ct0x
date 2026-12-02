package provider

import (
	"os"

	"agentworkspace/internal/domain"
)

type executableBinding struct {
	selection domain.ProviderSelection
	file      os.FileInfo
}

func (b executableBinding) current() bool {
	if b.file == nil {
		return false
	}
	file, err := os.Stat(b.selection.Path)
	return err == nil && os.SameFile(b.file, file) && b.file.Size() == file.Size() &&
		b.file.ModTime().Equal(file.ModTime())
}

func (p *Provider) rememberExecutable(binding executableBinding) bool {
	if !binding.current() {
		return false
	}
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	if p.bindings == nil {
		p.bindings = make(map[string]executableBinding)
	}
	p.bindings[binding.selection.ID] = binding
	return true
}

func (p *Provider) executableBinding(id, path string) executableBinding {
	p.bindingMu.Lock()
	binding := p.bindings[id]
	p.bindingMu.Unlock()
	if binding.selection.Path == path && binding.current() {
		return binding
	}
	return executableBinding{selection: domain.ProviderSelection{ID: id, Path: path}}
}
