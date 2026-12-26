package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
)

type piSteering struct {
	*turnSteering
	runtimeDir       string
	pending          *steerCall
	queued, consumed bool
	ended, uncertain bool
}

func (p *piDriver) piSteerRun(id domain.ID, claim string) *turnSteering {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	run := p.piRuns[id]
	if p.closed || run == nil || run.retired || run.cancelled || run.idle != nil || run.claim != sha256.Sum256([]byte(claim)) {
		return nil
	}
	return run.steering
}

func (p *piDriver) ActiveSteerTarget(id domain.ID, claim string) (domain.SteerTarget, bool) {
	return p.piSteerRun(id, claim).active()
}

func (p *piDriver) Steer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	return p.piSteerRun(req.SessionID, req.ClaimToken).submit(ctx, req, false)
}

func piSteerProof(req domain.SteerRequest, outcome domain.SteerOutcome) string {
	data, _ := json.Marshal(req)
	return filepath.Join("pi-steers", fmt.Sprintf("%x.%s", sha256.Sum256(data), outcome))
}

func (p *piDriver) ReconcileSteer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	if ctx.Err() != nil {
		return domain.SteerReceipt{Outcome: domain.SteerUnknown}
	}
	return storedPiSteer(p.runtimeDir, req)
}

func storedPiSteer(dir string, req domain.SteerRequest) domain.SteerReceipt {
	unknown := domain.SteerReceipt{Outcome: domain.SteerUnknown}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return unknown
	}
	defer root.Close()
	result := unknown
	for _, outcome := range []domain.SteerOutcome{domain.SteerAccepted, domain.SteerRejected} {
		proof, err := root.Lstat(piSteerProof(req, outcome))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !proof.Mode().IsRegular() || proof.Size() != 0 || result.Outcome != domain.SteerUnknown {
			return unknown
		}
		result = domain.SteerReceipt{Outcome: outcome, NativeTurnID: req.Target.NativeTurnID}
	}
	return result
}

func (s *piSteering) next(w *wire, ready <-chan struct{}) (json.RawMessage, error) {
	for s != nil && s.target.Load() != nil && s.pending == nil && len(w.incoming) == 0 {
		select {
		case <-w.ctx.Done():
			return nil, w.ctx.Err()
		case <-ready:
			return nil, errAdapterCancelRequested
		case raw, ok := <-w.incoming:
			if !ok {
				return nil, io.ErrUnexpectedEOF
			}
			return raw, nil
		case call := <-s.requests:
			req := call.request
			if call.ctx.Err() != nil || w.ctx.Err() != nil {
				call.receipt <- domain.SteerReceipt{Outcome: domain.SteerRejected}
				continue
			}
			if prior := storedPiSteer(s.runtimeDir, req); prior.Outcome != domain.SteerUnknown {
				call.receipt <- prior
				continue
			}
			s.pending = &call
			if err := w.send(map[string]any{"id": "steer-" + string(req.MessageID), "type": "steer", "message": req.Text}); err != nil {
				return nil, err
			}
		}
	}
	return w.next(ready)
}

func (s *piSteering) response(frame piFrame) {
	if s.pending == nil || frame.ID != "steer-"+string(s.pending.request.MessageID) {
		return
	}
	if frame.Success != nil && !*frame.Success && !s.consumed && !s.queued {
		s.resolve(domain.SteerRejected)
		return
	}
	var data struct{ Disposition string }
	if frame.Success == nil || !*frame.Success || json.Unmarshal(frame.Data, &data) != nil || data.Disposition != "queued" {
		s.end()
		return
	}
	s.queued = true
	if s.consumed {
		s.resolve(domain.SteerAccepted)
	}
}

func (s *piSteering) userMessage(session, prompt string, content json.RawMessage) {
	if s.ended {
		return
	}
	if s.target.Load() == nil {
		s.target.Store(&domain.SteerTarget{NativeSessionID: session, NativeTurnID: prompt, Selection: s.selection})
		return
	}
	if s.pending == nil {
		return
	}
	var text string
	if json.Unmarshal(content, &text) != nil {
		var parts []struct{ Type, Text string }
		if json.Unmarshal(content, &parts) != nil || len(parts) != 1 || parts[0].Type != "text" {
			return
		}
		text = parts[0].Text
	}
	if text == s.pending.request.Text {
		s.consumed = true
		if s.queued {
			s.resolve(domain.SteerAccepted)
		}
	}
}

func (s *piSteering) resolve(outcome domain.SteerOutcome) {
	req := s.pending.request
	receipt := s.pending.receipt
	s.pending, s.queued, s.consumed = nil, false, false
	if !s.record(req, outcome) {
		s.end()
	}
	receipt <- domain.SteerReceipt{Outcome: outcome, NativeTurnID: req.Target.NativeTurnID}
}

func (s *piSteering) record(req domain.SteerRequest, outcome domain.SteerOutcome) bool {
	root, err := os.OpenRoot(s.runtimeDir)
	if err != nil {
		return false
	}
	defer root.Close()
	if err := root.Mkdir("pi-steers", 0700); err != nil && !os.IsExist(err) {
		return false
	}
	file, err := root.OpenFile(piSteerProof(req, outcome), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	return err == nil && file.Close() == nil
}

func (s *piSteering) end() {
	if s.ended {
		return
	}
	s.ended = true
	s.target.Store(nil)
	close(s.stopped)
	if s.pending != nil {
		s.pending.receipt <- domain.SteerReceipt{Outcome: domain.SteerUnknown}
		s.pending = nil
		s.uncertain = true
	}
}
