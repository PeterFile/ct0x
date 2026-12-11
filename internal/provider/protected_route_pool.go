package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"agentworkspace/internal/domain"
)

const (
	protectedRouteIdleTime = 2 * time.Minute
	protectedRouteMaxUses  = 16
)

type protectedRoutePool struct {
	ctx    context.Context
	cancel context.CancelFunc
	gate   chan struct{}

	worker    *protectedRouteWorker
	idle      *time.Timer
	releaseID uint64
	blocked   error
}

type protectedRouteKey struct {
	provider string
	config   [sha256.Size]byte
}

type protectedRouteSetup struct {
	key     protectedRouteKey
	prepare func(lifetime, request context.Context) (routeLaunch, error)
	bind    func(domain.ProviderEvent) error
	connect func(*wire, string) (protectedRouteCall, error)
}

type protectedRouteCall func(protectedModelRequest) (machineModelReply, bool, error)

type protectedRouteWorker struct {
	key    protectedRouteKey
	launch routeLaunch
	wire   *wire
	call   protectedRouteCall
	uses   int
}

func newProtectedRoutePool() *protectedRoutePool {
	ctx, stop := context.WithCancel(context.Background())
	return &protectedRoutePool{ctx: ctx, cancel: stop, gate: make(chan struct{}, 1)}
}

func (p *protectedRoutePool) run(ctx context.Context, req protectedModelRequest, setup protectedRouteSetup) (machineModelReply, error) {
	empty := machineModelReply{state: domain.CompactionFailed}
	select {
	case <-ctx.Done():
		return empty, ctx.Err()
	case <-p.ctx.Done():
		return empty, domain.Unavailable
	case p.gate <- struct{}{}:
	}
	defer func() { <-p.gate }()
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if p.ctx.Err() != nil || req.bind != nil || p.blocked != nil {
		return empty, domain.Unavailable
	}
	if p.idle != nil {
		p.idle.Stop()
		p.idle = nil
	}
	p.releaseID++

	ctx, stop := context.WithCancel(ctx)
	stopOnClose := context.AfterFunc(p.ctx, stop)
	defer func() {
		stopOnClose()
		stop()
	}()
	if p.worker != nil && (p.worker.key != setup.key || !p.worker.launch.current()) {
		if err := p.retire(); err != nil {
			return empty, err
		}
	}
	if p.worker == nil {
		if err := p.start(ctx, setup); err != nil {
			return empty, err
		}
	}
	worker := p.worker
	worker.wire.ctx = ctx
	reply, keep, err := worker.call(req)
	if err == nil && !worker.launch.current() {
		err = domain.Unavailable
	}
	worker.uses++
	if err != nil || !keep || worker.uses >= protectedRouteMaxUses {
		return reply, errors.Join(err, p.retire())
	}
	p.expireIdle(p.releaseID)
	return reply, nil
}

func (p *protectedRoutePool) start(ctx context.Context, setup protectedRouteSetup) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	launch, err := setup.prepare(p.ctx, ctx)
	if err != nil {
		return err
	}
	if ctx.Err() != nil || !launch.current() {
		launch.release(true)
		return domain.Unavailable
	}
	w, err := startWire(ctx, launch.command, setup.bind)
	if err != nil {
		launch.release(true)
		return err
	}
	p.worker = &protectedRouteWorker{key: setup.key, launch: launch, wire: w}
	p.worker.call, err = setup.connect(w, launch.dir)
	if err != nil {
		return errors.Join(err, p.retire())
	}
	return nil
}

func (p *protectedRoutePool) retire() error {
	worker := p.worker
	if worker == nil {
		return p.blocked
	}
	p.worker = nil
	_, gone, _ := worker.wire.finish(nil)
	worker.launch.release(gone)
	if !gone {
		p.blocked = protocolError
	}
	return p.blocked
}

func (p *protectedRoutePool) expireIdle(releaseID uint64) {
	p.idle = time.AfterFunc(protectedRouteIdleTime, func() {
		select {
		case <-p.ctx.Done():
			return
		case p.gate <- struct{}{}:
		}
		defer func() { <-p.gate }()
		if p.releaseID == releaseID {
			_ = p.retire()
		}
	})
}

func (p *protectedRoutePool) close() error {
	p.cancel()
	p.gate <- struct{}{}
	defer func() { <-p.gate }()
	if p.idle != nil {
		p.idle.Stop()
	}
	return p.retire()
}

func codexProtectedRoute(prepare func(context.Context) (routeLaunch, error)) protectedRouteSetup {
	return protectedRouteSetup{
		key: protectedRouteKey{provider: "codex"},
		prepare: func(lifetime, _ context.Context) (routeLaunch, error) {
			return prepare(lifetime)
		},
		connect: func(w *wire, dir string) (protectedRouteCall, error) {
			protocol := &codexProtocol{w: w}
			if err := protocol.initialize(); err != nil {
				return nil, err
			}
			if err := confirmRouteHasNoExecutionEnvironment(protocol); err != nil {
				return nil, err
			}
			used := make(map[string]struct{})
			return func(req protectedModelRequest) (machineModelReply, bool, error) {
				turn := protectedModelTurn{account: req.account}
				text, err := runProtectedModelTurn(protocol, &turn, dir, req, used)
				if w.ctx.Err() != nil {
					interruptProtectedModel(protocol, turn)
				}
				var response struct{ Status string }
				keep := false
				if err == nil {
					used[turn.thread] = struct{}{}
					result, releaseErr := protocol.call("thread/unsubscribe", map[string]string{"threadId": turn.thread}, nil)
					keep = releaseErr == nil && json.Unmarshal(result, &response) == nil && response.Status == "unsubscribed"
				}
				reply, err := codexMachineModelResult(text, turn, err)
				return reply, keep, err
			}, nil
		},
	}
}
