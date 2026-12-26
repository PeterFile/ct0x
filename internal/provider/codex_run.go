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
	steering  *turnSteering
	identity  domain.ProcessIdentity
	claim     [32]byte
	interrupt chan struct{}
	stop      context.CancelFunc
	retired   bool
}

func (p *codexDriver) executeCLI(ctx context.Context, binary domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	run := &codexRun{claim: sha256.Sum256([]byte(req.ClaimToken)), steering: newCodexSteering(binding, req, compact), stop: stop}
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
	p.runMu.Lock()
	run.identity = w.identity
	if !compact {
		run.interrupt = make(chan struct{})
	}
	p.runMu.Unlock()
	protocol := codexProtocol{w: w, steering: run.steering, interrupt: run.interrupt}
	protocol.endTurn = func() {
		p.runMu.Lock()
		run.stop = nil
		p.runMu.Unlock()
	}
	defer func() {
		if protocol.endTurn != nil {
			protocol.endTurn()
		}
		if !w.close() && r.State == domain.RunAborted {
			r.State = domain.RunUnknown
		}
	}()
	r.Process = w.identity
	err = runCodex(&protocol, req, &r, event, compact, false)
	return r, err
}

func (p *codexDriver) closeCodex(id domain.ID, run *codexRun) bool {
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
	if err := ctx.Err(); err != nil {
		return err
	}
	p.runMu.Lock()
	defer p.runMu.Unlock()
	for session, run := range p.codexRuns {
		if run.identity != id || id.PID <= 1 {
			continue
		}
		if run.retired || run.claim != sha256.Sum256([]byte(claimToken)) {
			return domain.PreconditionFailed
		}
		if run.stop == nil || cancelRequested(run.interrupt) {
			return nil
		}
		if run.interrupt == nil {
			run.stop()
			return cancelProcess(ctx, id)
		}
		state, err := inspectProcess(ctx, id)
		if err != nil || state == domain.ProcessAbsent {
			return err
		}
		if state != domain.ProcessMatching {
			return domain.PreconditionFailed
		}
		close(run.interrupt)
		time.AfterFunc(2*time.Second, func() {
			p.runMu.Lock()
			defer p.runMu.Unlock()
			if p.codexRuns[session] == run && run.stop != nil {
				_ = cancelProcess(context.Background(), id)
				run.stop()
			}
		})
		return nil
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
