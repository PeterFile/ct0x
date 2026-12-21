package provider

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

type claudeQuotaWindow struct {
	Used  *float64   `json:"utilization"`
	Reset *time.Time `json:"resets_at"`
}

type claudeQuotaReport struct {
	Plan      string `json:"subscription_type"`
	Available *bool  `json:"rate_limits_available"`
	Limits    *struct {
		Short claudeQuotaWindow `json:"five_hour"`
		Week  claudeQuotaWindow `json:"seven_day"`
		Extra *struct {
			Enabled     bool     `json:"is_enabled"`
			Limit       *float64 `json:"monthly_limit"`
			Used        *float64 `json:"used_credits"`
			UsedPercent *float64 `json:"utilization"`
			Currency    string   `json:"currency"`
		} `json:"extra_usage"`
	} `json:"rate_limits"`
}

func (r claudeQuotaReport) quota(tokenSource string) domain.AccountQuota {
	q := domain.AccountQuota{Status: "unknown"}
	switch r.Plan {
	case "free", "pro", "max", "ultra", "team", "enterprise":
		q.Plan = r.Plan
	}
	if r.Available == nil {
		return q
	}
	if !*r.Available {
		q.Status = "unsupported"
		if tokenSource == "none" && r.Plan == "" {
			q.Status = "login"
		}
		return q
	}
	if r.Limits == nil {
		return q
	}
	add := func(key string, minutes int, w claudeQuotaWindow) {
		if w.Used == nil || *w.Used < 0 || *w.Used > 100 {
			return
		}
		q.Windows = append(q.Windows, domain.QuotaWindow{Key: key, Minutes: minutes, UsedPercent: *w.Used, ResetsAt: w.Reset})
	}
	add("five_hour", 300, r.Limits.Short)
	add("seven_day", 10080, r.Limits.Week)
	if extra := r.Limits.Extra; extra != nil && extra.Enabled {
		x := &domain.QuotaExtraUsage{}
		if extra.UsedPercent != nil && *extra.UsedPercent >= 0 && *extra.UsedPercent <= 100 {
			x.UsedPercent = extra.UsedPercent
		}
		if strings.EqualFold(extra.Currency, "USD") {
			x.Unit = "USD"
			if extra.Used != nil && *extra.Used >= 0 {
				x.Used = new(*extra.Used / 100)
			}
			if extra.Limit != nil && *extra.Limit >= 0 {
				x.Limit = new(*extra.Limit / 100)
			}
		}
		if x.UsedPercent != nil || x.Used != nil || x.Limit != nil {
			q.ExtraUsage = x
		}
	}
	if len(q.Windows) != 0 || q.ExtraUsage != nil {
		q.Status = "ok"
	}
	return q
}

func (p *Provider) ClaudeQuota(ctx context.Context, home string) (domain.AccountQuota, error) {
	unknown := domain.AccountQuota{Status: "unknown"}
	if err := ctx.Err(); err != nil {
		return unknown, err
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	binding, _ := p.observedExecutable("claude")
	choice := p.choice("claude")
	if binding == nil || !binding.selection.Bound() || !binding.current() ||
		choice.Path != "" && (choice.Path != binding.selection.Path || choice.ContentSHA256 != binding.contentSHA256 || choice.Version != binding.version()) {
		return unknown, executableChanged
	}
	var env []string
	if home != "" {
		if !p.AccountAuthPresent(ctx, "claude", home) {
			if ctx.Err() != nil {
				return unknown, ctx.Err()
			}
			return domain.AccountQuota{Status: "login"}, nil
		}
		env = namedClaudeEnvironment(home)
	} else {
		cfg := inspectClaudeHostConfig()
		if !cfg.defaultFirstParty() || cfg.settingsHasAuth || os.Getenv("ANTHROPIC_API_KEY") != "" || os.Getenv("ANTHROPIC_AUTH_TOKEN") != "" || os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" {
			return domain.AccountQuota{Status: "unsupported"}, nil
		}
		host, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(host) {
			return unknown, domain.Unavailable
		}
		env = []string{"PATH=" + proc.UserPath(), "HOME=" + host, "DO_NOT_TRACK=1", "LC_ALL=C"}
		if os.Getenv("CLAUDE_CONFIG_DIR") != "" {
			env = append(env, "CLAUDE_CONFIG_DIR="+cfg.configDir)
		}
	}
	dir, err := os.MkdirTemp("", "aw-claude-quota-")
	if err != nil {
		return unknown, domain.Unavailable
	}
	defer os.RemoveAll(dir)
	cmd := exec.Command(binding.selection.Path, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--setting-sources", "", "--strict-mcp-config", "--no-session-persistence", "--tools", "")
	cmd.Dir = dir
	cmd.Env = append(env, "TMPDIR="+dir, "CLAUDE_CODE_TMPDIR="+dir, "ANTHROPIC_BASE_URL="+claudeDefaultBaseURL, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	w, err := startWire(ctx, cmd, binding.launchGate(nil))
	if err != nil {
		return unknown, domain.Unavailable
	}
	c := claudeConnection{w: w, cancel: ctx.Done()}
	q, err := c.readQuota()
	clean := w.close()
	if ctx.Err() != nil {
		return unknown, ctx.Err()
	}
	if err != nil || !clean || !binding.current() || p.choice("claude") != choice {
		return unknown, domain.Unavailable
	}
	return q, nil
}

func (c *claudeConnection) readQuota() (domain.AccountQuota, error) {
	info, err := c.initialize()
	if err != nil {
		return domain.AccountQuota{}, err
	}
	req := map[string]any{"type": "control_request", "request_id": "usage", "request": map[string]any{"subtype": "get_usage", "skip_behaviors": true}}
	if err := c.w.send(req); err != nil {
		return domain.AccountQuota{}, err
	}
	for {
		var frame struct {
			Type     string `json:"type"`
			Response struct {
				Subtype   string            `json:"subtype"`
				RequestID string            `json:"request_id"`
				Response  claudeQuotaReport `json:"response"`
			} `json:"response"`
		}
		if err := c.w.read(&frame); err != nil {
			return domain.AccountQuota{}, err
		}
		if frame.Type != "control_response" || frame.Response.RequestID != "usage" {
			continue
		}
		if frame.Response.Subtype != "success" {
			return domain.AccountQuota{Status: "unsupported"}, nil
		}
		return frame.Response.Response.quota(info.TokenSource), nil
	}
}
