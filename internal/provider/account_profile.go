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

func (p *codexDriver) AccountAuthPresent(ctx context.Context, home string) bool {
	return accountAuthPresent(home, p.spec.AccountSpec.CredentialFile, nil)
}

func (p *piDriver) AccountAuthPresent(ctx context.Context, home string) bool {
	return accountAuthPresent(home, p.spec.AccountSpec.CredentialFile, nil)
}

func (p *claudeDriver) AccountAuthPresent(ctx context.Context, home string) bool {
	return accountAuthPresent(home, p.spec.AccountSpec.CredentialFile, func() bool {
		if runtime.GOOS != "darwin" || !p.spec.AccountSpec.SystemCredentials {
			return false
		}
		binding, _ := p.observedExecutable()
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
	})
}

func accountCredential(home, name string) (string, error) {
	if !filepath.IsAbs(home) || !localDriverPath(name) || filepath.Base(name) != name {
		return "", domain.Invalid
	}
	canonical, err := filepath.EvalSymlinks(home)
	if err != nil || canonical != home {
		return "", domain.Invalid
	}
	info, err := os.Lstat(home)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", domain.Invalid
	}
	file := filepath.Join(home, name)
	auth, err := os.Lstat(file)
	if err != nil {
		return "", err
	}
	stat := auth.Sys().(*syscall.Stat_t)
	if !auth.Mode().IsRegular() || auth.Size() == 0 || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		return "", domain.Invalid
	}
	return file, nil
}

func accountAuthPresent(home, name string, systemCredentials func() bool) bool {
	file, err := accountCredential(home, name)
	if os.IsNotExist(err) && systemCredentials != nil {
		return systemCredentials()
	}
	if err != nil {
		return false
	}
	raw, ok := readSmallRegularFile(file, 4<<20)
	var entries map[string]json.RawMessage
	return ok && json.Unmarshal(raw, &entries) == nil && len(entries) > 0
}

func codexLoginState(c *codexProtocol) domain.AccountState {
	state, _ := codexLoginEvidence(c)
	return state
}

func codexLoginEvidence(c *codexProtocol) (domain.AccountState, bool) {
	data, err := c.call("account/read", map[string]bool{"refreshToken": false}, nil)
	var acct struct {
		Account            *struct{ Type string }
		RequiresOpenaiAuth *bool
	}
	if err != nil || json.Unmarshal(data, &acct) != nil || acct.RequiresOpenaiAuth == nil {
		return domain.AccountUnknown, false
	}
	if acct.Account != nil && acct.Account.Type != "" {
		return domain.AccountLoggedIn, *acct.RequiresOpenaiAuth && acct.Account.Type == "chatgpt"
	}
	if !*acct.RequiresOpenaiAuth {
		return domain.AccountNotRequired, false
	}
	return domain.AccountLoggedOut, false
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
	pi := &piBinding{
		account: piAccountBinding{named: true, source: source, profile: profile, config: catalog.file, defaultModel: configured},
		models:  catalog.candidates(configured),
		assets:  b.pi().assets,
	}
	scoped.driver = pi
	model := configured
	if !configured.Valid() || req.Model != "" && !configured.MatchesReference(req.Model, pi.models) {
		model = pi.qualifiedModel(req.Model)
		if !model.Valid() {
			model, err = scoped.resolvePiModelReference(ctx, req.Model)
			if err != nil || !model.Valid() || req.Model != "" && !model.MatchesReference(req.Model, pi.models) {
				return nil, piModelMismatch
			}
		}
	}
	selected, err := catalog.resolve(model)
	if err != nil {
		return nil, err
	}
	pi.account.model = model
	pi.account.api, pi.account.baseURL = selected.API, selected.BaseURL
	if err := scoped.checkPiModelAccount(ctx, model); err != nil {
		return nil, err
	}
	scoped.accountReady = true
	return &scoped, nil
}
