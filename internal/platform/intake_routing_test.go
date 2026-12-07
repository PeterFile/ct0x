package platform_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestTopicCandidateRoutingAcrossNoise(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "接手研发", domain.Permanent)
	timeline := f.message(t, domain.MessageInput{Content: "今天是周一", Routing: domain.RoutePublic}, key("timeline")).Message
	export := f.publicTopicMessage(t, "新话题：导出 BUG EXPORT-42", "导出 BUG EXPORT-42", "export").Message
	alert := f.publicTopicMessage(t, "新话题：告警验证 ALERT-15", "告警验证 ALERT-15", "alert").Message
	plan := f.publicTopicMessage(t, "新话题：季度规划 PLAN-23", "季度规划 PLAN-23", "plan").Message
	goal := f.message(t, domain.MessageInput{ThreadID: export.ThreadID, Content: "目标：校对旧版表头", Routing: domain.RoutePublic}, key("goal alias")).Message
	f.seedThreadFact(t, goal, domain.ThreadGoal, 0)
	constraint := f.message(t, domain.MessageInput{ThreadID: export.ThreadID, Content: "必须兼容旧版 CSV", Routing: domain.RoutePublic}, key("export constraint")).Message
	f.seedThreadFact(t, constraint, domain.ThreadConstraint, 4)
	for i := range 200 {
		text, want := []string{"今天有谁值班", "告警 验证的周末样本", "季度／规划需要草案"}[i%3], []domain.ID{timeline.ThreadID, alert.ThreadID, plan.ThreadID}[i%3]
		m := f.message(t, domain.MessageInput{ThreadID: want, Content: fmt.Sprintf("%s %d", text, i), Routing: domain.RoutePublic}, key(fmt.Sprintf("noise-%d", i))).Message
		if m.ThreadID != want {
			t.Errorf("noise %03d did not stay in its expected conversation", i)
			break
		}
	}

	cases := []struct {
		name, text, title string
		want              domain.ID
	}{
		{"normalized title", "跟进那个导出／ＢＵＧ。", "导出 BUG EXPORT-42", export.ThreadID},
		{"persisted goal", "接着校对旧版表头。", "导出 BUG EXPORT-42", export.ThreadID},
		{"known identifier", "请跟进 export-42 的进度。", "导出 BUG EXPORT-42", export.ThreadID},
		{"multiple titles", "告警验证和季度规划都要看一下。", "", timeline.ThreadID},
		{"multiple identifiers", "对照 EXPORT-42 和 ALERT-15。", "", timeline.ThreadID},
		{"repeated identifier", "EXPORT-42 的回归情况补在 export-42。", "导出 BUG EXPORT-42", export.ThreadID},
		{"quoted mention as comparison", "说明“告警验证”这四个字的意思。", "", timeline.ThreadID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := fixtureRouteSpec{Topic: routeproposal.Timeline}
			if tc.title != "" {
				spec.Topic, spec.Title = routeproposal.ExistingTopic, tc.title
			}
			m := f.routedMessage(t, domain.MessageInput{Content: tc.text}, key(tc.name), spec).Message
			if m.ThreadID != tc.want {
				t.Error("message did not stay in its expected conversation")
			}
		})
	}

	quoted := f.message(t, domain.MessageInput{Content: "这里引用作对照", ThreadID: plan.ThreadID, ReplyToMessageID: alert.ID, Routing: domain.RoutePublic}, key("comparison quote"))
	if quoted.Message.ThreadID != plan.ThreadID || quoted.Message.ReplyToMessageID != alert.ID {
		t.Error("explicit topic with comparison quote lost its topic or source")
	}
	if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: quoted.Message.ID, ThreadID: export.ThreadID}, key("correct quoted topic")); err != nil {
		t.Fatal(err)
	}
	reply := f.message(t, domain.MessageInput{Content: "继续上面的讨论", ReplyToMessageID: quoted.Message.ID, Routing: domain.RoutePublic}, key("reply to corrected topic"))
	if reply.Message.ThreadID != export.ThreadID {
		t.Error("a reply did not use the quote's corrected conversation")
	}
	const final = "导出／ＢＵＧ现在怎么样？"
	direct := f.routedMessage(t, domain.MessageInput{Content: final, RecipientMemberIDs: []domain.ID{worker.ID}}, key("export handoff"),
		fixtureRouteSpec{Topic: routeproposal.ExistingTopic, Title: "导出 BUG EXPORT-42"})
	if len(direct.Deliveries) != 1 || direct.Deliveries[0].RecipientMemberID != worker.ID || direct.Message.ThreadID != export.ThreadID {
		t.Fatal("handoff was not addressed only to the selected member in the export topic")
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for range len(cases) + 1 {
		run := nextRun(t, f.p)
		if runInput(t, run) != final {
			continue
		}
		if !strings.Contains(run.Prompt, "必须兼容旧版 CSV") || strings.Contains(run.Prompt, "周末样本") ||
			strings.Contains(run.Prompt, "需要草案") || strings.Contains(run.Prompt, "今天有谁值班") {
			t.Fatalf("handoff did not retain the export constraint and isolate the other conversations: %s", run.Prompt)
		}
		return
	}
	t.Fatal("final explicitly addressed export turn was not delivered")
}

