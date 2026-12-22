package provider

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type machineTestDriver struct {
	id       string
	priority int
	run      func(context.Context, MachineModelRequest) (MachineModelReply, error)
	calls    int
}

func (d *machineTestDriver) Spec() domain.DriverSpec {
	return domain.DriverSpec{ID: d.id, DisplayName: d.id, Transport: "fixture",
		Capabilities: domain.DriverCapabilities{MachineModel: true}}
}

func (d *machineTestDriver) Probe(context.Context) (domain.ProviderStatus, error) {
	return domain.ProviderStatus{DriverSpec: d.Spec()}, nil
}

func (d *machineTestDriver) Run(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	return domain.ExecutionReceipt{State: domain.RunNotStarted}, domain.Unavailable
}

func (d *machineTestDriver) Inspect(context.Context, domain.ProcessIdentity) (domain.ProcessState, error) {
	return domain.ProcessAbsent, nil
}

func (d *machineTestDriver) Cancel(context.Context, domain.ProcessIdentity, string) error {
	return domain.Unavailable
}

func (d *machineTestDriver) Close() error { return nil }

func (d *machineTestDriver) MachineModelPriority() int { return d.priority }

func (d *machineTestDriver) RunMachineModel(ctx context.Context, req MachineModelRequest) (MachineModelReply, error) {
	d.calls++
	return d.run(ctx, req)
}

func registeredMachineModels(t testing.TB, drivers ...*machineTestDriver) *MachineModelGateway {
	t.Helper()
	r := NewDriverRegistry()
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, driver := range drivers {
		if err := r.Register(driver); err != nil {
			t.Fatal(err)
		}
	}
	return r.MachineModels()
}

func TestMachineModelRegistryRejectsRequestsAfterClose(t *testing.T) {
	driver := &machineTestDriver{id: "custom", priority: 1}
	models := registeredMachineModels(t, driver)
	if err := models.registry.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := NewSummaryModel(models).Summarize(t.Context(), []byte(summaryFixturePrompt))
	if !errors.Is(err, domain.Unavailable) || got.State != domain.CompactionFailed || driver.calls != 0 {
		t.Fatalf("runner invoked after close: %+v, %v, calls=%d", got, err, driver.calls)
	}
}

