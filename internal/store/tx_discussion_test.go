package store

import (
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDiscussionFanoutUsesExactReceiversAndSettlesTogether(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.seed(t)
	fingerprint := strings.Repeat("a", 64)
	var owner, worker, general domain.Wakeup
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveMember(domain.Member{ID: "observer", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
			MemberInput: domain.MemberInput{Name: "observer", Role: "worker", Lifecycle: domain.Permanent},
			Status:      domain.MemberActive, JoinKind: domain.ManualJoin, CreatedAt: f.at}))
		insertTestDiscussionPolicy(t, f, tx)
		_, err := tx.InsertMessage(f.message("group"))
		requireOK(t, err)
		owner = insertTestDiscussionWake(t, f, tx, "group", "owner", "discussion_invitation")
		worker = insertTestDiscussionWake(t, f, tx, "group", "worker", "discussion_invitation")
		general = insertTestDiscussionWake(t, f, tx, "group", "observer", "delivery")
		requireOK(t, tx.InsertDiscussion(domain.Discussion{Scope: f.scope, OriginMessageID: "group", RootInviterID: "owner",
			MaxInviteHops: 2, MaxTargetedWakes: 6, CreatedAt: f.at}))
		return tx.InsertDiscussionEvent(domain.DiscussionEvent{Scope: f.scope, OriginMessageID: "group", MessageID: "group", SourceMessageID: "group", TriggerMessageID: "group",
			ActorID: domain.LocalUser, Kind: domain.DiscussionInvite, RecipientID: owner.MemberID, DeliveryID: owner.DeliveryID,
			Route: &domain.DiscussionRoute{Depth: 1, PolicyID: "group-policy", PolicyRevision: 1, Outcome: "scheduled", BodyFingerprint: fingerprint}, CreatedAt: f.at})
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		for _, wake := range []domain.Wakeup{owner, worker} {
			branch, err := r.DiscussionBranch(f.scope, wake.DeliveryID, wake.MemberID)
			requireOK(t, err)
			if branch.MessageID != "group" || branch.OriginMessageID != "group" || branch.ActorID != domain.LocalUser || branch.Depth != 1 ||
				branch.PolicyID != "group-policy" || branch.PolicyRevision != 1 || !branch.Versioned || branch.Step != 1 ||
				branch.InviteHops != 1 || branch.TargetedWakes != 2 || branch.PendingWakes != 2 || branch.Closed || branch.TriggerMessageID != "group" {
				t.Fatalf("branch for %s = %+v", wake.MemberID, branch)
			}
		}
		if _, err := r.DiscussionBranch(f.scope, owner.DeliveryID, worker.MemberID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("other recipient accessed the invitation: %v", err)
		}
		if _, err := r.DiscussionBranch(f.scope, general.DeliveryID, general.MemberID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("ordinary delivery accessed the discussion: %v", err)
		}
		for _, scope := range []domain.Scope{
			{ProjectID: "p", ChannelID: "c", ThreadID: "t2"},
			{ProjectID: "p", ChannelID: "c2", ThreadID: "t2"},
			{ProjectID: "other", ChannelID: "oc", ThreadID: "ot"},
		} {
			if _, err := r.DiscussionBranch(scope, owner.DeliveryID, owner.MemberID); !errors.Is(err, domain.NotFound) {
				t.Fatalf("scope %+v accessed the invitation: %v", scope, err)
			}
		}
		seen, err := r.DiscussionFingerprintSeen(f.scope, "group", fingerprint)
		requireOK(t, err)
		if !seen {
			t.Fatal("discussion fingerprint could not be found")
		}
		return nil
	}))
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		worker.State = domain.WakeupClaimed
		requireOK(t, tx.SaveWakeup(worker))
		m := f.message("worker-answer")
		m.SenderID, m.SourceKind = worker.MemberID, domain.SourceMember
		_, err := tx.InsertMessage(m)
		requireOK(t, err)
		return tx.InsertDiscussionEvent(domain.DiscussionEvent{Scope: f.scope, OriginMessageID: "group", MessageID: m.ID, SourceMessageID: m.ID,
			ActorID: worker.MemberID, RecipientID: owner.MemberID, Kind: domain.DiscussionReply, RelatedInvitationID: "group",
			Route: &domain.DiscussionRoute{Depth: 2, ParentDeliveryID: worker.DeliveryID, PolicyID: "group-policy", PolicyRevision: 1, Outcome: "no_followup"}, CreatedAt: f.at})
	}))
	var duplicate domain.Wakeup
	err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		m := f.message("worker-answer-again")
		m.SenderID, m.SourceKind = worker.MemberID, domain.SourceMember
		_, err := tx.InsertMessage(m)
		requireOK(t, err)
		duplicate = insertTestDiscussionWake(t, f, tx, m.ID, owner.MemberID, "discussion_invitation")
		return tx.InsertDiscussionEvent(domain.DiscussionEvent{Scope: f.scope, OriginMessageID: "group", MessageID: m.ID, SourceMessageID: m.ID,
			ActorID: worker.MemberID, RecipientID: duplicate.MemberID, DeliveryID: duplicate.DeliveryID, Kind: domain.DiscussionInvite, RelatedInvitationID: "group",
			Route: &domain.DiscussionRoute{Depth: 2, ParentDeliveryID: worker.DeliveryID, PolicyID: "group-policy", PolicyRevision: 1, Outcome: "scheduled"}, CreatedAt: f.at})
	})
	if !errors.Is(err, domain.Conflict) {
		t.Fatalf("second settlement for one triggering delivery = %v", err)
	}
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		if _, err := r.Message(f.scope, "worker-answer-again"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("duplicate settlement message survived rollback: %v", err)
		}
		if _, err := r.Wakeup(duplicate.ID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("duplicate settlement wake survived rollback: %v", err)
		}
		for _, wake := range []domain.Wakeup{owner, worker} {
			hasFollowup, err := r.DiscussionHasFollowup(f.scope, wake.DeliveryID)
			requireOK(t, err)
			if hasFollowup != (wake.ID == worker.ID) {
				t.Fatalf("followup for %s = %t", wake.MemberID, hasFollowup)
			}
		}
		return nil
	}))
	var destination domain.Scope
	worker.State = domain.WakeupSettled
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveWakeup(worker))
		branch, err := tx.DiscussionBranch(f.scope, owner.DeliveryID, owner.MemberID)
		requireOK(t, err)
		if branch.Closed || branch.PendingWakes != 1 || branch.TargetedWakes != 2 || branch.Step != 2 {
			t.Fatalf("worker settlement changed the owner's open branch: %+v", branch)
		}
		destination = moveTestDiscussionTopic(t, f, tx, "group")
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		for _, scope := range []domain.Scope{f.scope, destination} {
			if _, err := r.DiscussionBranch(scope, owner.DeliveryID, owner.MemberID); !errors.Is(err, domain.NotFound) {
				t.Fatalf("corrected invitation gave continuation rights in %+v: %v", scope, err)
			}
		}
		discussion, err := r.Discussion(f.scope, "group")
		requireOK(t, err)
		if discussion.TargetedWakes != 2 || discussion.PendingWakes != 1 || discussion.Closed {
			t.Fatalf("thread correction changed persisted discussion accounting: %+v", discussion)
		}
		return nil
	}))
	owner.State = domain.WakeupSuppressed
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveWakeup(owner) }))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		discussion, err := r.Discussion(f.scope, "worker-answer")
		requireOK(t, err)
		if !discussion.Closed || discussion.PendingWakes != 0 || discussion.TargetedWakes != 2 || discussion.Step != 2 || discussion.InviteHops != 1 {
			t.Fatalf("suppressing the final wake did not close the discussion without refund: %+v", discussion)
		}
		return nil
	}))
}

