package provider

import (
	"context"
	"encoding/json"

	"agentworkspace/internal/domain"
)

type MachineModelPurpose string

const (
	MachineModelRoute      MachineModelPurpose = "route"
	MachineModelSummary    MachineModelPurpose = "summary"
	MachineModelInspection MachineModelPurpose = "inspection"
	MachineModelNaming     MachineModelPurpose = "channel_naming"
)

type MachineModelRequest struct {
	browser                         *browserTurn
	Purpose                         MachineModelPurpose
	Model                           string
	Prompt, Instructions, Developer string
	Schema                          json.RawMessage
	MaxOutput                       int
	Bind                            func(domain.ProviderEvent) error
}

func (r MachineModelRequest) requiresBinding() bool {
	return r.browser != nil || r.Purpose == MachineModelInspection || r.Purpose == MachineModelNaming
}

type MachineModelReply struct {
	Text, Model  string
	State        domain.CompactionState
	Dispatched   bool
	Accounting   *domain.InferenceAccounting
	Process      domain.ProcessIdentity
	ObserveRoute func(error)
}

type MachineModelRunner interface {
	MachineModelPriority() int
	RunMachineModel(context.Context, MachineModelRequest) (MachineModelReply, error)
}

type MachineModelGateway struct {
	registry *DriverRegistry
}

func (r *DriverRegistry) MachineModels() *MachineModelGateway {
	return &MachineModelGateway{registry: r}
}

func (g *MachineModelGateway) run(ctx context.Context, req MachineModelRequest) (MachineModelReply, string, error) {
	var selected *registeredDriver
	var priority int
	drivers, err := g.registry.entries()
	if err != nil {
		return MachineModelReply{State: domain.CompactionFailed}, "", err
	}
	for _, entry := range drivers {
		if entry.machine == nil {
			continue
		}
		if next := entry.machine.MachineModelPriority(); next > priority {
			selected, priority = entry, next
		}
	}
	if selected == nil {
		return MachineModelReply{State: domain.CompactionFailed}, "", domain.Unavailable
	}
	if bind := req.Bind; bind != nil {
		req.Bind = func(event domain.ProviderEvent) error {
			event.Selection.ID = selected.spec.ID
			return bind(event)
		}
	}
	reply, err := selected.machine.RunMachineModel(ctx, req)
	if err == nil && reply.State != domain.CompactionCompleted {
		err = domain.Unavailable
	}
	if reply.Dispatched || reply.State == domain.CompactionCompleted || reply.State == domain.CompactionRequested {
		return reply, selected.spec.ID, err
	}
	return reply, "", err
}
