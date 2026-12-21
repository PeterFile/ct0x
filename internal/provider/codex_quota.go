package provider

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

type codexQuotaWindow struct {
	UsedPercent        *float64
	WindowDurationMins int
	ResetsAt           *int64
}

type codexQuotaBucket struct {
	LimitID            string
	Primary, Secondary *codexQuotaWindow
	Credits            *struct {
		Unlimited bool
		Balance   *json.Number
	}
	PlanType string
}

func (p *Provider) CodexQuota(ctx context.Context, home string) (domain.AccountQuota, error) {
	unknown := domain.AccountQuota{Status: "unknown"}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return unknown, err
	}
	choice := p.choice("codex")
	binding, _ := p.observedExecutable("codex")
	path, err := p.executable("codex", choice)
	if err != nil || binding == nil || binding.selection.Path != path || !binding.current() ||
		(choice.Path != "" && (binding.contentSHA256 != choice.ContentSHA256 || binding.version() != choice.Version)) {
		return unknown, executableChanged
	}
	dir, err := os.MkdirTemp("", "agent-workspace-quota-")
	if err != nil {
		return unknown, domain.Unavailable
	}
	defer os.RemoveAll(dir)
	profile := filepath.Join(dir, "profile")
	if os.Mkdir(profile, 0700) != nil || os.WriteFile(filepath.Join(profile, "config.toml"), []byte(routeControlConfig), 0600) != nil {
		return unknown, domain.Unavailable
	}
	if home == "" {
		home = canonicalPath(hostDir("CODEX_HOME", ".codex"))
	} else if !filepath.IsAbs(home) || canonicalPath(home) != home {
		return unknown, domain.Invalid
	}
	auth := filepath.Join(home, "auth.json")
	identity, err := routeAuthIdentity(auth)
	if err == nil {
		if canonicalPath(auth) != auth || os.Symlink(auth, filepath.Join(profile, "auth.json")) != nil {
			return unknown, domain.Unavailable
		}
	} else if !os.IsNotExist(err) {
		return unknown, domain.Unavailable
	}
	cmd := exec.Command(path, "app-server", "--listen", "stdio://")
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "CODEX_HOME=" + profile, "TMPDIR=" + dir, "PATH=" + proc.UserPath()}
	w, err := startWire(ctx, cmd, binding.launchGate(nil))
	if err != nil {
		if ctx.Err() != nil {
			return unknown, ctx.Err()
		}
		return unknown, domain.Unavailable
	}
	defer w.close()
	q, err := readCodexQuota(&codexProtocol{w: w})
	if ctx.Err() != nil {
		w.killGroup()
		return unknown, ctx.Err()
	}
	if err != nil {
		return unknown, err
	}
	if p.choice("codex") != choice || !binding.current() {
		return unknown, executableChanged
	}
	if current, err := routeAuthIdentity(auth); current != identity || (err != nil && !os.IsNotExist(err)) {
		return unknown, domain.Unavailable
	}
	return q, nil
}

func readCodexQuota(c *codexProtocol) (domain.AccountQuota, error) {
	if err := c.initialize(); err != nil {
		return domain.AccountQuota{}, protocolError
	}
	data, err := c.call("account/read", map[string]bool{"refreshToken": false}, nil)
	var account struct {
		Account            *struct{ Type string }
		RequiresOpenaiAuth *bool
	}
	if err != nil || json.Unmarshal(data, &account) != nil {
		return domain.AccountQuota{}, protocolError
	}
	if account.Account == nil {
		if account.RequiresOpenaiAuth == nil {
			return domain.AccountQuota{}, protocolError
		}
		if *account.RequiresOpenaiAuth {
			return domain.AccountQuota{Status: "login"}, nil
		}
		return domain.AccountQuota{Status: "unsupported"}, nil
	}
	if account.Account.Type == "" {
		return domain.AccountQuota{}, protocolError
	}
	if account.Account.Type == "apiKey" {
		return domain.AccountQuota{Status: "unsupported"}, nil
	}
	reply, err := c.callResponse("account/rateLimits/read", nil, nil)
	if err != nil {
		return domain.AccountQuota{}, protocolError
	}
	if len(reply.Error) > 0 {
		var failure struct{ Code int }
		if json.Unmarshal(reply.Error, &failure) == nil && failure.Code == -32601 {
			return domain.AccountQuota{Status: "unsupported"}, nil
		}
		return domain.AccountQuota{}, domain.Unavailable
	}
	return parseCodexQuota(reply.Result)
}