func TestLegacyDiscussionRetainsItsSingleDeliveryWithoutWakeup(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{"legacy", "legacy-invite"} {
			_, err := tx.InsertMessage(f.message(id))
			requireOK(t, err)
		}
		requireOK(t, tx.InsertDelivery(domain.Delivery{Scope: f.scope, ID: "legacy-delivery", MessageID: "legacy-invite", RecipientMemberID: "worker", State: domain.DeliveryQueued, CreatedAt: f.at}))
		requireOK(t, tx.InsertDiscussion(domain.Discussion{Scope: f.scope, OriginMessageID: "legacy", RootInviterID: "owner",
			MaxInviteHops: 2, MaxTargetedWakes: 4, CreatedAt: f.at}))
		return tx.InsertDiscussionEvent(domain.DiscussionEvent{Scope: f.scope, OriginMessageID: "legacy", MessageID: "legacy-invite", SourceMessageID: "legacy",
			ActorID: "owner", Kind: domain.DiscussionInvite, RecipientID: "worker", DeliveryID: "legacy-delivery", CreatedAt: f.at})
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		discussion, err := r.Discussion(f.scope, "legacy-invite")
		requireOK(t, err)
		if discussion.OriginMessageID != "legacy" || discussion.PendingWakes != 0 || discussion.TargetedWakes != 1 || discussion.Versioned || discussion.Closed {
			t.Fatalf("legacy discussion accounting changed: %+v", discussion)
		}
		if _, err := r.DiscussionBranch(f.scope, "legacy-delivery", "worker"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("legacy delivery without a wake was admitted: %v", err)
		}
		return nil
	}))
}

