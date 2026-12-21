package platform_test

import (
	"os"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTemplateMemberBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_TEMPLATE_MEMBER_E2E") != "1" {
		t.Skip("设置 AW_RUN_TEMPLATE_MEMBER_E2E=1 检查模板与成员保存")
	}
	f := newFixture(t)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_TEMPLATE_MEMBER_EVIDENCE"), "template-member")
	profiles, err := f.s.Profiles(f.ctx, domain.PageQuery{})
	if err != nil || len(profiles.Items) != 1 {
		t.Fatalf("保存和更新只产生一个模板，得到 %+v，错误 %v", profiles, err)
	}
	profile := profiles.Items[0]
	if profile.Name != "资料校对" || profile.Role != "核实数据。\n保留原文和页码。" || profile.ProviderID != "test" ||
		!slices.Equal(profile.Skills, []string{"csv", "check", "review"}) {
		t.Fatalf("模板字段不符 %+v", profile)
	}
	result, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("只应在目标频道添加一名成员，得到 %+v，错误 %v", result, err)
	}
	member := result.Items[0]
	if member.ProfileID != profile.ID || member.Name != "林晨" || member.Role != profile.Role ||
		member.JoinKind != domain.PresetJoin || member.Lifecycle != domain.Permanent || member.Status != domain.MemberActive ||
		member.ProviderID != profile.ProviderID || member.Model != profile.Model || member.ThinkingLevel != profile.ThinkingLevel ||
		!slices.Equal(member.Skills, profile.Skills) {
		t.Fatalf("成员身份或模板继承值不符 %+v", member)
	}
}
