package provider

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

const nativeIdleLimit = 8
const sessionIdleTime = 5 * time.Minute

type nativeScope struct {
	binary                                             domain.ProviderSelection
	binding                                            *executableBinding
	cwd, model, effort, instructions, cacheKey, mcpURL string
	networkMode                                        domain.NetworkMode
	trust                                              domain.TrustLevel
	boundaryKey, generation                            string
	config                                             [32]byte
	device, inode                                      uint64
}

func profilePaths(root string, names ...string) []string {
	if root == "" {
		return nil
	}
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = filepath.Join(root, name)
	}
	return paths
}

func sessionScope(binary domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, files []string) (nativeScope, bool) {
	scope := nativeScope{binary: binary, binding: binding, cwd: req.CWD, model: req.Model, effort: req.ThinkingLevel,
		instructions: req.SystemPrompt, cacheKey: req.PromptCacheKey, mcpURL: req.MCPURL, networkMode: req.NetworkMode,
		trust: req.Trust, boundaryKey: req.Boundary.Fingerprint(), generation: req.ContextGeneration}
	cwd, err := executableStat(req.CWD)
	if err != nil {
		return scope, false
	}
	scope.device, scope.inode = cwd.device, cwd.inode
	h := sha256.New()
	h.Write([]byte(strings.Join(os.Environ(), "\x00")))
	for _, path := range files {
		if path == "" {
			continue
		}
		f, err := executableStat(path)
		if err != nil && !os.IsNotExist(err) {
			return scope, false
		}
		h.Write([]byte("\x00" + path + "\x00" + f.fingerprint()))
	}
	copy(scope.config[:], h.Sum(nil))
	return scope, true
}

type sessionPool[T any] struct {
	managedProcesses
	sessions map[domain.ID]*sessionWorker[T]
}

type sessionWorker[T any] struct {
	scope           nativeScope
	questions       bool
	dir, bindingDir string
	boundary        boundaryResult
	wire            *wire
	pending         sessionGroup
	state           T
	identity        domain.ProcessIdentity
	native          string
	lastClaim       [32]byte
	active          *sessionTurn[T]
	idle            *time.Timer
	expires         time.Time
	retiring        bool
}

type sessionTurn[T any] struct {
	*sessionWorker[T]
	pool           *sessionPool[T]
	id             domain.ID
	ctx            context.Context
	event          func(domain.ProviderEvent) error
	parked         bool
	claim          *processClaim
	steering       *turnSteering
	warm, reusable bool
}

func newSessionPool[T any]() sessionPool[T] {
	return sessionPool[T]{managedProcesses: newManagedProcesses(), sessions: make(map[domain.ID]*sessionWorker[T])}
}

func (p *sessionPool[T]) acquire(ctx context.Context, binary domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, rebind bool, files ...string) (*sessionTurn[T], error) {
	scope, ok := sessionScope(binary, binding, req, files)
	reusable := ok && binding != nil && binary.Bound() && !hasNamedAccount(req) && !req.SingleUse && req.Prompt != "" && req.ClaimToken != "" && event != nil && req.TaskArtifacts == nil
	if req.MCPURL != "" || req.MCPToken != "" {
		reusable = reusable && rebind && req.MCPURL != "" && req.MCPToken == req.ClaimToken
	} else {
		reusable = reusable && req.Trust == domain.TrustedLocal && req.Boundary != nil && req.Boundary.ProjectWorkDir == req.CWD &&
			len(req.Boundary.WorktreeMarkers) == 0 && len(req.Boundary.WritableRoots) == 0 && len(req.Boundary.ReadOnlyRoots) == 0
	}
	t := &sessionTurn[T]{pool: p, id: req.SessionID, ctx: ctx, event: event, claim: newProcessClaim(req.ClaimToken), reusable: reusable}
	p.runMu.Lock()
	w := p.sessions[t.id]
	if p.closed {
		p.runMu.Unlock()
		return nil, domain.Unavailable
	}
	if w == nil {
		w = &sessionWorker[T]{}
		p.sessions[t.id] = w
	} else if w.active != nil || w.retiring || w.idle != nil && w.lastClaim == t.claim.claim {
		p.runMu.Unlock()
		return nil, domain.Conflict
	}
	t.sessionWorker = w
	w.active = t
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
		t.warm = reusable && time.Now().Before(w.expires) && w.scope == scope && w.questions == (req.OpenQuestion != nil) && w.native == req.NativeSessionID
	}
	p.runMu.Unlock()
	if t.warm && w.scope.mcpURL == "" {
		t.parked = w.wire.parked()
		t.warm = t.parked
		select {
		case <-w.wire.incoming:
			t.warm = false
		default:
		}
	}
	if !t.warm && w.identity.PID != 0 {
		t.parked = false
		if !t.dispose() {
			p.release(t, false)
			return nil, protocolError
		}
	}
	w.scope, w.questions = scope, req.OpenQuestion != nil
	return t, nil
}

