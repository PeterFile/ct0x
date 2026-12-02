package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

const codexIdleLimit = 8
const codexIdleTime = 2 * time.Minute

type codexScope struct {
	path, cwd, model, effort, instructions, cacheKey, mcpURL string
	trust                                                    domain.TrustLevel
}

type codexRun struct {
	protocol  codexProtocol
	dir       string
	identity  domain.ProcessIdentity
	scope     codexScope
	claim     [32]byte
	cancelled bool
	retired   bool
	idle      *time.Timer
	expires   time.Time
}

func (p *Provider) executeCodex(ctx context.Context, path string, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	scope := codexScope{path, req.CWD, req.Model, req.ThinkingLevel, req.SystemPrompt, req.PromptCacheKey, req.MCPURL, req.Trust}
	claim := sha256.Sum256([]byte(req.ClaimToken))
	reusable := !compact && req.ClaimToken != "" && req.MCPToken == req.ClaimToken && req.MCPURL != ""
	p.codexMu.Lock()
	if p.closed {
		p.codexMu.Unlock()
		return r, domain.Unavailable
	}
	run := p.codexRuns[req.SessionID]
	warm := false
	if run != nil && run.retired {
		if !p.closeCodex(req.SessionID, run) {
			p.codexMu.Unlock()
			return domain.ExecutionReceipt{State: domain.RunUnknown, Process: run.identity, Reason: "提供方进程组退出未获证实，需对账"}, protocolError
		}
		run = nil
	}
	if run != nil {
		if run.idle == nil || (req.ClaimToken != "" && run.claim == claim) {
			p.codexMu.Unlock()
			return r, domain.Conflict
		}
		warm = reusable && run.scope == scope && run.protocol.thread == req.NativeSessionID && run.claim != claim
		run.idle.Stop()
		run.idle = nil
		if !warm {
			if !p.closeCodex(req.SessionID, run) {
				p.codexMu.Unlock()
				return domain.ExecutionReceipt{State: domain.RunUnknown, Process: run.identity, Reason: "提供方进程组退出未获证实，需对账"}, protocolError
			}
			run = nil
		}
	}
	if run == nil {
		run = &codexRun{scope: scope}
		p.codexRuns[req.SessionID] = run
	}
	run.claim = claim
	p.codexMu.Unlock()

	defer func() {
		p.codexMu.Lock()
		defer p.codexMu.Unlock()
		if reusable && r.State == domain.RunSucceeded && err == nil && !run.cancelled && !p.closed {
			if e := os.Remove(filepath.Join(run.dir, "config.toml")); e == nil {
				p.keepCodex(req.SessionID, run)
			} else if !p.closeCodex(req.SessionID, run) {
				r.State = domain.RunUnknown
			}
		} else if !p.closeCodex(req.SessionID, run) {
			r.State = domain.RunUnknown
		}
		switch r.State {
		case domain.RunUnknown:
			r.Reason = "提供方未返回可核验的终态，需对账"
		case domain.RunNotStarted:
		default:
			now := time.Now().UTC()
			r.FinishedAt = &now
		}
	}()

	for {
		if e := ctx.Err(); e != nil {
			return r, e
		}
		if warm {
			if e := codexConfig(run.dir, req); e != nil {
				return r, e
			}
			run.protocol.w.ctx = ctx
		} else {
			dir, e := os.MkdirTemp(p.runtimeDir, "codex-")
			if e != nil {
				return r, e
			}
			run.dir = dir
			cmd, e := codexCommand(path, dir, req)
			if e != nil {
				return r, e
			}
			cmd.Dir = req.CWD
			w, e := startWire(ctx, cmd, event)
			if e != nil {
				if w != nil {
					r.State = domain.RunUnknown
				}
				return r, domain.Problem{Code: domain.Unavailable, Message: "无法启动提供方或确认其进程身份"}
			}
			run.protocol = codexProtocol{w: w}
			p.codexMu.Lock()
			run.identity = w.identity
			p.codexMu.Unlock()
		}

		r.Process = run.identity
		if warm && event != nil {
			identity := run.identity
			if e := event(domain.ProviderEvent{Process: &identity}); e != nil {
				return r, e
			}
		}
		err = runCodex(&run.protocol, req, &r, event, compact, warm)
		if !warm || err == nil || r.State != domain.RunNotStarted {
			return r, err
		}
		p.codexMu.Lock()
		if run.cancelled || ctx.Err() != nil || p.closed || !p.closeCodex(req.SessionID, run) {
			p.codexMu.Unlock()
			return r, err
		}
		run = &codexRun{scope: scope, claim: claim}
		p.codexRuns[req.SessionID] = run
		p.codexMu.Unlock()
		warm = false
	}
}

func (p *Provider) keepCodex(id domain.ID, run *codexRun) {
	run.expires = time.Now().Add(codexIdleTime)
	run.idle = time.AfterFunc(codexIdleTime, func() {
		p.codexMu.Lock()
		defer p.codexMu.Unlock()
		if p.codexRuns[id] == run && run.idle != nil && !time.Now().Before(run.expires) {
			p.closeCodex(id, run)
		}
	})
	idle := 0
	var oldestID domain.ID
	var oldest *codexRun
	for key, candidate := range p.codexRuns {
		if candidate.idle == nil {
			continue
		}
		idle++
		if oldest == nil || candidate.expires.Before(oldest.expires) || (candidate.expires.Equal(oldest.expires) && key < oldestID) {
			oldestID, oldest = key, candidate
		}
	}
	if idle > codexIdleLimit {
		p.closeCodex(oldestID, oldest)
	}
}

func (p *Provider) closeCodex(id domain.ID, run *codexRun) bool {
	if run.idle != nil {
		run.idle.Stop()
		run.idle = nil
	}
	if run.protocol.w != nil {
		run.protocol.w.close()
		run.protocol.w = nil
	}
	clean := run.identity.PGID == 0 || errors.Is(syscall.Kill(-run.identity.PGID, 0), syscall.ESRCH)
	if run.dir != "" {
		link := filepath.Join(codexHome(run.dir, id), "config.toml")
		if target, err := os.Readlink(link); err == nil && target == filepath.Join(run.dir, "config.toml") {
			_ = os.Remove(link)
		}
		_ = os.Remove(filepath.Join(run.dir, "config.toml"))
	}
	run.retired = true
	if clean && p.codexRuns[id] == run {
		delete(p.codexRuns, id)
	}
	return clean
}

func (p *Provider) Close() error {
	p.codexMu.Lock()
	defer p.codexMu.Unlock()
	p.closed = true
	var err error
	for id, run := range p.codexRuns {
		if (run.idle != nil || run.retired) && !p.closeCodex(id, run) {
			err = protocolError
		}
	}
	return err
}
