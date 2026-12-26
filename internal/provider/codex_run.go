package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

type codexRun struct {
	profile   string
	protocol  codexProtocol
	steering  *turnSteering
	identity  domain.ProcessIdentity
	claim     [32]byte
	cancelled bool
	retired   bool
}

func (p *codexDriver) executeCLI(ctx context.Context, binary domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	run := &codexRun{claim: sha256.Sum256([]byte(req.ClaimToken)), steering: newCodexSteering(binding, req, compact)}
	p.runMu.Lock()
	if p.closed {
		p.runMu.Unlock()
		return r, domain.Unavailable
	}
	if prior := p.codexRuns[req.SessionID]; prior != nil && (!prior.retired || !p.closeCodex(req.SessionID, prior)) {
		p.runMu.Unlock()
		return r, domain.Conflict
	}
	p.codexRuns[req.SessionID] = run
	p.runMu.Unlock()
	defer func() {
		p.runMu.Lock()
		if !p.closeCodex(req.SessionID, run) {
			if r.State == domain.RunNotStarted {
				r.WriteEvidence = domain.WriteInputNotSent
			}
			r.State = domain.RunUnknown
		}
		p.runMu.Unlock()
		switch r.State {
		case domain.RunUnknown:
			r.ContextWindow = nil
			r.Reason = "提供方未返回可核验的终态，需对账"
		case domain.RunNotStarted:
		default:
			now := time.Now().UTC()
			r.FinishedAt = &now
		}
	}()

	profile, err := os.MkdirTemp(p.runtimeDir, "codex-")
	if err != nil {
		return r, err
	}
	run.profile = profile
	cmd, err := codexCommand(binary.Path, profile, p.runtimeDir, req)
	if err != nil {
		return r, err
	}
	var gate *workerGate
	if req.Boundary != nil {
		source := req.AccountHome
		if source == "" {
			source = hostDir("CODEX_HOME", ".codex")
		}
		history := codexHistory(p.runtimeDir, req.SessionID)
		var files []executableFile
		if binding != nil {
			files = binding.files
		}
		rwRoots := []string{profile, history}
		if req.AccountID != "" && req.AccountHome != "" {
			rwRoots = append(rwRoots, req.AccountHome)
		}
		res, wrapErr := wrapBoundaryCommand(cmd, req.Boundary, boundaryLaunch{
			PolicyDir:       profile,
			ExecutableFiles: files,
			ReadOnlyRoots:   profileReadRoots(source, codexProfileLinks...),
			WritableRoots:   rwRoots,
		})
		if wrapErr != nil {
			return r, wrapErr
		}
		r.BoundaryEnforcement, r.BoundaryReason = res.Enforcement, res.Reason
		gate = res.gate
	}
	bind := binding.launchGate(event)
	if bind != nil {
		forward := bind
		bind = func(e domain.ProviderEvent) error {
			p.runMu.Lock()
			run.identity = *e.Process
			p.runMu.Unlock()
			return forward(e)
		}
	}
	w, err := startWorkerWire(ctx, cmd, bind, gate, scanWireFrames)
	if err != nil {
		if w != nil {
			r.State = domain.RunUnknown
		}
		if err == executableChanged {
			return r, err
		}
		return r, domain.Problem{Code: domain.Unavailable, Message: "无法启动提供方或确认其进程身份"}
	}
	run.protocol = codexProtocol{w: w, steering: run.steering}
	p.runMu.Lock()
	run.identity = w.identity
	p.runMu.Unlock()
	r.Process = w.identity
	err = runCodex(&run.protocol, req, &r, event, compact, false)
	return r, err
}

func (p *codexDriver) closeCodex(id domain.ID, run *codexRun) bool {
	if run.protocol.w != nil {
		run.protocol.w.close()
		run.protocol.w = nil
	}
	clean := run.identity.PGID == 0 || errors.Is(syscall.Kill(-run.identity.PGID, 0), syscall.ESRCH)
	run.retired = true
	if clean && run.profile != "" {
		_ = os.RemoveAll(run.profile)
	}
	if clean && p.codexRuns[id] == run {
		delete(p.codexRuns, id)
	}
	return clean
}

func (p *codexDriver) Cancel(ctx context.Context, id domain.ProcessIdentity, claimToken string) error {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	for _, run := range p.codexRuns {
		if run.identity != id || id.PID <= 1 {
			continue
		}
		if run.retired || run.claim != sha256.Sum256([]byte(claimToken)) {
			return domain.PreconditionFailed
		}
		run.cancelled = true
		return cancelProcess(ctx, id)
	}
	return confirmProcessAbsent(ctx, id)
}

func (p *codexDriver) Close() error {
	p.runMu.Lock()
	p.closed = true
	var err error
	for id, run := range p.codexRuns {
		if run.retired && !p.closeCodex(id, run) {
			err = protocolError
		}
	}
	p.runMu.Unlock()
	return errors.Join(err, p.routes.close())
}