func TestLegacyDiscussionReplyKeepsItsInvitationDepth(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.seed(t)
	var reply domain.Wakeup
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		trigger := f.message("legacy-trigger")
		root := f.message("legacy-root")
		root.SenderID, root.SourceKind = "owner", domain.SourceMember
		inviteMessage := f.message("legacy-invite")
		inviteMessage.SenderID, inviteMessage.SourceKind = "owner", domain.SourceMember
		replyMessage := f.message("legacy-reply")
		replyMessage.SenderID, replyMessage.SourceKind = "worker", domain.SourceMember
		for _, m := range []domain.Message{trigger, root, inviteMessage, replyMessage} {
			_, err := tx.InsertMessage(m)
			requireOK(t, err)
		}
		invite := insertTestDiscussionWake(t, f, tx, inviteMessage.ID, "worker", "discussion_invitation")
		reply = insertTestDiscussionWake(t, f, tx, replyMessage.ID, "owner", "discussion_reply")
		requireOK(t, tx.InsertDiscussion(domain.Discussion{Scope: f.scope, OriginMessageID: root.ID, RootInviterID: "owner",
			MaxInviteHops: 1, MaxTargetedWakes: 3, CreatedAt: f.at}))
		requireOK(t, tx.InsertDiscussionEvent(domain.DiscussionEvent{Scope: f.scope, OriginMessageID: root.ID, MessageID: inviteMessage.ID,
			SourceMessageID: root.ID, TriggerMessageID: trigger.ID, ActorID: inviteMessage.SenderID, Kind: domain.DiscussionInvite,
			RecipientID: invite.MemberID, DeliveryID: invite.DeliveryID, CreatedAt: f.at}))
		return tx.InsertDiscussionEvent(domain.DiscussionEvent{Scope: f.scope, OriginMessageID: root.ID, MessageID: replyMessage.ID,
			SourceMessageID: replyMessage.ID, ActorID: replyMessage.SenderID, Kind: domain.DiscussionReply, RelatedInvitationID: inviteMessage.ID,
			RecipientID: reply.MemberID, DeliveryID: reply.DeliveryID, CreatedAt: f.at})
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		branch, err := r.DiscussionBranch(f.scope, reply.DeliveryID, reply.MemberID)
		requireOK(t, err)
		if branch.Depth != 1 || branch.MaxInviteHops != 1 || branch.InviteHops != 1 || branch.TargetedWakes != 2 || branch.PendingWakes != 2 || branch.Versioned || branch.Closed {
			t.Fatalf("legacy reply at the invitation limit = %+v", branch)
		}
		return nil
	}))
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		moveTestDiscussionTopic(t, f, tx, "legacy-trigger")
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		if _, err := r.DiscussionBranch(f.scope, reply.DeliveryID, reply.MemberID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("legacy reply retained continuation rights after its trigger moved: %v", err)
		}
		discussion, err := r.Discussion(f.scope, "legacy-reply")
		requireOK(t, err)
		if discussion.TargetedWakes != 2 || discussion.PendingWakes != 2 || discussion.InviteHops != 1 {
			t.Fatalf("moving the trigger changed legacy accounting: %+v", discussion)
		}
		return nil
	}))
}

