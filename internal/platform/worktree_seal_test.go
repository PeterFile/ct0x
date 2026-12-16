package platform

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

type nativeTreeReader struct {
	domain.Reader
	tree domain.NativeVerificationTree
}

func (r nativeTreeReader) NativeVerificationTree(domain.Scope, domain.ID) (domain.NativeVerificationTree, error) {
	return r.tree, nil
}

func TestWorktreeSealMatchesAuthor(t *testing.T) {
	state := worktreeReviewState{
		attempt: domain.Attempt{ID: "attempt", TaskID: "task", TaskRevision: 3},
		turn:    domain.Turn{ID: "turn", Scope: domain.Scope{ProjectID: "project", ChannelID: "channel"}},
		seal:    domain.WorktreeSeal{Revision: "seal"},
	}
	record := domain.NativeVerificationTree{Scope: state.turn.Scope, TaskID: "task", TaskRevision: 3, AttemptID: "attempt", AuthorTurnID: "turn", Seal: domain.WorktreeSeal{Revision: "seal"}}
	if seal, err := nativeWorktreeSeal(nativeTreeReader{tree: record}, state); err != nil || seal != record.Seal {
		t.Fatalf("正确作者记录不可用 %v", err)
	}
	for _, change := range []func(*domain.NativeVerificationTree){
		func(tree *domain.NativeVerificationTree) { tree.ChannelID = "other" },
		func(tree *domain.NativeVerificationTree) { tree.TaskID = "other" },
		func(tree *domain.NativeVerificationTree) { tree.TaskRevision-- },
		func(tree *domain.NativeVerificationTree) { tree.AuthorTurnID = "other" },
		func(tree *domain.NativeVerificationTree) { tree.AttemptID = "other" },
		func(tree *domain.NativeVerificationTree) { tree.Seal.Revision = "other" },
	} {
		altered := record
		change(&altered)
		if _, err := nativeWorktreeSeal(nativeTreeReader{tree: altered}, state); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("错误记录通过核对 %+v %v", altered, err)
		}
	}
}
