package platform

import (
	"context"
	"slices"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func createTreePathState(e workspacefs.CreateTreeEffect) domain.WorkspacePathState {
	return domain.WorkspacePathState{Kind: e.Kind, SHA256: e.SHA256, Size: e.Size,
		Device: e.Dev, Inode: e.Ino, Mode: uint32(e.Mode.Perm()), Entries: e.Entries}
}

func workspacePathStatesMatch(want, got domain.WorkspacePathState) bool {
	return want.Kind == got.Kind && want.SHA256 == got.SHA256 && want.Size == got.Size &&
		(want.Inode == 0 || (want.Device == got.Device && want.Inode == got.Inode && want.Mode == got.Mode)) &&
		slices.Equal(want.Entries, got.Entries)
}

func observeWorkspaceOperation(ctx context.Context, root *workspacefs.Root, op domain.WorkspaceOperation, limit int64) (observation, error) {
	if len(op.Effects) == 0 {
		return observation{}, domain.PreconditionFailed
	}
	out := observation{detail: domain.ReconcileDetail{OperationID: op.ID, Path: op.Path, PreimageHash: op.PreimageHash,
		PreimageExists: op.PreimageExists, PreimageUnverified: exchangePreimageUnverified(op.ErrorCode)}}
	out.sameBefore, out.sameAfter = true, true
	for _, effect := range op.Effects {
		state, err := root.ObserveCreateTreeEffect(ctx, effect.Path, limit)
		if err != nil {
			return observation{}, err
		}
		actual := createTreePathState(state)
		effect.Observed = &actual
		out.effects = append(out.effects, effect)
		out.sameBefore = out.sameBefore && workspacePathStatesMatch(effect.Before, actual)
		out.sameAfter = out.sameAfter && workspacePathStatesMatch(effect.After, actual)
		if effect.Path == op.Path {
			out.detail.ObservedHash, out.detail.ObservedExists, out.size = actual.SHA256, actual.Kind != "absent", actual.Size
		}
	}
	if len(out.effects) > 1 {
		out.detail.Effects = out.effects
		out.detail.EffectsRevision = hash(string(auditPayload(out.effects)))
	}
	return out, nil
}
