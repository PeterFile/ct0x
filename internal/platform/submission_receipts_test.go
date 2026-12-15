package platform_test

import (
	"net/http"
	"testing"
)

func TestChatRetiresSubmissionReceipts(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	sliceRequest(t, h, "GET", channelAPI(f.scope)+"/submission-receipts?message_ids=previous", nil, "", http.StatusNotFound, nil)
}