func (t *sessionTurn[T]) open(cmd *exec.Cmd, scan func(*wire) error, r *domain.ExecutionReceipt) error {
	r.BoundaryEnforcement, r.BoundaryReason = t.boundary.Enforcement, t.boundary.Reason
	bind := t.scope.binding.launchGate(func(e domain.ProviderEvent) error {
		t.pool.runMu.Lock()
		t.identity = *e.Process
		t.pool.runMu.Unlock()
		return t.pool.bindProcess(t.identity, t.claim, t.scope.binary, t.event, r)
	})
	if t.warm {
		if err := bind(domain.ProviderEvent{Process: &t.identity}); err != nil {
			return err
		}
		if err := t.ctx.Err(); err != nil {
			return err
		}
		if t.scope.mcpURL == "" && !t.wire.resume() {
			return protocolError
		}
		t.parked = false
		t.wire.ctx = t.ctx
		return nil
	}
	prepare := t.boundary.session
	t.boundary.session = nil
	if t.reusable && t.scope.mcpURL == "" {
		if prepare != nil {
			isolated, gate := prepare(cmd)
			w, err := startWorkerWire(t.ctx, isolated, bind, gate, scan)
			if err == nil {
				t.wire = w
				return nil
			}
			if w != nil {
				t.pending = w.group
				r.State = domain.RunUnknown
				return err
			}
			if t.identity.PID != 0 || t.ctx.Err() != nil || err == executableChanged {
				return err
			}
		}
		if t.boundary.gate == nil {
			installParentGuard(cmd)
		}
	}
	w, err := startWorkerWire(t.ctx, cmd, bind, t.boundary.gate, scan)
	if err != nil {
		if w != nil {
			r.State = domain.RunUnknown
		}
		return err
	}
	t.wire = w
	return nil
}

func (t *sessionTurn[T]) drain(onFrame func(json.RawMessage) error) (int, bool, error) {
	w := t.wire
	t.wire = nil
	t.reusable = false
	exit, gone, err := w.finish(onFrame)
	t.pending = w.group
	return exit, gone, err
}

func (w *sessionWorker[T]) dispose() bool {
	if w.wire != nil {
		w.wire.killGroup()
		w.wire.finish(nil)
		w.pending, w.wire = w.wire.group, nil
	}
	if w.pending != nil {
		if !w.pending.close() {
			return false
		}
		w.pending = nil
	}
	if w.identity.PGID > 1 && !errors.Is(syscall.Kill(-w.identity.PGID, 0), syscall.ESRCH) {
		return false
	}
	if w.bindingDir != "" {
		_ = os.RemoveAll(w.bindingDir)
	}
	if w.dir != "" {
		_ = os.RemoveAll(w.dir)
	}
	var zero T
	w.state = zero
	w.dir, w.bindingDir, w.boundary = "", "", boundaryResult{}
	return true
}

func (t *sessionTurn[T]) dispose() bool {
	if !t.sessionWorker.dispose() {
		return false
	}
	t.pool.runMu.Lock()
	t.identity = domain.ProcessIdentity{}
	t.pool.runMu.Unlock()
	return true
}

func (p *sessionPool[T]) Inspect(ctx context.Context, id domain.ProcessIdentity) (domain.ProcessState, error) {
	state, err := inspectProcess(ctx, id)
	if err != nil || state != domain.ProcessAbsent {
		return state, err
	}
	p.runMu.Lock()
	defer p.runMu.Unlock()
	for _, w := range p.sessions {
		if w.identity != id {
			continue
		}
		if w.active != nil || w.retiring {
			return domain.ProcessMismatch, nil
		}
		group := w.pending
		if w.wire != nil {
			group = w.wire.group
		}
		if group != nil && !group.empty() {
			return domain.ProcessMismatch, nil
		}
	}
	return domain.ProcessAbsent, nil
}

func (t *sessionTurn[T]) finish(r *domain.ExecutionReceipt, err *error) {
	p := t.pool
	p.forget(t.identity, t.claim)
	keep := t.reusable && t.wire != nil && *err == nil && t.ctx.Err() == nil && !cancelRequested(t.claim.cancel) && !p.isClosed() &&
		r.State == domain.RunSucceeded && r.AcceptedAt != nil && r.NativeSessionID != "" && r.Process == t.identity
	if keep && t.scope.mcpURL == "" {
		t.parked = r.BoundaryEnforcement == domain.BoundaryEnforced && (t.parked || t.wire.park())
		keep = t.parked
	}
	if keep {
		t.native, t.lastClaim = r.NativeSessionID, t.claim.claim
		t.wire.ctx = nil
		if p.release(t, true) {
			return
		}
	}
	if t.wire != nil && !t.parked {
		exit, gone, frameErr := t.drain(nil)
		if (exit != 0 || !gone || frameErr != nil) && (r.State == domain.RunAborted || r.State == domain.RunSucceeded && t.scope.mcpURL == "") {
			r.State, r.ContextWindow, r.FinishedAt = domain.RunUnknown, nil, nil
			*err = protocolError
		}
	}
	absent := t.dispose()
	p.release(t, false)
	if !absent {
		if r.State == domain.RunNotStarted {
			r.WriteEvidence = domain.WriteInputNotSent
		}
		r.State, r.FinishedAt, r.ContextWindow = domain.RunUnknown, nil, nil
		r.Reason = "提供方进程组退出未获证实，需对账"
		*err = protocolError
	}
}

