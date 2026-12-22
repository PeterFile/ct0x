package provider

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

type cliBinary struct {
	spec                       domain.DriverSpec
	runtimeDir, configuredPath string
	minimum                    [3]int
	versionPrefix              string
	versionFromHandshake       bool
	allowMetadataLaunch        bool
	requireSession             bool
	nativeCandidate            func(*executableBinding) bool

	bindingMu sync.Mutex
	selected  domain.ProviderChoice
	probed    bool
	observed  *executableBinding
	bindings  map[string]*executableBinding
}

func newCLIBinary(paths map[string]string, runtimeDir string, spec domain.DriverSpec, minimum [3]int) cliBinary {
	return cliBinary{spec: spec, runtimeDir: runtimeDir, configuredPath: paths[spec.ID], minimum: minimum}
}

func (p *cliBinary) Spec() domain.DriverSpec {
	return p.spec.Clone()
}

func (p *cliBinary) UseBinary(choice domain.ProviderChoice) {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	p.selected = choice
}

func (p *cliBinary) choice() domain.ProviderChoice {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	return p.selected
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

func (p *cliBinary) installation(choice domain.ProviderChoice) (path string, allowNativeVersion bool, err error) {
	id := p.spec.ID
	selected := choice.Path
	if selected == "" {
		selected = p.configuredPath
	}
	if selected != "" {
		path, err := explicitPath(id, selected)
		if err == nil && choice.Path != "" && path != choice.Path {
			return "", false, domain.Conflict
		}
		return path, choice.Path == "" && !p.versionFromHandshake, err
	}
	if path := proc.FindTool(id); path != "" {
		if p.versionFromHandshake {
			if _, files := proc.ExecutableMetadata(id, path); len(files) > 0 {
				return files[0], false, nil
			}
		}
		return path, false, nil
	}
	return "", false, os.ErrNotExist
}

func (p *cliBinary) executable(choice domain.ProviderChoice) (string, error) {
	path, _, err := p.installation(choice)
	if err != nil {
		return "", err
	}
	if _, observed := p.observedExecutable(); !observed && !p.versionFromHandshake {
		if version, _ := proc.ExecutableMetadata(p.spec.ID, path); version == "" {
			return "", executableChanged
		}
	}
	return path, nil
}

func (p *cliBinary) Installations(ctx context.Context) (domain.ProviderInstallations, error) {
	choice := p.choice()
	candidates := p.nativeCandidates(ctx, choice)
	if len(candidates) == 0 && choice.Path == "" && p.configuredPath == "" && p.versionFromHandshake {
		return domain.ProviderInstallations{}, ctx.Err()
	}
	group := domain.ProviderInstallations{ID: p.spec.ID, Name: p.spec.DisplayName, ConfiguredPath: p.configuredPath, Candidates: publicCandidates(candidates)}
	if choice.Path != "" {
		group.Choice = &choice.ProviderBinary
	}
	return group, ctx.Err()
}

func discoveryInstallations(ctx context.Context) []domain.ProviderInstallations {
	var out []domain.ProviderInstallations
	for _, cli := range []struct{ id, name string }{
		{"gemini", "Gemini CLI"},
		{"copilot", "GitHub Copilot"},
	} {
		if found := installationCandidates(ctx, cli.id, proc.FindTools(cli.id), nil, domain.ProviderChoice{}); len(found) > 0 {
			out = append(out, domain.ProviderInstallations{ID: cli.id, Name: cli.name, DiscoveryOnly: true, Candidates: publicCandidates(found)})
		}
	}
	return out
}

func (p *cliBinary) BindBinary(ctx context.Context, input domain.ProviderBinary) (domain.ProviderChoice, error) {
	if input == (domain.ProviderBinary{}) {
		return domain.ProviderChoice{}, nil
	}
	if !filepath.IsAbs(input.Path) {
		return domain.ProviderChoice{}, domain.Invalid
	}
	for _, candidate := range p.nativeCandidates(ctx, p.choice()) {
		if candidate.Path != input.Path {
			continue
		}
		if candidate.Install != domain.InstallPresent || candidate.Version == "" || candidate.Version != input.Version {
			return domain.ProviderChoice{}, domain.Conflict
		}
		binding := candidate.binding
		if binding == nil {
			binding = inspectExecutable(p.spec.ID, candidate.Path)
			if binding == nil || binding.version() != candidate.Version {
				return domain.ProviderChoice{}, domain.Conflict
			}
			binding.contentSHA256 = binding.digest(ctx)
		}
		if binding.contentSHA256 == "" || !binding.matchesMetadata(ctx) || !binding.current() {
			return domain.ProviderChoice{}, domain.Conflict
		}
		if !supported(binding.version(), p.minimum) {
			return domain.ProviderChoice{}, domain.Conflict
		}
		return domain.ProviderChoice{ProviderBinary: candidate.ProviderBinary, ContentSHA256: binding.contentSHA256}, ctx.Err()
	}
	return domain.ProviderChoice{}, domain.NotFound
}

type installationCandidate struct {
	domain.ProviderCandidate
	binding *executableBinding
}

func publicCandidates(candidates []installationCandidate) []domain.ProviderCandidate {
	out := make([]domain.ProviderCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		out = append(out, candidate.ProviderCandidate)
	}
	return out
}

func (p *cliBinary) nativeCandidates(ctx context.Context, choice domain.ProviderChoice) []installationCandidate {
	id := p.spec.ID
	paths := make([]string, 0, 2)
	for _, preferred := range []string{choice.Path, p.configuredPath} {
		if preferred != "" {
			if path, err := explicitPath(id, preferred); err == nil {
				paths = append(paths, path)
			}
		}
	}
	paths = append(paths, proc.FindTools(id)...)
	candidates := installationCandidates(ctx, id, paths, p.executableBinding, choice)
	for i := range candidates {
		if version := candidates[i].Version; version != "" && !supported(version, p.minimum) {
			if p.nativeCandidate != nil && versionPattern.MatchString(version) {
				binding := candidates[i].binding
				if binding == nil {
					binding = inspectExecutable(id, candidates[i].Path)
				}
				if p.nativeCandidate(binding) {
					continue
				}
			}
			candidates[i].Install = domain.InstallIncompatible
		}
	}
	return candidates
}

func installationCandidates(ctx context.Context, id string, paths []string, verifiedBinding func(string) *executableBinding, choice domain.ProviderChoice) []installationCandidate {
	type installation struct {
		domain.ProviderBinary
		file os.FileInfo
	}
	out := make([]installationCandidate, 0, len(paths))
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
		pinned := choice.Path == real
		var version string
		if !pinned {
			version = proc.Version(ctx, id, path, proc.MetadataOnly)
		}
		var binding *executableBinding
		if version == "" && verifiedBinding != nil {
			if verified := verifiedBinding(real); verified != nil && verified.contentSHA256 != "" &&
				(!pinned || verified.contentSHA256 == choice.ContentSHA256) {
				binding = verified
				version = binding.version()
			}
		}
		if slices.ContainsFunc(seen, func(prior installation) bool {
			return prior.Path == real || os.SameFile(file, prior.file) && (version == "" || version == prior.Version)
		}) {
			continue
		}
		binary := domain.ProviderBinary{Path: real, Version: version}
		install := domain.InstallPresent
		if pinned && binding == nil {
			install = domain.InstallIncompatible
		}
		seen = append(seen, installation{binary, file})
		out = append(out, installationCandidate{domain.ProviderCandidate{ProviderBinary: binary, Install: install}, binding})
	}
	return out
}
