package store

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func newChatChanges(t *testing.T) testFixture {
	t.Helper()
	f := newFixture(t)
	f.seed(t)
	scope, at := f.scope, f.at
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(f.message("source"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "delivery", Scope: scope, MessageID: "source", RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "wake", Scope: scope, DeliveryID: "delivery", MemberID: "owner", Reason: "message", State: domain.WakeupPending, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveSession(domain.Session{ID: "session", Scope: scope, MemberID: "owner", ProviderID: "codex", CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
		return nil
	}))
	return f
}

func (f testFixture) addChatChanges(t *testing.T, id domain.ID, files ...domain.FileChange) {
	t.Helper()
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.InsertTurn(domain.Turn{ID: id, Scope: f.scope, SessionID: "session", MemberID: "owner", DeliveryID: "delivery", WakeupID: "wake", ClaimToken: string(id), State: domain.RunSucceeded, CreatedAt: f.at, UpdatedAt: f.at}))
		return tx.InsertRunChanges(domain.RunChanges{Scope: f.scope, RunID: id, MemberID: "owner", Source: "native", CreatedAt: f.at, Files: files})
	}))
}

func TestChatChangeAttribution(t *testing.T) {
	f := newChatChanges(t)
	for _, tc := range []struct {
		id                             domain.ID
		first, second                  string
		wantFirst, wantSecond, wantRun string
	}{
		{"isolated", "isolated", "isolated", "isolated", "isolated", "isolated"},
		{"mixed", "isolated", "observed", "isolated", "observed", "observed"},
		{"legacy", "", "unknown", "observed", "observed", "observed"},
		{"conflict", "isolated", "conflict", "isolated", "conflict", "conflict"},
		{"partial", "conflict", "", "conflict", "observed", "conflict"},
	} {
		t.Run(string(tc.id), func(t *testing.T) {
			f.addChatChanges(t, tc.id,
				domain.FileChange{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "a", Path: "a.txt", Type: "modify"}, Attribution: tc.first},
				domain.FileChange{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "b", Path: "b.txt", Type: "add"}, Attribution: tc.second})
			requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
				list, err := r.Changes(f.scope, domain.ChangesQuery{RunID: tc.id})
				requireOK(t, err)
				if len(list.Items) != 1 || len(list.Items[0].Files) != 2 {
					t.Fatalf("未按轮次读取两个文件 %+v", list)
				}
				run := list.Items[0]
				if run.Attribution != tc.wantRun || run.Files[0].Attribution != tc.wantFirst || run.Files[1].Attribution != tc.wantSecond {
					t.Fatalf("归属与各文件的证据不符 %+v", run)
				}
				return nil
			}))
		})
	}
}

func TestNativeChangesOnChatTurn(t *testing.T) {
	f := newChatChanges(t)
	scope := f.scope
	file := domain.WorktreeDiffFile{Key: "sample", Path: "sample", Type: "modify"}
	f.addChatChanges(t, "turn", domain.FileChange{WorktreeDiffFile: file, Patch: "+text"})
	f.addChatChanges(t, "later", domain.FileChange{WorktreeDiffFile: file, Patch: "+new"})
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
