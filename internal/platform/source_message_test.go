package platform_test

import (
	"testing"

	"agentworkspace/internal/domain"
)

func storedSourceMessage(t *testing.T, f fixture, in domain.MessageInput, mutation domain.Mutation) domain.Message {
	t.Helper()
	in.RecipientMemberIDs = []domain.ID{"unavailable-fixture-recipient"}
	return f.message(t, in, mutation).Message
}
