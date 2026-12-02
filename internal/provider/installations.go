package provider

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

type nativeCLI struct {
	id, name, transport string
	minimum             [3]int
}

var nativeCLIs = []nativeCLI{
	{"pi", "Pi", "rpc", [3]int{1, 5, 2}},
	{"codex", "Codex", "app-server", [3]int{0, 172, 0}},
}

var discoveryCLIs = []struct{ id, name string }{
	{"claude", "Claude Code"},
	{"opencode", "OpenCode"},
	{"gemini", "Gemini CLI"},
	{"copilot", "GitHub Copilot"},
}

func (p *Provider) configuredPath(id string) string {
	if id == "pi" {
		return p.piPath
	}
	return p.codexPath
}

func (p *Provider) UseProviderChoices(choices map[string]domain.ProviderBinary) {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	p.choices = choices
}

func (p *Provider) choice(id string) domain.ProviderBinary {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	return p.choices[id]
}

func explicitPath(id, path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", domain.Invalid
	}
	found, err := proc.LookPath(path)
	if err != nil {
		return "", err
	}
	_, files := proc.ExecutableMetadata(id, proc.Unwrap(id, found))
	if len(files) == 0 {
		return "", domain.Invalid
	}
	return files[0], nil
}

func (p *Provider) installation(id string, choice domain.ProviderBinary) (path string, allowNativeVersion bool, err error) {
	if id != "pi" && id != "codex" {
		return "", false, domain.Invalid
	}
	selected := choice.Path
	if selected == "" {
		selected = p.configuredPath(id)
	}
	if selected != "" {
		path, err := explicitPath(id, selected)
		if err == nil && choice.Path != "" && path != choice.Path {
			return "", false, domain.Conflict
		}
		return path, choice.Path == "", err
	}
	if path := proc.FindTool(id); path != "" {
		return path, false, nil
	}
	return "", false, os.ErrNotExist
}

func (p *Provider) executable(id string, choice domain.ProviderBinary) (string, error) {
	path, _, err := p.installation(id, choice)
	if err != nil {
		return "", err
	}
	if _, observed := p.observedExecutable(id); !observed {
		if version, _ := proc.ExecutableMetadata(id, path); version == "" {
			return "", executableChanged
		}
	}
	return path, nil
}

func (p *Provider) ProviderInstallations(ctx context.Context) ([]domain.ProviderInstallations, error) {
	var out []domain.ProviderInstallations
	for _, cli := range nativeCLIs {
		choice, configured := p.choice(cli.id), p.configuredPath(cli.id)
		group := domain.ProviderInstallations{ID: cli.id, Name: cli.name, ConfiguredPath: configured,
			Candidates: p.nativeCandidates(ctx, cli, choice, configured)}
		if choice.Path != "" {
			group.Choice = &choice
		}
		out = append(out, group)
	}
	for _, cli := range discoveryCLIs {
		if candidates := p.candidates(ctx, cli.id, proc.FindTools(cli.id), false); len(candidates) > 0 {
			out = append(out, domain.ProviderInstallations{ID: cli.id, Name: cli.name, DiscoveryOnly: true, Candidates: candidates})
		}
	}
	return out, ctx.Err()
}

func (p *Provider) ValidateProviderChoice(ctx context.Context, id string, input domain.ProviderBinary) error {
	for _, cli := range nativeCLIs {
		if cli.id != id {
			continue
		}
		if input == (domain.ProviderBinary{}) {
			return nil
		}
		if !filepath.IsAbs(input.Path) {
			return domain.Invalid
		}
		for _, candidate := range p.nativeCandidates(ctx, cli, p.choice(id), p.configuredPath(id)) {
			if candidate.Path == input.Path {
				if candidate.Install != domain.InstallPresent || candidate.Version != input.Version {
					return domain.Conflict
				}
				return nil
			}
		}
		return domain.NotFound
	}
	return domain.Invalid
}

func (p *Provider) nativeCandidates(ctx context.Context, cli nativeCLI, choice domain.ProviderBinary, configured string) []domain.ProviderCandidate {
	paths := make([]string, 0, 2)
	for _, preferred := range []string{choice.Path, configured} {
		if preferred != "" {
			if path, err := explicitPath(cli.id, preferred); err == nil {
				paths = append(paths, path)
			}
		}
	}
	paths = append(paths, proc.FindTools(cli.id)...)
	candidates := p.candidates(ctx, cli.id, paths, true)
	for i := range candidates {
		if version := candidates[i].Version; version != "" && !supported(version, cli.minimum) {
			candidates[i].Install = domain.InstallIncompatible
		}
	}
	return candidates
}

func (p *Provider) candidates(ctx context.Context, id string, paths []string, native bool) []domain.ProviderCandidate {
	type installation struct {
		domain.ProviderBinary
		file os.FileInfo
	}
	out := make([]domain.ProviderCandidate, 0, len(paths))
	seen := make([]installation, 0, len(paths))
	for _, path := range paths {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		file, err := os.Stat(real)
		if err != nil || !file.Mode().IsRegular() || file.Mode().Perm()&0111 == 0 {
			continue
		}
		version := proc.Version(ctx, id, path, proc.MetadataOnly)
		if version == "" && native {
			if binding := p.executableBinding(id, real); binding != nil && !binding.fromMetadata {
				version = binding.version()
			}
		}
		if slices.ContainsFunc(seen, func(prior installation) bool {
			return prior.Path == real || os.SameFile(file, prior.file) && (version == "" || version == prior.Version)
		}) {
			continue
		}
		binary := domain.ProviderBinary{Path: real, Version: version}
		seen = append(seen, installation{binary, file})
		out = append(out, domain.ProviderCandidate{ProviderBinary: binary, Install: domain.InstallPresent})
	}
	return out
}