func TestTopicFollowupsStayWithTheirAssignedWorkers(t *testing.T) {
	f := newFixture(t)
	workers := []domain.Member{f.member(t, "告警负责人", domain.Permanent), f.member(t, "规划负责人", domain.Permanent), f.member(t, "导出负责人", domain.Permanent)}
	_, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
		Enabled: true, AllowPreparation: true, AllowAutoText: true, CoordinatorMemberID: workers[0].ID,
	}, key("intake policy"))
	if err != nil {
		t.Fatal(err)
	}
	titles := []string{"告警验证", "季度规划", "导出故障"}
	for i, title := range titles {
		topic := f.publicTopicMessage(t, "新话题："+title, title, title).Message
		m := f.routedMessage(t, domain.MessageInput{
			ThreadID: topic.ThreadID, Content: "请写" + title + "的报告", RecipientMemberIDs: []domain.ID{workers[i].ID},
		}, key("start "+title), fixtureRouteSpec{Intent: routeproposal.RequestWork, Goal: "完成" + title + "的报告"})
		if m.Task == nil || m.Task.AssigneeMemberID != workers[i].ID {
			t.Fatalf("%s did not start with its selected worker", title)
		}
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, worker := range workers {
		waitFor(t, func() bool {
			runs, err := f.s.AgentRuns(f.ctx, f.scope, worker.ID, domain.PageQuery{})
			return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
		})
	}
	for range workers {
		nextRun(t, f.p)
	}
	seen := make(map[string]int, len(titles))
	for _, title := range titles {
		f.routedMessage(t, domain.MessageInput{Content: title + "现在怎么样？"}, key("follow "+title),
			fixtureRouteSpec{Topic: routeproposal.ExistingTopic, Title: title})
	}
	for range titles {
		run := nextRun(t, f.p)
		for _, title := range titles {
			if strings.Contains(run.Prompt, title+"现在怎么样？") {
				seen[title]++
			}
		}
	}
	for i, worker := range workers {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, worker.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if len(runs.Items) != 2 || seen[titles[i]] != 1 || runs.Items[0].ThreadID != runs.Items[1].ThreadID {
			t.Errorf("%s received %d runs and the followup appeared in %d prompts", titles[i], len(runs.Items), seen[titles[i]])
		}
	}
}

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
			first := f.routedMessage(t, in, key("first discussion"), spec)
			before, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(before.Items) != 0 {
				t.Fatalf("members before dispatch=%d, error=%v", len(before.Items), err)
			}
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
	tools := []domain.ToolName{domain.ToolReadChannel, domain.ToolRecordExperience, domain.ToolCreateSkillDraft}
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
	f.message(t, domain.MessageInput{ThreadID: origin.ThreadID, Content: "这个结论还有哪些限制？"}, key("first discussion"))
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
	if _, err := f.s.CallMemberTool(f.ctx, id, domain.MemberCall{Name: domain.ToolReadChannel, Input: domain.ToolPage{}}); err != nil {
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