func TestMachineModelRegistrySelectsLivePriorityAndBindsActualDriver(t *testing.T) {
	process := domain.ProcessIdentity{PID: 42, PGID: 42, BootID: "fixture", StartedAt: "start"}
	usage := &domain.InferenceAccounting{Usage: &domain.Usage{InputTokens: 9}, Complete: true}
	observations := 0
	run := func(ctx context.Context, req MachineModelRequest) (MachineModelReply, error) {
		reply := MachineModelReply{Dispatched: true, State: domain.CompactionCompleted, Model: "fixture-model"}
		if req.MaxOutput <= 0 || req.Prompt == "" || req.Instructions == "" || req.Developer == "" || ctx.Err() != nil {
			t.Fatalf("incomplete request for %q", req.Purpose)
		}
		switch req.Purpose {
		case MachineModelSummary:
			if req.Prompt != summaryFixturePrompt || !bytes.Contains(req.Schema, []byte(`"claims"`)) {
				t.Fatal("summary source or schema missing")
			}
			if req.Bind != nil {
				if err := req.Bind(domain.ProviderEvent{Process: &process, Selection: domain.ProviderSelection{ID: "wrong"}}); err != nil {
					return MachineModelReply{State: domain.CompactionFailed}, err
				}
				reply.Process = process
			}
			reply.Text, reply.Accounting = summaryFixtureProposal, usage
		case MachineModelRoute:
			if req.Bind != nil || !bytes.Contains(req.Schema, []byte(`"action"`)) {
				t.Fatal("route received summary launch or schema")
			}
			reply.Text = routeFixtureProposal
			reply.ObserveRoute = func(err error) {
				if err != nil {
					t.Error(err)
				}
				observations++
			}
		default:
			t.Fatalf("unexpected purpose %q", req.Purpose)
		}
		return reply, nil
	}
	first := &machineTestDriver{id: "first", run: run, priority: 1}
	second := &machineTestDriver{id: "second", run: run, priority: 1}
	models := registeredMachineModels(t, first, second)
	summary, router := NewSummaryModel(models), NewMessageRouter(models)
	before, err := summary.Summarize(t.Context(), []byte(summaryFixturePrompt))
	if err != nil || before.ProviderID != "first" {
		t.Fatalf("registration order was ignored: %+v, %v", before, err)
	}
	second.priority = 2
	var bound domain.ProviderEvent
	after, err := summary.SummarizeWithLaunch(t.Context(), []byte(summaryFixturePrompt), func(e domain.ProviderEvent) error {
		bound = e
		return nil
	})
	if err != nil || after.ProviderID != "second" || after.Process != process || bound.Selection.ID != "second" ||
		bound.Process == nil || *bound.Process != process || after.Model != "fixture-model" || after.Accounting == nil ||
		after.Accounting.Usage == nil || *after.Accounting.Usage != *usage.Usage || !after.Accounting.Complete ||
		string(after.Proposal) != summaryFixtureProposal {
		t.Fatalf("summary evidence or binding did not follow the new driver: %+v, %+v, %v", after, bound, err)
	}
	if proposal, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t)); err != nil || proposal.Intent != routeproposal.Discuss || observations != 1 {
		t.Fatalf("route did not use the configured driver: %+v, %v, observations=%d", proposal, err, observations)
	}
	first.priority, second.priority = 0, -1
	unavailable, err := summary.Summarize(t.Context(), []byte(summaryFixturePrompt))
	if !errors.Is(err, domain.Unavailable) || unavailable.State != domain.CompactionFailed || unavailable.ProviderID != "" || first.calls != 1 || second.calls != 2 {
		t.Fatalf("disabled runner was used: %+v, %v, calls=%d/%d", unavailable, err, first.calls, second.calls)
	}
}

func TestMachineModelRegistryDoesNotRetryFailedOrInvalidReplies(t *testing.T) {
	var outcomes []error
	routeError := routeproposal.ErrUnsupported
	selected := &machineTestDriver{id: "selected", priority: 2}
	selected.run = func(ctx context.Context, req MachineModelRequest) (MachineModelReply, error) {
		if req.Purpose == MachineModelSummary {
			return MachineModelReply{Dispatched: true, State: domain.CompactionRequested, Model: "pending"}, errors.New("private error")
		}
		reply := MachineModelReply{State: domain.CompactionCompleted, Text: `{"untrusted":true}`, Dispatched: true,
			ObserveRoute: func(err error) { outcomes = append(outcomes, err) }}
		if routeError != nil {
			reply.State = domain.CompactionFailed
		}
		return reply, routeError
	}
	fallback := &machineTestDriver{id: "other", priority: 1, run: func(context.Context, MachineModelRequest) (MachineModelReply, error) {
		t.Fatal("the source was forwarded to another driver")
		return MachineModelReply{}, domain.Unavailable
	}}
	models := registeredMachineModels(t, fallback, selected)
	router := NewMessageRouter(models)
	for i, want := range []error{routeproposal.ErrUnsupported, routeproposal.ErrInvalidProposal} {
		proposal, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t))
		if !errors.Is(err, want) || proposal.Intent != "" || len(outcomes) != i+1 || !errors.Is(outcomes[i], want) {
			t.Fatalf("invalid route was not observed: %+v, %v, %v", proposal, err, outcomes)
		}
		routeError = nil
	}
	result, err := NewSummaryModel(models).Summarize(t.Context(), []byte(summaryFixturePrompt))
	if !errors.Is(err, domain.Unavailable) || strings.Contains(err.Error(), "private error") ||
		result.ProviderID != "selected" || result.Model != "pending" || result.State != domain.CompactionRequested ||
		len(result.Proposal) != 0 || selected.calls != 3 || fallback.calls != 0 {
		t.Fatalf("failed summary was retried or lost its state: %+v, %v, calls=%d/%d", result, err, selected.calls, fallback.calls)
	}
}
