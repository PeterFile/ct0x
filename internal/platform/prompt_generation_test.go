package platform_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestAttachmentRevocationStartsFreshNativeGeneration(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "CSV 成员", domain.Permanent)
	const value = "只获准读取的 CSV 原文"
	input, file := chatWithAttachment(t, f, member, "读取获准的 CSV 附件", value)
	type reading struct {
		result domain.AttachmentContent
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
			Name: domain.ToolReadAttachment, Input: domain.ToolReadAttachmentInput{AttachmentID: file.ID},
		})
		var result domain.AttachmentContent
		if err == nil {
			result = value.(domain.AttachmentContent)
		}
		read <- reading{result: result, err: err}
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := func(text string, allowed bool) domain.RunRequest {
		t.Helper()
		msg := domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}
		if text == input.Content {
			msg = input
		}
		message := runtimeFixtureSend(t, f, f.scope, msg, key(text))
		req := nextRun(t, f.p)
		select {
		case reading := <-read:
			content := reading.result
			if allowed && (reading.err != nil || content.Attachment.ID != file.ID || content.Content != value) {
				t.Fatalf("authorized read failed: %+v", reading)
			}
			if !allowed && (content.Content != "" || !errors.Is(reading.err, domain.Forbidden)) {
				t.Fatalf("revoked grant still allowed reading: %+v", reading)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the member did not attempt to read the attachment")
		}
		waitForContextRun(t, f, f.scope, member.ID, message.ID)
		return req
	}
	first := run(input.Content, true)
	second := run("继续核对获准的 CSV", true)
	if first.NativeSessionID != "" || second.SessionID != first.SessionID || second.NativeSessionID != "csv-native-"+string(first.SessionID) {
		t.Fatalf("unchanged authorization did not preserve native continuity: first=%s/%s second=%s/%s",
			first.SessionID, first.NativeSessionID, second.SessionID, second.NativeSessionID)
	}
	member.Tools = []domain.ToolName{domain.ToolReadHistory}
	if _, err := f.s.SaveMember(f.ctx, f.scope, member.ID, member.MemberInput, key("disable CSV attachment reads")); err != nil {
		t.Fatal(err)
	}
	third := run("重新核对 CSV 附件", false)
	if turn := readTurn(t, third); third.OpenQuestion != nil || turn.CanAsk || turn.Coordination || turn.CanForward ||
		strings.Contains(third.SystemPrompt+turn.Instructions, "list_members") || strings.Contains(third.SystemPrompt+turn.Instructions, "send_message") {
		t.Fatal("收回工具后仍向运行器提供了提问入口或要求调用不可用的协作工具")
	}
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
