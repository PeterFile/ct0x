package provider

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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

var managedExtraCLIs = []nativeCLI{
	{"claude", "Claude Code", "stream-json", [3]int{2, 0, 0}},
	{"opencode", "OpenCode", openCodeTransport(), [3]int{1, 0, 0}},
}

var discoveryCLIs = []struct{ id, name string }{
	{"gemini", "Gemini CLI"},
	{"copilot", "GitHub Copilot"},
}

func openCodeTransport() string {
	if runtime.GOOS == "darwin" {
		return "opencode-serve"
	}
	return string(TransportACP)
}

func managedCLIs() []nativeCLI {
	return slices.Concat(nativeCLIs, managedExtraCLIs)
}

func managedCLIByID(id string) (nativeCLI, bool) {
	for _, cli := range managedCLIs() {
		if cli.id == id {
			return cli, true
		}
	}
	return nativeCLI{}, false
}

func (p *Provider) configuredPath(id string) string {
	switch id {
	case "pi":
		return p.piPath
	case "codex":
		return p.codexPath
	default:
		return ""
	}
}

func (p *Provider) UseProviderChoices(choices map[string]domain.ProviderChoice) {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	p.choices = choices
}

func (p *Provider) choice(id string) domain.ProviderChoice {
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

func (p *Provider) installation(id string, choice domain.ProviderChoice) (path string, allowNativeVersion bool, err error) {
	cli, ok := managedCLIByID(id)
	if !ok {
		return "", false, domain.Invalid
	}
	isNative := cli.id == "pi" || cli.id == "codex"
	selected := choice.Path
	if selected == "" && isNative {
		selected = p.configuredPath(id)
	}
	if selected != "" {
		path, err := explicitPath(id, selected)
		if err == nil && choice.Path != "" && path != choice.Path {
			return "", false, domain.Conflict
		}
		return path, choice.Path == "" && isNative, err
	}
	if path := proc.FindTool(id); path != "" {
		if !isNative {
			if _, files := proc.ExecutableMetadata(id, path); len(files) > 0 {
				return files[0], false, nil
			}
		}
		return path, false, nil
	}
	return "", false, os.ErrNotExist
}

func (p *Provider) executable(id string, choice domain.ProviderChoice) (string, error) {
	path, _, err := p.installation(id, choice)
	if err != nil {
		return "", err
	}
	if _, observed := p.observedExecutable(id); !observed && (id == "pi" || id == "codex") {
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
			Candidates: publicCandidates(p.nativeCandidates(ctx, cli, choice))}
		if choice.Path != "" {
			group.Choice = &choice.ProviderBinary
		}
		out = append(out, group)
	}
	for _, cli := range managedExtraCLIs {
		choice := p.choice(cli.id)
		candidates := p.nativeCandidates(ctx, cli, choice)
		if len(candidates) == 0 && choice.Path == "" {
			continue
		}
		group := domain.ProviderInstallations{ID: cli.id, Name: cli.name, Candidates: publicCandidates(candidates)}
		if choice.Path != "" {
			group.Choice = &choice.ProviderBinary
		}
		out = append(out, group)
	}
	for _, cli := range discoveryCLIs {
		if candidates := p.candidates(ctx, cli.id, proc.FindTools(cli.id), false, domain.ProviderChoice{}); len(candidates) > 0 {
			out = append(out, domain.ProviderInstallations{ID: cli.id, Name: cli.name, DiscoveryOnly: true, Candidates: publicCandidates(candidates)})
		}
	}
	return out, ctx.Err()
}

func (p *Provider) BindProviderChoice(ctx context.Context, id string, input domain.ProviderBinary) (domain.ProviderChoice, error) {
	cli, ok := managedCLIByID(id)
	if !ok {
		return domain.ProviderChoice{}, domain.Invalid
	}
	if input == (domain.ProviderBinary{}) {
		return domain.ProviderChoice{}, nil
	}
	if !filepath.IsAbs(input.Path) {
		return domain.ProviderChoice{}, domain.Invalid
	}
	for _, candidate := range p.nativeCandidates(ctx, cli, p.choice(id)) {
		if candidate.Path != input.Path {
			continue
		}
		if candidate.Install != domain.InstallPresent || candidate.Version == "" || candidate.Version != input.Version {
			return domain.ProviderChoice{}, domain.Conflict
		}
		binding := candidate.binding
		if binding == nil {
			binding = inspectExecutable(id, candidate.Path)
			if binding == nil || binding.version() != candidate.Version {
				return domain.ProviderChoice{}, domain.Conflict
			}
			binding.contentSHA256 = binding.digest(ctx)
		}
		if binding.contentSHA256 == "" || !binding.matchesMetadata(ctx) || !binding.current() {
			return domain.ProviderChoice{}, domain.Conflict
		}
		checked := *binding
		if !verifyCLICompatibility(ctx, cli, &checked) {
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

func (p *Provider) nativeCandidates(ctx context.Context, cli nativeCLI, choice domain.ProviderChoice) []installationCandidate {
	paths := make([]string, 0, 2)
	for _, preferred := range []string{choice.Path, p.configuredPath(cli.id)} {
		if preferred != "" {
			if path, err := explicitPath(cli.id, preferred); err == nil {
				paths = append(paths, path)
			}
		}
	}
	paths = append(paths, proc.FindTools(cli.id)...)
	candidates := p.candidates(ctx, cli.id, paths, true, choice)
	for i := range candidates {
		if version := candidates[i].Version; version != "" && !supported(version, cli.minimum) {
			if cli.id == "pi" && versionPattern.MatchString(version) {
				binding := candidates[i].binding
				if binding == nil {
					binding = inspectExecutable(cli.id, candidates[i].Path)
				}
				if nativePiCandidate(binding) {
					continue
				}
			}
			candidates[i].Install = domain.InstallIncompatible
		}
	}
	return candidates
}

func (p *Provider) candidates(ctx context.Context, id string, paths []string, native bool, choice domain.ProviderChoice) []installationCandidate {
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
		if version == "" && native {
			if verified := p.executableBinding(id, real); verified != nil && verified.contentSHA256 != "" &&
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
