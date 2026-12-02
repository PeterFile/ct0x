package coordination_test

import (
	"context"
	"testing"
	"time"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func receive(t *testing.T, ch <-chan domain.Event) domain.Event {
	t.Helper()
	select {
	case event, ok := <-ch:
		if !ok {
			t.Fatal("event stream closed")
		}
		return event
	case <-time.After(time.Second):
		t.Fatal("event stream timed out")
	}
	return domain.Event{}
}

func TestScopeReplayOverflowAndRestart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := domain.Scope{ProjectID: "a", ChannelID: "one"}, domain.Scope{ProjectID: "b", ChannelID: "two"}
	bus := coordination.NewEvents()
	stream, err := bus.Subscribe(ctx, a, "")
	if err != nil {
		t.Fatal(err)
	}
	bus.Publish(domain.Event{Type: domain.EventMessage, Scope: b, EntityID: "hidden"})
	bus.Publish(domain.Event{Type: domain.EventMessage, Scope: a, EntityID: "first"})
	first := receive(t, stream)
	if first.EntityID != "first" || first.ID == "" {
		t.Fatalf("first event %+v", first)
	}
	bus.Publish(domain.Event{Type: domain.EventDelivery, Scope: a, EntityID: "next"})
	replay, err := bus.Subscribe(ctx, a, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if event := receive(t, replay); event.EntityID != "next" || event.ID == first.ID {
		t.Fatalf("replayed %+v", event)
	}
	for i := 0; i < 1024; i++ {
		bus.Publish(domain.Event{Type: domain.EventMessage, Scope: a})
	}
	for range stream {
	}
	for _, b := range []*coordination.Events{bus, coordination.NewEvents()} {
		reopened, err := b.Subscribe(ctx, a, first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if reset := receive(t, reopened); reset.Type != domain.EventReset || reset.Scope != a || reset.ID == "" {
			t.Fatalf("reset %+v", reset)
		}
	}
}