func TestDiscussionRejectsAnAnchorFromAnotherMessageAndRollsBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.seed(t)
	var unrelated domain.Wakeup
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		insertTestDiscussionPolicy(t, f, tx)
		_, err := tx.InsertMessage(f.message("unrelated"))
		requireOK(t, err)
		unrelated = insertTestDiscussionWake(t, f, tx, "unrelated", "worker", "discussion_invitation")
		return nil
	}))
	var candidate domain.Wakeup
	err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(f.message("candidate"))
		requireOK(t, err)
		candidate = insertTestDiscussionWake(t, f, tx, "candidate", "worker", "discussion_invitation")
		requireOK(t, tx.InsertDiscussion(domain.Discussion{Scope: f.scope, OriginMessageID: "candidate", RootInviterID: "worker",
			MaxInviteHops: 2, MaxTargetedWakes: 6, CreatedAt: f.at}))
		return tx.InsertDiscussionEvent(domain.DiscussionEvent{Scope: f.scope, OriginMessageID: "candidate", MessageID: "candidate", SourceMessageID: "candidate", TriggerMessageID: "candidate",
			ActorID: domain.LocalUser, Kind: domain.DiscussionInvite, RecipientID: unrelated.MemberID, DeliveryID: unrelated.DeliveryID,
			Route: &domain.DiscussionRoute{Depth: 1, PolicyID: "group-policy", PolicyRevision: 1, Outcome: "scheduled"}, CreatedAt: f.at})
	})
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("using another message's delivery as the discussion anchor returned %v", err)
	}
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		if _, err := r.Message(f.scope, "candidate"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("candidate message survived rollback: %v", err)
		}
		if _, err := r.Delivery(f.scope, candidate.DeliveryID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("candidate delivery survived rollback: %v", err)
		}
		if _, err := r.Wakeup(candidate.ID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("candidate wake survived rollback: %v", err)
		}
		_, err := r.Wakeup(unrelated.ID)
		return err
	}))
}

func moveTestDiscussionTopic(t *testing.T, f testFixture, tx domain.Transaction, message domain.ID) domain.Scope {
	t.Helper()
	destination := f.scope
	destination.ThreadID = "corrected-topic"
	requireOK(t, tx.SaveThread(domain.Thread{ID: destination.ThreadID, Scope: destination,
		TopicKey: "corrected", Status: domain.ThreadOpen, CreatedAt: f.at}))
	command, err := tx.InsertMessage(f.message("correct-group-topic"))
	requireOK(t, err)
	_, err = tx.InsertCorrection(domain.ThreadCorrection{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
		ThreadCorrectionInput: domain.ThreadCorrectionInput{MessageID: message, ThreadID: destination.ThreadID}, CreatedAt: f.at}, command.ID)
	requireOK(t, err)
	return destination
}

func insertTestDiscussionPolicy(t *testing.T, f testFixture, tx domain.Transaction) {
	t.Helper()
	requireOK(t, tx.InsertPolicy(domain.Policy{ID: "group-policy", Scope: f.scope, Revision: 1, CreatedAt: f.at,
		PolicyInput: domain.PolicyInput{Tier: domain.ChatOnly, Enabled: true, MaxAdmissions: 4, MaxInviteHops: 2, MaxMembers: 10, DiscussionBudget: 6}}))
}

func insertTestDiscussionWake(t *testing.T, f testFixture, tx domain.Transaction, message, member domain.ID, reason string) domain.Wakeup {
	t.Helper()
	deliveryID := message + "-to-" + member
	requireOK(t, tx.InsertDelivery(domain.Delivery{Scope: f.scope, ID: deliveryID, MessageID: message, RecipientMemberID: member, State: domain.DeliveryQueued, CreatedAt: f.at}))
	wake := domain.Wakeup{Scope: f.scope, ID: "wake-" + deliveryID, DeliveryID: deliveryID, MemberID: member, Reason: reason,
		State: domain.WakeupPending, CreatedAt: f.at, UpdatedAt: f.at}
	requireOK(t, tx.SaveWakeup(wake))
	return wake
}