func (p *sessionPool[T]) release(t *sessionTurn[T], keep bool) bool {
	p.runMu.Lock()
	if !keep {
		t.active = nil
		if t.identity.PID == 0 {
			delete(p.sessions, t.id)
		}
		p.runMu.Unlock()
		return true
	}
	if p.closed {
		p.runMu.Unlock()
		return false
	}
	w, id := t.sessionWorker, t.id
	w.active = nil
	expires := time.Now().Add(sessionIdleTime)
	w.expires = expires
	w.idle = time.AfterFunc(sessionIdleTime, func() {
		p.runMu.Lock()
		if p.sessions[id] != w || w.idle == nil || w.expires != expires {
			p.runMu.Unlock()
			return
		}
		w.idle, w.retiring = nil, true
		p.runMu.Unlock()
		p.retire(id, w)
	})
	type idleSession struct {
		id     domain.ID
		worker *sessionWorker[T]
		size   int
	}
	var idle []idleSession
	count := 0
	for k, v := range p.sessions {
		if v.idle == nil {
			continue
		}
		size := 1
		if v.wire != nil && v.wire.group != nil {
			size = v.wire.group.size()
		}
		count += size
		idle = append(idle, idleSession{k, v, size})
	}
	if count <= nativeIdleLimit {
		p.runMu.Unlock()
		return true
	}
	slices.SortFunc(idle, func(a, b idleSession) int {
		return cmp.Or(a.worker.expires.Compare(b.worker.expires), cmp.Compare(a.id, b.id))
	})
	var n int
	for count > nativeIdleLimit {
		v := idle[n].worker
		v.idle.Stop()
		v.idle, v.retiring = nil, true
		count -= idle[n].size
		n++
	}
	p.runMu.Unlock()
	for _, item := range idle[:n] {
		p.retire(item.id, item.worker)
	}
	return true
}

func (p *sessionPool[T]) retire(id domain.ID, w *sessionWorker[T]) bool {
	absent := w.dispose()
	p.runMu.Lock()
	defer p.runMu.Unlock()
	w.retiring = false
	if absent {
		delete(p.sessions, id)
	}
	return absent
}

func (p *sessionPool[T]) Close() error {
	err := p.managedProcesses.Close()
	p.runMu.Lock()
	idle := make(map[domain.ID]*sessionWorker[T])
	for id, w := range p.sessions {
		if w.active != nil || w.retiring {
			continue
		}
		if w.idle != nil {
			w.idle.Stop()
			w.idle = nil
		}
		w.retiring = true
		idle[id] = w
	}
	p.runMu.Unlock()
	for id, w := range idle {
		if !p.retire(id, w) {
			err = protocolError
		}
	}
	return err
}

func (p *sessionPool[T]) parkedSession(req domain.RunRequest, r domain.ExecutionReceipt) func() {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	id := req.SessionID
	w := p.sessions[id]
	if p.closed || w == nil || w.idle == nil || w.scope.mcpURL != "" || w.identity != r.Process || w.native != r.NativeSessionID ||
		w.lastClaim != sha256.Sum256([]byte(req.ClaimToken)) || w.scope.boundaryKey != req.Boundary.Fingerprint() || w.scope.binary != r.Provider.Selection ||
		w.scope.generation != req.ContextGeneration || !w.wire.parked() {
		return nil
	}
	idle := w.idle
	return func() {
		p.runMu.Lock()
		if p.sessions[id] != w || w.idle != idle {
			p.runMu.Unlock()
			return
		}
		idle.Stop()
		w.idle, w.retiring = nil, true
		p.runMu.Unlock()
		p.retire(id, w)
	}
}

func (p *sessionPool[T]) steerRun(id domain.ID, claim string) *turnSteering {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	w := p.sessions[id]
	if p.closed || w == nil || w.active == nil || cancelRequested(w.active.claim.cancel) || w.active.claim.claim != sha256.Sum256([]byte(claim)) {
		return nil
	}
	return w.active.steering
}

func finishNativeReceipt(r *domain.ExecutionReceipt) {
	switch r.State {
	case domain.RunUnknown:
		r.ContextWindow = nil
		if r.Reason == "" {
			r.Reason = "提供方未返回可核验的终态，需对账"
		}
	case domain.RunNotStarted:
	default:
		now := time.Now().UTC()
		r.FinishedAt = &now
	}
}

func (t *sessionTurn[T]) parkStream(res adapterResult, activity *activitySink, err error) bool {
	t.parked = t.reusable && err == nil && res.accepted && res.state == domain.RunSucceeded && activity.err == nil &&
		t.boundary.Enforcement == domain.BoundaryEnforced && t.ctx.Err() == nil && !cancelRequested(t.claim.cancel) &&
		len(t.wire.incoming) == 0 && t.wire.park()
	return t.parked
}
