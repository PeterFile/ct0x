package provider

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

func hasNamedAccount(req domain.RunRequest) bool {
	return req.AccountID != "" || req.AccountHome != "" || req.AccountRevision != 0
}

func namedEnvironment(home string) []string {
	return []string{"HOME=" + home, "PATH=" + proc.UserPath(), "LC_ALL=C"}
}

func namedClaudeEnvironment(home string) []string {
	return append(namedEnvironment(home), "CLAUDE_CONFIG_DIR="+home, "DO_NOT_TRACK=1")
}

func (p *Provider) validAccountRequest(ctx context.Context, req domain.RunRequest) bool {
	if req.AccountID == "" || req.AccountRevision <= 0 || filepath.Base(req.AccountHome) != string(req.AccountID) || !nativeID.MatchString(string(req.AccountID)) {
		return false
	}
	return p.AccountAuthPresent(ctx, req.ProviderID, req.AccountHome)
}

func (r *Registry) AccountAuthPresent(ctx context.Context, providerID, home string) bool {
	if _, registered := r.selected[providerID]; registered {
		return false
	}
	p, ok := r.base.(*Provider)
	return ok && p.AccountAuthPresent(ctx, providerID, home)
}

func (p *Provider) AccountAuthPresent(ctx context.Context, providerID, home string) bool {
	if !filepath.IsAbs(home) {
		return false
	}
	canonical, err := filepath.EvalSymlinks(home)
	if err != nil || canonical != home {
		return false
	}
	info, err := os.Lstat(home)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return false
	}
	var name string
	switch providerID {
	case "codex", "pi":
		name = "auth.json"
	case "claude":
		name = ".credentials.json"
	default:
		return false
	}
	auth, err := os.Lstat(filepath.Join(home, name))
	if providerID == "claude" && runtime.GOOS == "darwin" && os.IsNotExist(err) {
		binding, _ := p.observedExecutable(providerID)
		if binding == nil || !binding.current() || !binding.selection.Bound() {
			return false
		}
		dir, err := os.MkdirTemp("", "agent-workspace-auth-")
		if err != nil {
			return false
		}
		defer os.RemoveAll(dir)
		ctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		env := append(namedClaudeEnvironment(home), "TMPDIR="+dir)
		state := probeClaudeAuthStatus(ctx, dir, dir, home, home, dir, claudeHostConfig{allowKeychain: true}, binding, env)
		return state == domain.AccountLoggedIn && binding.current()
	}
	if err != nil || !auth.Mode().IsRegular() || auth.Size() == 0 {
		return false
	}
	stat := auth.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		return false
	}
	raw, ok := readSmallRegularFile(filepath.Join(home, name), 4<<20)
	var entries map[string]json.RawMessage
	return ok && json.Unmarshal(raw, &entries) == nil && len(entries) > 0
}

func codexLoginState(c *codexProtocol) domain.AccountState {
	data, err := c.call("account/read", map[string]bool{"refreshToken": false}, nil)
	var acct struct {
		Account            *struct{ Type string }
		RequiresOpenaiAuth *bool
	}
	if err != nil || json.Unmarshal(data, &acct) != nil || acct.RequiresOpenaiAuth == nil {
		return domain.AccountUnknown
	}
	if acct.Account != nil && acct.Account.Type != "" {
		return domain.AccountLoggedIn
	}
	if !*acct.RequiresOpenaiAuth {
		return domain.AccountNotRequired
	}
	return domain.AccountLoggedOut
}

func namedPiProbeEnvironment(source, dir string) []string {
	return append(namedEnvironment(dir), "PI_CODING_AGENT_DIR="+source, "PI_OFFLINE=1", "TMPDIR="+dir)
}

func (b *executableBinding) namedPiBinding(ctx context.Context, req domain.RunRequest) (*executableBinding, error) {
	source := req.AccountHome
	profile := piProfileRevision(source)
	catalog, err := readPiCatalog(source)
	if err != nil {
		return nil, err
	}
	configured, _ := piProbeStartupModel(source)
	scoped := *b
	scoped.piAccount = piAccountBinding{named: true, source: source, profile: profile, config: catalog.file, defaultModel: configured}
	scoped.piModels = catalog.candidates(configured)
	model := configured
	if !configured.Valid() || req.Model != "" && !configured.MatchesReference(req.Model, scoped.piModels) {
		model = scoped.qualifiedPiModel(req.Model)
		if !model.Valid() {
			model, err = scoped.resolvePiModelReference(ctx, req.Model)
			if err != nil || !model.Valid() || req.Model != "" && !model.MatchesReference(req.Model, scoped.piModels) {
				return nil, piModelMismatch
			}
		}
	}
	selected, err := catalog.resolve(model)
	if err != nil {
		return nil, err
	}
	scoped.piAccount.model = model
	scoped.piAccount.api, scoped.piAccount.baseURL = selected.API, selected.BaseURL
	if err := scoped.checkPiModelAccount(ctx, model); err != nil {
		return nil, err
	}
	scoped.accountReady = true
	return &scoped, nil
}
