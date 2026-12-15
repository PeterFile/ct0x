package platform_test

import (
	"context"
	"net/http"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestRoutedCrossScopeQuoteFailsBeforeModelCall(t *testing.T) {
	calls := 0
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
		calls++
		return routeproposal.Proposal{}, routeproposal.ErrInvalidInput
	}), root)
	oldScope := f.scope
	older := f.message(t, domain.MessageInput{Content: "上次未授权的目录讨论"}, key("older"))
	channel, err := f.s.CreateChannel(f.ctx, oldScope.ProjectID, domain.ChannelInput{Name: "另一频道"}, key("another"))
	if err != nil {
		t.Fatal(err)
	}
	newScope := domain.Scope{ProjectID: oldScope.ProjectID, ChannelID: channel.ID}
	api := libraryAPI(t, f)
	response := libraryRequest(t, api, http.MethodPost, channelAPI(newScope)+"/messages", "cross-route-quote", "",
		domain.MessageInput{Content: "继续处理刚才的目录", ReplyToMessageID: older.Message.ID})
	if response.Code != http.StatusNotFound || calls != 0 {
		t.Fatalf("cross-scope quote accepted or reached model: HTTP %d, calls=%d", response.Code, calls)
	}
}
