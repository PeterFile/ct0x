package platform_test

import (
	"net/http"

	"testing"

	"agentworkspace/internal/domain"
)

const investigationSample = "本地调查样本"

func readInvestigationChat(t *testing.T, api *http.Server, scope domain.Scope, id string, in domain.MessageInput) domain.MessageResult {
	t.Helper()
	return libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channelAPI(scope)+"/messages", id, "", in), http.StatusCreated)
}
func readSettledInvestigationChat(t *testing.T, f fixture, api *http.Server, scope domain.Scope, id string, in domain.MessageInput) domain.MessageResult {
	t.Helper()
	msg := readInvestigationChat(t, api, scope, id, in)
	if msg.Message.Route == nil || msg.Message.Route.Status != domain.MessageRoutePending {
		return msg
	}
	ready, err := f.completeFixtureRoute(f.ctx, msg)
	if err != nil {
		t.Fatal(err)
	}
	return ready
}
