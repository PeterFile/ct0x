package platform_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestArtifactRevocationStartsFreshNativeGeneration(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "CSV 成员", domain.Permanent)
	restricted := runtimeFixtureChannel(t, f, "CSV 受限来源")
	value := "只获准读取的 CSV 原文"
	version, err := f.s.PublishArtifact(f.ctx, restricted, domain.PublishInput{Name: "保留表头", Content: &value}, key("publish restricted input"))
	if err != nil {
		t.Fatal(err)
	}
	ref := domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
	grant, err := f.s.GrantArtifactRead(f.ctx, f.scope, domain.ArtifactReadGrantInput{
		SourceChannel:     domain.SourceChannel{SourceProjectID: restricted.ProjectID, SourceChannelID: restricted.ChannelID},
		RecipientMemberID: member.ID, ArtifactID: ref.ArtifactID, VersionID: ref.VersionID,
	}, key("read grant before revoke"))
	if err != nil {
		t.Fatal(err)
	}
	type reading struct {
		result domain.ToolReadArtifactResult
		err    error
	}
	read := make(chan reading, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		native := "csv-native-" + string(req.SessionID)
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: native, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: native}); err != nil {
			return receipt, err
		}
		identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			read <- reading{err: err}
			return receipt, err
		}
		value, err := f.s.CallMemberTool(ctx, identity, domain.MemberCall{
			Name: domain.ToolReadArtifact, Input: domain.ToolReadArtifactInput{ArtifactRef: ref, ReadGrantID: grant.ID},
		})
		var result domain.ToolReadArtifactResult
		if err == nil {
			result = value.(domain.ToolReadArtifactResult)
		}
		read <- reading{result: result, err: err}
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := func(text string, allowed bool) domain.RunRequest {
		t.Helper()
		message := runtimeFixtureSend(t, f, f.scope, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}, key(text))
		req := nextRun(t, f.p)
		select {
		case reading := <-read:
			content := reading.result.ArtifactContent
			if allowed && (reading.err != nil || content == nil || content.Content != value) {
				t.Fatalf("authorized read failed: %+v", reading)
			}
			if !allowed && (content != nil || (!errors.Is(reading.err, domain.Forbidden) && !errors.Is(reading.err, domain.NotFound))) {
				t.Fatalf("revoked grant still allowed reading: %+v", reading)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the member did not attempt to read the fixed version")
		}
		waitForContextRun(t, f, f.scope, member.ID, message.ID)
		return req
	}
	first := run("读取获准的 CSV 版本", true)
	second := run("继续核对获准的 CSV", true)
	if first.NativeSessionID != "" || second.SessionID != first.SessionID || second.NativeSessionID != "csv-native-"+string(first.SessionID) {
		t.Fatalf("unchanged authorization did not preserve native continuity: first=%s/%s second=%s/%s",
			first.SessionID, first.NativeSessionID, second.SessionID, second.NativeSessionID)
	}
	if _, err := f.s.RevokeArtifactRead(f.ctx, f.scope, grant.ID, key("revoke CSV artifact")); err != nil {
		t.Fatal(err)
	}
	third := run("重新核对 CSV 版本", false)
	if third.SessionID == first.SessionID || third.NativeSessionID != "" {
		t.Fatalf("revocation reused prior native context: %s/%s", third.SessionID, third.NativeSessionID)
	}
	page, err := f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, session := range page.Items {
		if session.ID == third.SessionID {
			found = session.Generation == 2 && session.ResumedFromID == first.SessionID
		}
	}
	if !found {
		t.Fatalf("new session ancestry missing: %+v", page.Items)
	}
}
