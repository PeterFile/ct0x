package provider

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"agentworkspace/internal/domain"
)

const (
	codexRouteIdleTime = 2 * time.Minute
	codexRouteMaxUses  = 16
)

type codexRoutePool struct {
	prepare func(context.Context) (routeLaunch, error)
	ctx     context.Context
	cancel  context.CancelFunc
	gate    chan struct{}

	worker    *codexRouteWorker
	idle      *time.Timer
	releaseID uint64
	blocked   error
}

type codexRouteWorker struct {
	launch   routeLaunch
	protocol *codexProtocol
	used     map[string]struct{}
}

func newCodexRoutePool(prepare func(context.Context) (routeLaunch, error)) *codexRoutePool {
	ctx, stop := context.WithCancel(context.Background())
	return &codexRoutePool{prepare: prepare, ctx: ctx, cancel: stop, gate: make(chan struct{}, 1)}
}

func (p *codexRoutePool) run(ctx context.Context, req protectedModelRequest) (machineModelReply, error) {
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

	if p.worker != nil && !p.worker.launch.current() {
		if err := p.retire(); err != nil {
			return empty, err
		}
	}
	if p.worker == nil {
		if err := p.start(ctx); err != nil {
			return empty, err
		}
	}
	worker := p.worker
	worker.protocol.w.ctx = ctx
	turn := protectedModelTurn{account: req.account}
	text, err := runProtectedModelTurn(worker.protocol, &turn, worker.launch.dir, req, worker.used)
	if err != nil || !worker.launch.current() {
		if ctx.Err() != nil {
			interruptProtectedModel(worker.protocol, turn)
		}
		if err == nil {
			err = domain.Unavailable
		}
		err = errors.Join(err, p.retire())
		return codexMachineModelResult(text, turn, err)
	}
	worker.used[turn.thread] = struct{}{}
	if !worker.unsubscribe(turn.thread) || len(worker.used) >= codexRouteMaxUses {
		return codexMachineModelResult(text, turn, p.retire())
	}
	p.expireIdle(p.releaseID)
	return codexMachineModelResult(text, turn, nil)
}

func (p *codexRoutePool) start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	launch, err := p.prepare(p.ctx)
	if err != nil {
		return err
	}
	if ctx.Err() != nil || !launch.current() {
		if launch.stop != nil {
			launch.stop()
		}
		launch.cleanup()
		return domain.Unavailable
	}
	w, err := startWire(ctx, launch.command, nil)
	if err != nil {
		if launch.stop != nil {
			launch.stop()
		}
		launch.cleanup()
		return err
	}
	protocol := &codexProtocol{w: w}
	p.worker = &codexRouteWorker{launch: launch, protocol: protocol, used: make(map[string]struct{})}
	if err := protocol.initialize(); err != nil {
		return errors.Join(err, p.retire())
	}
	if err := confirmRouteHasNoExecutionEnvironment(protocol); err != nil {
		return errors.Join(err, p.retire())
	}
	return nil
}

func (w *codexRouteWorker) unsubscribe(id string) bool {
	var response struct{ Status string }
	result, err := w.protocol.call("thread/unsubscribe", map[string]string{"threadId": id}, nil)
	return err == nil && json.Unmarshal(result, &response) == nil && response.Status == "unsubscribed"
}

func (p *codexRoutePool) retire() error {
	worker := p.worker
	if worker == nil {
		return p.blocked
	}
	p.worker = nil
	if worker.launch.stop != nil {
		worker.launch.stop()
	}
	if _, gone, _ := worker.protocol.w.finish(nil); !gone {
		p.blocked = protocolError
		return p.blocked
	}
	worker.launch.cleanup()
	return nil
}

func (p *codexRoutePool) expireIdle(releaseID uint64) {
	p.idle = time.AfterFunc(codexRouteIdleTime, func() {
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

func (p *codexRoutePool) close() error {
	p.cancel()
	p.gate <- struct{}{}
	defer func() { <-p.gate }()
	if p.idle != nil {
		p.idle.Stop()
	}
	return p.retire()
}
