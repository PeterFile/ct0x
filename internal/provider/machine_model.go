package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

type machineModelReply struct {
	observeRoute          func(error)
	text, provider, model string
	state                 domain.CompactionState
	accounting            *domain.InferenceAccounting
	process               domain.ProcessIdentity
}

type machineModelRun func(context.Context, protectedModelRequest) (machineModelReply, error)

type MachineModelGateway struct {
	run   machineModelRun
	route machineModelRun
}

type piMachineOptions struct {
	dial    nativeModelDial
	modelCA []byte
}

func (r *Registry) MachineModels() *MachineModelGateway {
	return r.machineModels(piMachineOptions{})
}

func (r *Registry) machineModels(options piMachineOptions) *MachineModelGateway {
	base, _ := r.base.(*Provider)
	r.mu.Lock()
	if r.protectedRoutes == nil && !r.closed && base != nil {
		r.protectedRoutes = newProtectedRoutePool()
	}
	routes := r.protectedRoutes
	r.mu.Unlock()
	return &MachineModelGateway{
		run: func(ctx context.Context, req protectedModelRequest) (machineModelReply, error) {
			if base == nil {
				return machineModelReply{state: domain.CompactionFailed}, domain.Unavailable
			}
			if choice := base.machinePiChoice(); choice.Valid() {
				plan, current, err := base.selectPiMachinePlan(choice)
				if err != nil {
					return machineModelReply{state: domain.CompactionFailed}, err
				}
				return runPiMachineModel(ctx, plan, current, req, options)
			}
			return runCodexMachineModel(ctx, base.prepareProtectedModel, req)
		},
		route: func(ctx context.Context, req protectedModelRequest) (machineModelReply, error) {
			if routes == nil {
				return machineModelReply{state: domain.CompactionFailed}, domain.Unavailable
			}
			setup := codexProtectedRoute(base.prepareProtectedModel)
			if choice := base.machinePiChoice(); choice.Valid() {
				plan, current, err := base.selectPiMachinePlan(choice)
				if err != nil {
					base.recordPiRoute(plan.binding, err)
					return machineModelReply{state: domain.CompactionFailed}, err
				}
				reply, err := routes.run(ctx, req, piProtectedRoute(plan, current, req, options))
				reply.observeRoute = func(outcome error) { base.recordPiRoute(plan.binding, outcome) }
				return reply, err
			}
			return routes.run(ctx, req, setup)
		},
	}
}

func runCodexMachineModel(ctx context.Context, prepare func(context.Context) (routeLaunch, error), req protectedModelRequest) (machineModelReply, error) {
	text, turn, err := executeProtectedModel(ctx, prepare, req)
	return codexMachineModelResult(text, turn, err)
}

func codexMachineModelResult(text string, turn protectedModelTurn, err error) (machineModelReply, error) {
	reply := machineModelReply{text: text, accounting: turn.accounting(), state: domain.CompactionFailed, process: turn.process}
	if turn.dispatched {
		reply.provider = "codex"
	}
	if turn.id != "" && !turn.modelUnknown {
		reply.model = turn.model
	}
	if err == nil {
		reply.state = domain.CompactionCompleted
		return reply, nil
	}
	if turn.exitUnverified && turn.dispatched && !turn.rejected {
		reply.state = domain.CompactionRequested
		return reply, err
	}
	switch turn.finalStatus() {
	case "completed", "failed", "interrupted":
	default:
		if turn.dispatched && !turn.rejected {
			reply.state = domain.CompactionRequested
		}
	}
	return reply, err
}
