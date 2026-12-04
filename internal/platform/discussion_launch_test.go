package platform_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestBudgetedDiscussionRechecksPolicyAtGatedProcessBind(t *testing.T) {
	f := newFixture(t)
	b := f.member(t, "等待启动的成员甲", domain.Permanent)
	c := f.member(t, "等待启动的成员乙", domain.Permanent)
	scope := budgetedDiscussionTopic(t, f, 3)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	root := f.routedMessage(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: "请两位分别核对方案"},
		key("pending gated discussion"), fixtureRouteSpec{SpeakerNames: []string{b.Name, c.Name}})
	checkBudgetedDiscussionAudience(t, root, b.ID, c.ID)

	release := make(chan struct{})
	bindResults := make(chan error, 2)
	f.p.run = func(ctx context.Context, _ domain.RunRequest, bind func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		select {
		case <-ctx.Done():
			return domain.ExecutionReceipt{State: domain.RunNotStarted}, ctx.Err()
		case <-release:
		}
		err := bind(domain.ProviderEvent{Process: &process})
		bindResults <- err
		return domain.ExecutionReceipt{State: domain.RunNotStarted}, err
	}
	gated := &crashLaunchProvider{testProvider: f.p, stubBoot: launchStubBoot}
	service, err := platform.New(platform.Config{DataDir: t.TempDir(), MaxActive: 2}, f.db, gated)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	nextRun(t, f.p)

	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		turns, err := r.ActiveTurns()
		if err != nil {
			return err
		}
		if len(turns) != 2 {
			t.Fatalf("expected two gated turns, got %d", len(turns))
		}
		for _, turn := range turns {
			if turn.Process.PID != 0 || !strings.HasSuffix(turn.Process.BootID, launchStubBoot) {
				t.Fatalf("missing boot-only launch identity: %+v", turn.Process)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	updated := domain.PolicyInput{Enabled: true, DiscussionBudget: 3, MaxInviteHops: 2}
	if _, err := service.SavePolicy(f.ctx, scope, updated, key("revise policy before launch binding")); err != nil {
		t.Fatal(err)
	}
	close(release)
	for range 2 {
		if err := <-bindResults; !errors.Is(err, domain.Forbidden) {
			t.Fatalf("obsolete policy permitted gated startup: %v", err)
		}
	}
	awaitBudgetedDiscussionLedger(t, f, root.Message, 2)
}
