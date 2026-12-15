package platform_test

import (
	"fmt"
	"net/url"
	"testing"

	"agentworkspace/internal/domain"
)

func TestRunTimelinePagesMemberSpeechAfterTwoHundred(t *testing.T) {
	f := newFixture(t)
	identity := startConsoleRun(t, f)
	path := "/api/v1/me/agent-runs/" + string(identity.TurnID)
	send := func(n int) domain.Message {
		t.Helper()
		text := fmt.Sprintf("本轮记录 %03d", n)
		out, err := f.s.CallMemberTool(f.ctx, identity, domain.MemberCall{
			Name: domain.ToolSendMessage, PayloadSHA256: key(text).PayloadSHA256,
			Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: text}, Content: text},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out.(domain.MessageResult).Message
	}
	type view struct {
		Messages []domain.Message `json:"messages"`
		Next     string           `json:"activity_next_cursor"`
	}
	var messages []domain.Message
	for i := 1; i <= 200; i++ {
		messages = append(messages, send(i))
	}
	checkPage := func(page view, end, start int) {
		t.Helper()
		if len(page.Messages) != end-start+1 {
			t.Fatalf("message page has %d entries, want %d", len(page.Messages), end-start+1)
		}
		for i, message := range page.Messages {
			want := messages[end-i-1]
			if message.ID != want.ID || message.Scope != identity.Scope || message.Sequence != want.Sequence ||
				message.Content != want.Content || message.SenderID != identity.MemberID || message.SourceKind != domain.SourceMember {
				t.Fatalf("message %d = %+v, want %+v", i, message, want)
			}
		}
	}
	var complete view
	consoleREST(t, f, path, &complete)
	checkPage(complete, 200, 1)
	if complete.Next != "" {
		t.Fatalf("exactly 200 entries already have a continuation: %s", complete.Next)
	}
	messages = append(messages, send(201))
	f.message(t, domain.MessageInput{Content: "同话题的其他发言"}, key("unrelated speech"))
	var latest view
	consoleREST(t, f, path, &latest)
	checkPage(latest, 201, 2)
	if latest.Next == "" {
		t.Fatal("run detail omits the continuation for the 201st member message")
	}
	messages = append(messages, send(202))
	var earlier view
	consoleREST(t, f, path+"/activity?before="+url.QueryEscape(latest.Next), &earlier)
	checkPage(earlier, 1, 1)
	if earlier.Next != "" {
		t.Fatalf("oldest page has a continuation: %s", earlier.Next)
	}
}
