package platform_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestMemberAccountSelection(t *testing.T) {
	f := newFixture(t)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := platform.New(f.serviceConfig, f.db, accountRunProvider{testProvider: f.p, accountTestCatalog: testBuiltinRegistry(t, nil, t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	f.s = s
	defer s.Close()
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	create := func(name string) domain.ProviderAccountStatus {
		t.Helper()
		a, err := s.CreateProviderAccount(f.ctx, domain.ProviderAccountInput{ProviderID: "codex", Label: name}, key(name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(f.serviceConfig.DataDir, "accounts", string(a.ID), "auth.json"), []byte(`{"fixture":true}`), 0600); err != nil {
			t.Fatal(err)
		}
		return a
	}
	first, second := create("工作"), create("备用")
	template, err := s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "工程师", Role: "编码", ProviderID: "codex", Model: "model", AccountPolicy: &domain.AccountPolicy{AccountID: first.ID}}, key("template"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{ProfileID: template.ID}, key("join"))
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []any{member, template} {
		b, err := json.Marshal(record)
		if err != nil || strings.Contains(string(b), string(first.ID)) || strings.Contains(string(b), "account_policy") {
			t.Fatal("成员或模板泄露账号字段")
		}
	}
	accounts, err := s.ProviderAccounts(f.ctx)
	if err != nil || len(accounts) != 2 || len(accounts[0].Assignments) != 2 || accounts[0].Assignments[0].OwnerID != member.ID || !accounts[0].Assignments[0].Fixed {
		t.Fatal("未显示固定账号归属", err)
	}
	if _, err = s.RemoveProviderAccount(f.ctx, first.ID, first.Revision, key("remove bound")); !errors.Is(err, domain.Conflict) {
		t.Fatal("固定账号不可移除", err)
	}
	input := template.ProfileInput
	input.AccountPolicy = &domain.AccountPolicy{AccountID: second.ID}
	if _, err = s.SaveProfile(f.ctx, template.ID, input, key("switch template")); err != nil {
		t.Fatal(err)
	}
	send := func(message string, want domain.ID) domain.RunRequest {
		t.Helper()
		f.message(t, domain.MessageInput{Content: message, RecipientMemberIDs: []domain.ID{member.ID}}, key(message))
		req := nextRun(t, f.p)
		if req.AccountID != want || req.AccountRevision < 1 {
			t.Fatalf("执行账号不符 %q", req.AccountID)
		}
		waitFor(t, func() bool {
			runs, err := s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
			return err == nil && len(runs.Items) > 0 && runs.Items[0].SessionID == req.SessionID && runs.Items[0].State == domain.RunSucceeded
		})
		return req
	}
	initial := send("保留初始账号", first.ID)
	in := member.MemberInput
	in.AccountPolicy = &domain.AccountPolicy{AccountID: second.ID, AuthRevision: second.AuthRevision + 1}
	if _, err = s.SaveMember(f.ctx, f.scope, member.ID, in, key("stale")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("失效版本可绑定", err)
	}
	in.AccountPolicy.AuthRevision = second.AuthRevision
	if _, err = s.SaveMember(f.ctx, f.scope, member.ID, in, key("switch")); err != nil {
		t.Fatal(err)
	}
	next := send("继续原对话", second.ID)
	if next.SessionID == initial.SessionID || next.NativeSessionID != "" || !strings.Contains(next.Prompt, "保留初始账号") {
		t.Fatal("切换后未重建原对话")
	}
	in = member.MemberInput
	in.ProviderID = "claude"
	if _, err = s.SaveMember(f.ctx, f.scope, member.ID, in, key("mismatch")); !errors.Is(err, domain.Invalid) {
		t.Fatal("跨服务商沿用账号", err)
	}
	enabled := true
	if _, err = s.UpdateProviderAccount(f.ctx, first.ID, domain.ProviderAccountUpdate{Revision: first.Revision, Default: &enabled}, key("default")); err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateProviderAccount(f.ctx, second.ID, domain.ProviderAccountUpdate{Revision: second.Revision, Paused: &enabled}, key("pause")); err != nil {
		t.Fatal(err)
	}
	in = member.MemberInput
	in.AccountPolicy = &domain.AccountPolicy{AccountID: second.ID}
	if _, err = s.SaveMember(f.ctx, f.scope, member.ID, in, key("paused")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("暂停后仍允许固定", err)
	}
	in.AccountPolicy = &domain.AccountPolicy{}
	if _, err = s.SaveMember(f.ctx, f.scope, member.ID, in, key("reset")); err != nil {
		t.Fatal(err)
	}
	send("恢复跟随默认账号", first.ID)
	if evidence := os.Getenv("AW_MEMBER_ACCOUNT_EVIDENCE"); evidence != "" {
		verifyUsageBrowser(t, f, "member-account", evidence)
	}
}
