package platform_test

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func runtimeFixtureChannel(t *testing.T, f fixture, name string) domain.Scope {
	t.Helper()
	channel, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: name}, key(name))
	if err != nil {
		t.Fatal(err)
	}
	return domain.Scope{ProjectID: channel.ProjectID, ChannelID: channel.ID}
}

func runtimeFixtureMember(t *testing.T, f fixture, scope domain.Scope, prototype domain.Member) domain.Member {
	t.Helper()
	member, err := f.s.SaveMember(f.ctx, scope, "", domain.MemberInput{
		Name: prototype.Name, Role: prototype.Role, ProviderID: prototype.ProviderID, Lifecycle: domain.Permanent,
	}, key("fixture member "+string(scope.ChannelID)))
	if err != nil {
		t.Fatal(err)
	}
	return member
}

func runtimeFixtureTimelineNote(t *testing.T, f fixture, scope domain.Scope, content string) domain.Message {
	t.Helper()
	var message domain.Message
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		var err error
		message, err = tx.InsertMessage(domain.Message{
			ID: domain.ID(key(string(scope.ChannelID) + content).PayloadSHA256), Scope: scope,
			SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: content, CreatedAt: time.Now().UTC(),
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return message
}

func runtimeFixtureContextFact(t *testing.T, f fixture, source domain.Message) {
	t.Helper()
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.InsertContextFact(domain.ContextFact{
			Scope: source.Scope, Revision: 1, Kind: domain.FactConstraint, Content: source.Content,
			SourceMessageID: source.ID, SourceSequence: source.Sequence, ConfirmedAt: source.CreatedAt, Slot: 4,
		})
	}); err != nil {
		t.Fatal(err)
	}
}

func runtimeFixtureFacts(t *testing.T, f fixture, scope domain.Scope) []domain.ContextFact {
	t.Helper()
	var facts []domain.ContextFact
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		var err error
		facts, err = r.ContextFacts(scope, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return facts
}

func runtimeFixtureSend(t *testing.T, f fixture, scope domain.Scope, input domain.MessageInput, mutation domain.Mutation) domain.Message {
	t.Helper()
	sent, err := f.s.SendMessage(f.ctx, scope, input, mutation)
	if err != nil {
		t.Fatal(err)
	}
	return sent.Message
}
