package platform_test

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestPiTaskUsesCurrentProjectDirectory(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	p := &statusTestProvider{testProvider: f.p}
	status := installedProvider
	status.ID, status.MCPToolRoute = "pi", true
	status.PiResolvedModel = domain.PiModel{Provider: "fixture", Model: "local"}
	status.PiAccountProvider = status.PiResolvedModel.Provider
	p.selected.Store(status)
	f.executor = p
	reopenFixture(t, &f)
	owner, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "小林", ProviderID: "pi", Lifecycle: domain.Permanent}, key("worker"))
	if err != nil {
		t.Fatal(err)
	}
	_, grant := f.authorizeWrite(t, owner, root)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	req := nextRun(t, f.p)
	if req.ProviderID != "pi" || req.CWD != grant.ResolvedRoot || req.NativeScope != nil || req.OrdinaryKernel || req.WorktreeVolume != nil {
		t.Fatal("Pi 未直接使用本轮项目目录")
	}
}
