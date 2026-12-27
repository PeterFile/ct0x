package platform_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestInvitedReviewerSeesOwnersCopy(t *testing.T) {
	f := newAnswerWorkspace(t, false)
	owner := f.next(t)
	guest := f.member(t, "小陈", domain.Permanent)
	if err := os.WriteFile(filepath.Join(owner.request.CWD, "report.txt"), []byte("仅在子区"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(stage, expectedPath, expectedBase string) {
		t.Helper()
		f.message(t, domain.MessageInput{Content: "@小陈 帮我 Review 一下", SubareaID: f.task.ID, RecipientMemberIDs: []domain.ID{guest.ID}}, key(stage))
		review := f.next(t)
		defer f.complete(t, review)
		if review.identity.TaskID != "" || review.identity.MemberID != guest.ID || review.request.CWD == owner.request.CWD {
			t.Fatal("评审者不能接手或成为工作树写入者")
		}
		var packet struct {
			Board []struct {
				Review *struct {
					Path      string    `json:"path"`
					AttemptID domain.ID `json:"attempt_id"`
					Base      string    `json:"base_commit"`
				} `json:"review_copy"`
			} `json:"task_board"`
		}
		if err := json.Unmarshal([]byte(review.request.Prompt), &packet); err != nil || len(packet.Board) != 1 || packet.Board[0].Review == nil {
			t.Fatalf("%s 未指明被评审的工作副本", stage)
		}
		copy := packet.Board[0].Review
		body, err := os.ReadFile(filepath.Join(copy.Path, "report.txt"))
		if err != nil || string(body) != "仅在子区" || copy.AttemptID != owner.identity.AttemptID || copy.Path != expectedPath || copy.Base == "" || expectedBase != "" && copy.Base != expectedBase {
			t.Fatalf("%s 工作副本不匹配 %v", stage, err)
		}
	}
	check("running", owner.request.CWD, "")
	f.complete(t, owner)
	check("sealed", owner.request.CWD, "")
	f.git(t, "commit", "--allow-empty", "-qm", "new baseline")
	id := owner.identity.AttemptID
	result, err := f.s.SyncWorktree(f.ctx, f.scope.ProjectID, id, syncPreview(t, f, id, true), key("sync-for-review"))
	if err != nil {
		t.Fatal(err)
	}
	syncDiscard(t, f, id)
	current := syncOwner(t, f, id).WorktreeSyncs[0]
	check("synced", current.Worktree.Path, result.TargetCommit)
}
