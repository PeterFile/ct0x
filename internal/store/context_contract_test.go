package store

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestUndeclaredNativeSkillsRetireEveryVersionOnce(t *testing.T) {
	f := newFixture(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, item := range []struct {
			id     domain.ID
			root   string
			source domain.SkillSource
		}{
			{"current", "driver", domain.NativeSkill},
			{"old-a", "driver-old", domain.NativeSkill},
			{"old-b", "driver-old", domain.NativeSkill},
			{"user", "driver-old", domain.UserSkill},
		} {
			body := string(item.id)
			requireOK(t, tx.InsertSkill(domain.SkillSnapshot{ID: item.id, Name: "manual", Source: item.source,
				SourceURI: item.root + "/manual/SKILL.md", Content: body,
				ContentSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), CreatedAt: f.at}))
		}
		ids, err := tx.MarkUndeclaredNativeSkillsMissing([]string{"driver"})
		requireOK(t, err)
		slices.Sort(ids)
		if !slices.Equal(ids, []domain.ID{"old-a", "old-b"}) {
			t.Fatalf("retired skills = %v", ids)
		}
		ids, err = tx.MarkUndeclaredNativeSkillsMissing([]string{"driver"})
		requireOK(t, err)
		if len(ids) != 0 {
			t.Fatalf("repeat retirement emitted changes for %v", ids)
		}
		return nil
	}))
}

func TestTurnSkillBindingRespectsSnapshotScope(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	const turnID = "reader-turn"
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		msg, err := tx.InsertMessage(f.message("request"))
		requireOK(t, err)
		wake := insertTestDiscussionWake(t, f, tx, msg.ID, "owner", "delivery")
		requireOK(t, tx.SaveSession(domain.Session{ID: "session", Scope: f.scope, MemberID: wake.MemberID,
			ProviderID: "pi", CompactionState: domain.CompactionIdle, CreatedAt: f.at, UpdatedAt: f.at}))
		requireOK(t, tx.InsertTurn(domain.Turn{ID: turnID, Scope: f.scope, MemberID: wake.MemberID, SessionID: "session",
			DeliveryID: wake.DeliveryID, WakeupID: wake.ID, ClaimToken: "claim", State: domain.RunRunning, CreatedAt: f.at, UpdatedAt: f.at}))
		for _, tc := range []struct {
			id, project, channel domain.ID
			source               domain.SkillSource
			allowed              bool
		}{
			{"global", "", "", domain.UserSkill, true},
			{"project", f.scope.ProjectID, "", domain.ProjectDraftSkill, true},
			{"channel", f.scope.ProjectID, f.scope.ChannelID, domain.ProjectDraftSkill, true},
			{"sibling", f.scope.ProjectID, "c2", domain.ProjectDraftSkill, false},
			{"foreign", "other", "", domain.ProjectDraftSkill, false},
		} {
			content := string(tc.id)
			requireOK(t, tx.InsertSkill(domain.SkillSnapshot{ID: tc.id, ProjectID: tc.project, ChannelID: tc.channel,
				Name: "report", Source: tc.source, SourceURI: content + "/report/SKILL.md", Content: content,
				ContentSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content))), CreatedAt: f.at}))
			err := tx.BindSkill(turnID, tc.id, f.at)
			if tc.allowed {
				requireOK(t, err)
			} else if !errors.Is(err, domain.PreconditionFailed) {
				t.Errorf("binding %s snapshot returned %v, want precondition failure", tc.id, err)
			}
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		snapshots, err := r.TurnSkills(turnID)
		requireOK(t, err)
		var contents []string
		for _, snapshot := range snapshots {
			contents = append(contents, snapshot.Content)
		}
		slices.Sort(contents)
		if !slices.Equal(contents, []string{"channel", "global", "project"}) {
			t.Fatalf("loaded skill content = %q", contents)
		}
		return nil
	}))
}
