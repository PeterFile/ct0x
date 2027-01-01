package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"agentworkspace/internal/domain"
)

func (p *codexDriver) executeCLI(ctx context.Context, binary domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	source := hostDir("CODEX_HOME", ".codex")
	files := profilePaths(source, codexProfileLinks...)
	files = append(files, filepath.Join(source, "config.toml"), filepath.Join(req.CWD, "AGENTS.md"), filepath.Join(req.CWD, ".codex", "config.toml"))
	turn, err := p.acquire(ctx, binary, binding, req, event, false, files...)
	if err != nil {
		return r, err
	}
	defer func() {
		turn.finish(&r, &err)
		finishNativeReceipt(&r)
	}()
	var cmd *exec.Cmd
	if !turn.warm {
		cmd, err = p.prepareCodex(turn, req)
		if err != nil {
			return r, err
		}
	}
	ended := false
	turn.claim.interrupt = func(ctx context.Context) error {
		if ended || cancelRequested(turn.claim.cancel) {
			return nil
		}
		id := turn.identity
		state, err := inspectProcess(ctx, id)
		if err != nil || state == domain.ProcessAbsent {
			return err
		}
		if state != domain.ProcessMatching {
			return domain.PreconditionFailed
		}
		close(turn.claim.cancel)
		if compact {
			stop()
			return cancelProcess(ctx, id)
		}
		time.AfterFunc(2*time.Second, func() {
			p.runMu.Lock()
			defer p.runMu.Unlock()
			if p.managedRuns[id] == turn.claim && !ended {
				_ = cancelProcess(context.Background(), id)
				stop()
			}
		})
		return nil
	}
	if err = turn.open(cmd, scanWireFrames, &r); err != nil {
		return r, err
	}
	protocol := &turn.state
	protocol.w = turn.wire
	protocol.interrupt = turn.claim.cancel
	protocol.steering = newCodexSteering(binding, req, compact)
	p.runMu.Lock()
	turn.steering = protocol.steering
	p.runMu.Unlock()
	protocol.endTurn = func() {
		p.runMu.Lock()
		ended = true
		p.runMu.Unlock()
	}
	err = runCodex(protocol, req, &r, event, compact, turn.warm)
	if protocol.endTurn != nil {
		protocol.endTurn()
	}
	protocol.steering, protocol.interrupt, protocol.endTurn = nil, nil, nil
	return r, err
}

func newCodexProfile(root string, session domain.ID) (string, error) {
	if session != "" {
		sum := sha256.Sum256([]byte(session))
		dir := filepath.Join(root, fmt.Sprintf("codex-%x", sum[:16]))
		if err := os.Mkdir(dir, 0700); err == nil {
			return dir, nil
		} else if !os.IsExist(err) {
			return "", err
		}
	}
	return os.MkdirTemp(root, "codex-")
}

func (p *codexDriver) prepareCodex(turn *sessionTurn[codexProtocol], req domain.RunRequest) (*exec.Cmd, error) {
	binary, binding := turn.scope.binary, turn.scope.binding
	profile, err := newCodexProfile(p.runtimeDir, req.SessionID)
	if err != nil {
		return nil, err
	}
	turn.dir = profile
	cmd, err := codexCommand(binary.Path, profile, p.runtimeDir, req)
	if err != nil {
		return nil, err
	}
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
			return nil, wrapErr
		}
		turn.boundary = res
	}
	return cmd, nil
}

func (p *codexDriver) Close() error {
	return errors.Join(p.sessionPool.Close(), p.routes.close())
}
