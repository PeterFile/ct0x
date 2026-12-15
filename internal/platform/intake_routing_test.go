package platform_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestZeroMemberSelectionReusesPermittedConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, model   string
		kind          domain.JoinKind
		addSpecialist bool
	}{
		{"relevant preset", "export-preset", domain.PresetJoin, true},
		{"authorized create", "configured-default", domain.CreatedJoin, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			saveProfile := func(in domain.ProfileInput) domain.ID {
				p, err := f.s.SaveProfile(f.ctx, "", in, key(in.Name))
				if err != nil {
					t.Fatal(err)
				}
				return p.ID
			}
			restricted := saveProfile(domain.ProfileInput{Name: "ZZZ", Role: "导出故障", ProviderID: "test", Model: "restricted", PermissionRequirements: []domain.GrantScope{domain.ReadOnly}})
			saveProfile(domain.ProfileInput{Name: "YYY", Role: "导出故障", ProviderID: "offline", Model: "offline"})
			var specialist domain.ID
			if tc.addSpecialist {
				saveProfile(domain.ProfileInput{Name: "ZZ", Role: "常规讨论", ProviderID: "test", Model: "general"})
				specialist = saveProfile(domain.ProfileInput{Name: "AAA", Role: "导出故障", ProviderID: "test", Model: tc.model})
			}
			_, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
				Enabled: true, AllowZeroMemberPreset: true, AllowZeroMemberCreate: true,
				PreferredProfileID: restricted, DefaultProviderID: "test", DefaultModel: "configured-default", MaxMembers: 1,
			}, key("background settings"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
				t.Fatal(err)
			}
			in := domain.MessageInput{Content: "导出故障应该从哪里查起？"}
			spec := fixtureRouteSpec{}
			if tc.addSpecialist {
				spec.SpeakerNames = []string{"AAA"}
			}
			before, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(before.Items) != 0 {
				t.Fatalf("members before dispatch=%d, error=%v", len(before.Items), err)
			}
			first := f.routedMessage(t, in, key("first discussion"), spec)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			req := nextRun(t, f.p)
			if req.Model != tc.model || !strings.Contains(req.Prompt, in.Content) {
				t.Errorf("first message reached model %q, want %q with original message", req.Model, tc.model)
			}
			retry := f.message(t, in, key("first discussion"))
			members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(members.Items) != 1 {
				t.Fatalf("members after dispatch=%d, error=%v", len(members.Items), err)
			}
			member := members.Items[0]
			if first.Message.ID != retry.Message.ID || member.JoinKind != tc.kind || member.ProfileID != specialist || member.OriginMessageID != first.Message.ID {
				t.Error("join did not retain the expected configuration and original message")
			}
			history, err := f.s.History(f.ctx, first.Message.Scope, domain.HistoryQuery{Text: "已加入频道"})
			if err != nil || len(history.Items) != 1 || history.Items[0].SenderID != member.ID {
				t.Errorf("join notices from the real member=%d, error=%v", len(history.Items), err)
			}
			tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 0 {
				t.Errorf("ordinary discussion created %d tasks, error=%v", len(tasks.Items), err)
			}
		})
	}
}

func TestZeroMemberPresetRequiresExplicitMutationGrants(t *testing.T) {
	f := newFixture(t)
	origin, _ := experienceMessages(t, f)
	tools := []domain.ToolName{domain.ToolReadHistory, domain.ToolRecordExperience, domain.ToolCreateSkillDraft}
	profile, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "导出顾问", Role: "CSV 导出", ProviderID: "test", Tools: tools}, key("global preset"))
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		ready <- struct{}{}
		<-ctx.Done()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "这个结论还有哪些限制？"}, key("first discussion"))
	req := nextRun(t, f.p)
	select {
	case <-ready:
	case <-time.After(4 * time.Second):
		t.Fatal("preset member did not start an authenticated run")
	}
	id, err := f.s.AuthenticateMember(f.ctx, req.MCPToken)
	page, listErr := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || listErr != nil || id.Scope != origin.Scope || len(page.Items) != 1 ||
		page.Items[0].ID != id.MemberID || page.Items[0].ProfileID != profile.ID {
		t.Fatalf("run did not bind the member onboarded from the preset: %v / %v", err, listErr)
	}
	if _, err := f.s.CallMemberTool(f.ctx, id, domain.MemberCall{Name: domain.ToolReadHistory, Input: domain.ToolReadHistoryInput{}}); err != nil {
		t.Fatalf("preset member lost its ordinary read tool: %v", err)
	}
	calls := []domain.MemberCall{
		{Name: domain.ToolRecordExperience, PayloadSHA256: key("record").PayloadSHA256, Input: domain.ToolRecordExperienceInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "record"}, Problem: "旧版 CSV", Decision: "适用旧导出器", Component: "csv",
			ApplicableVersion: "v2", OriginalMessageID: origin.ID}},
		{Name: domain.ToolCreateSkillDraft, PayloadSHA256: key("draft").PayloadSHA256, Input: domain.ToolCreateSkillDraftInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "draft"}, Name: "preset-draft", Content: skillMarkdown("preset-draft", "复核旧版 CSV")}},
	}
	for _, call := range calls {
		if _, err := f.s.CallMemberTool(f.ctx, id, call); !errors.Is(err, domain.Forbidden) {
			t.Errorf("global preset alone authorized %s: %v", call.Name, err)
		}
	}
	experiences, expErr := f.s.Experiences(f.ctx, origin.Scope, "csv", domain.PageQuery{})
	drafts, draftErr := f.s.Skills(f.ctx, origin.Scope, "preset-draft", domain.PageQuery{})
	if expErr != nil || draftErr != nil || len(experiences.Items) != 0 || len(drafts.Items) != 0 {
		t.Errorf("onboarding persisted %d experiences and %d drafts: %v / %v", len(experiences.Items), len(drafts.Items), expErr, draftErr)
	}
	if _, err := f.s.SaveMember(f.ctx, f.scope, id.MemberID, domain.MemberInput{Tools: tools}, key("grant tools to channel member")); err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		res, err := f.s.CallMemberTool(f.ctx, id, call)
		if err != nil {
			t.Errorf("explicit member configuration did not authorize %s: %v", call.Name, err)
			continue
		}
		if call.Name == domain.ToolRecordExperience {
			recorded, ok := res.(domain.ToolRecordExperienceResult)
			if !ok || recorded.PendingConfirmation == nil || recorded.PendingConfirmation.ID == "" {
				t.Errorf("expected pending confirmation from %s, got %#v", call.Name, res)
			}
		}
	}
}