func parseCodexQuota(data json.RawMessage) (domain.AccountQuota, error) {
	var response struct {
		OrdinaryUsageAllowed *bool
		RateLimits           codexQuotaBucket
		RateLimitsByLimitID  map[string]codexQuotaBucket
	}
	if json.Unmarshal(data, &response) != nil {
		return domain.AccountQuota{}, protocolError
	}
	main := response.RateLimits
	if main.LimitID != "" && main.LimitID != "codex" {
		if response.RateLimitsByLimitID == nil {
			response.RateLimitsByLimitID = make(map[string]codexQuotaBucket)
		}
		if _, found := response.RateLimitsByLimitID[main.LimitID]; !found {
			response.RateLimitsByLimitID[main.LimitID] = main
		}
		main = codexQuotaBucket{}
	}
	if bucket, ok := response.RateLimitsByLimitID["codex"]; ok {
		if bucket.Primary != nil || bucket.Secondary != nil {
			main.Primary, main.Secondary = bucket.Primary, bucket.Secondary
		}
		if bucket.Credits != nil {
			main.Credits = bucket.Credits
		}
		if bucket.PlanType != "" {
			main.PlanType = bucket.PlanType
		}
	}
	q := domain.AccountQuota{Status: "ok", OrdinaryUsageAllowed: response.OrdinaryUsageAllowed}
	if nativeID.MatchString(main.PlanType) {
		q.Plan = main.PlanType
	}
	if credits := main.Credits; credits != nil && !credits.Unlimited && credits.Balance != nil {
		amount, err := credits.Balance.Float64()
		if err == nil && amount >= 0 && !math.IsInf(amount, 0) && !math.IsNaN(amount) {
			q.Balance = &domain.QuotaBalance{Amount: amount, Unit: "credits"}
		}
	}
	q.Windows = main.windows("")
	for _, id := range slices.Sorted(maps.Keys(response.RateLimitsByLimitID)) {
		if id != "codex" && nativeID.MatchString(id) {
			q.Windows = append(q.Windows, response.RateLimitsByLimitID[id].windows(id+"/")...)
		}
	}
	if len(q.Windows) == 0 && q.Balance == nil && q.OrdinaryUsageAllowed == nil {
		return domain.AccountQuota{}, protocolError
	}
	return q, nil
}

func (b codexQuotaBucket) windows(prefix string) []domain.QuotaWindow {
	var windows []domain.QuotaWindow
	for i, w := range []*codexQuotaWindow{b.Primary, b.Secondary} {
		if w == nil || w.UsedPercent == nil || *w.UsedPercent < 0 || *w.UsedPercent > 100 || w.WindowDurationMins < 0 {
			continue
		}
		key := []string{"primary", "secondary"}[i]
		switch w.WindowDurationMins {
		case 300:
			key = "five_hour"
		case 10080:
			key = "seven_day"
		}
		window := domain.QuotaWindow{Key: prefix + key, Minutes: w.WindowDurationMins, UsedPercent: *w.UsedPercent}
		if w.ResetsAt != nil && *w.ResetsAt > 0 && *w.ResetsAt <= 253402300799 {
			reset := time.Unix(*w.ResetsAt, 0).UTC()
			window.ResetsAt = &reset
		}
		windows = append(windows, window)
	}
	return windows
}
