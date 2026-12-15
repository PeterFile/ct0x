package store

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNativeChangesOnChatTurn(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	scope, at := f.scope, f.at
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(f.message("source"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "delivery", Scope: scope, MessageID: "source", RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "wake", Scope: scope, DeliveryID: "delivery", MemberID: "owner", Reason: "message", State: domain.WakeupPending, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveSession(domain.Session{ID: "session", Scope: scope, MemberID: "owner", ProviderID: "codex", CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
		appendRun := func(id domain.ID, patch string) {
			requireOK(t, tx.InsertTurn(domain.Turn{ID: id, Scope: scope, SessionID: "session", MemberID: "owner", DeliveryID: "delivery", WakeupID: "wake", ClaimToken: string(id), State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at}))
			requireOK(t, tx.InsertRunChanges(domain.RunChanges{Scope: scope, RunID: id, MemberID: "owner", Source: "native", CreatedAt: at, Files: []domain.FileChange{
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "sample", Path: "sample", Type: "modify"}, Patch: patch},
			}}))
		}
		appendRun("turn", "+text")
		appendRun("later", "+new")
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		list, err := r.Changes(scope, domain.ChangesQuery{})
		requireOK(t, err)
		patch, err := r.ChangeFile(scope.ProjectID, "turn", "sample")
		requireOK(t, err)
		later, err := r.ChangeFile(scope.ProjectID, "later", "sample")
		requireOK(t, err)
		if len(list.Items) != 2 || list.Items[0].Attribution != "observed" || patch.Patch != "+text" || later.Patch != "+new" {
			t.Fatalf("缺少原目录观察记录 %+v %+v", list, patch)
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		list, err := r.Changes(scope, domain.ChangesQuery{TaskID: "task"})
		requireOK(t, err)
		if _, err := r.ChangeFile("other", "turn", "sample"); !errors.Is(err, domain.NotFound) || len(list.Items) != 0 {
			t.Fatalf("聊天变更出现在其他项目或任务 %v %+v", err, list)
		}
		return nil
	}))
}
