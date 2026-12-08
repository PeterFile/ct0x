package platform

import (
	"context"
	"encoding/json"
	"slices"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func createTreePathState(e workspacefs.CreateTreeEffect) domain.WorkspacePathState {
	return domain.WorkspacePathState{
		Kind: e.Kind, SHA256: e.SHA256, Size: e.Size,
		Device: e.Dev, Inode: e.Ino, Mode: uint32(e.Mode.Perm()), Entries: slices.Clone(e.Entries),
	}
}

func workspacePathStatesMatch(want, got domain.WorkspacePathState) bool {
	return want.Kind == got.Kind && want.SHA256 == got.SHA256 && want.Size == got.Size &&
		(want.Inode == 0 || (want.Device == got.Device && want.Inode == got.Inode && want.Mode == got.Mode)) &&
		slices.Equal(want.Entries, got.Entries)
}

func observeWorkspaceOperation(ctx context.Context, root *workspacefs.Root, op domain.WorkspaceOperation, limit int64, confirmed bool) (observation, error) {
	return observeWorkspaceOperationWithOptions(ctx, root, op, limit, confirmed, workspacefs.FileMutationObserveOptions{})
}

func observeWorkspaceOperationWithOptions(ctx context.Context, root *workspacefs.Root, op domain.WorkspaceOperation, limit int64, confirmed bool, opts workspacefs.FileMutationObserveOptions) (observation, error) {
	if len(op.Effects) == 0 {
		return observation{}, domain.PreconditionFailed
	}
	if op.Kind == "delete" || op.Kind == "rename" {
		return observeWorkspaceMove(ctx, root, op, limit, confirmed, opts)
	}
	out := observation{detail: domain.ReconcileDetail{OperationID: op.ID, Path: op.Path, PreimageHash: op.PreimageHash,
		PreimageExists: op.PreimageExists, PreimageUnverified: exchangePreimageUnverified(op.ErrorCode)}}
	out.sameBefore, out.sameAfter = true, true
	for _, effect := range op.Effects {
		actual, err := root.ObserveCreateTreeEffect(ctx, effect.Path, limit)
		if err != nil {
			return observation{}, err
		}
		observed := createTreePathState(actual)
		out.sameBefore = out.sameBefore && workspacePathStatesMatch(effect.Before, observed)
		out.sameAfter = out.sameAfter && workspacePathStatesMatch(effect.After, observed)
		if effect.Path == op.Path {
			out.detail.ObservedHash, out.detail.ObservedExists, out.size = observed.SHA256, observed.Kind != "absent", observed.Size
		}
		effect.Observed = &observed
		out.effects = append(out.effects, effect)
	}
	if len(out.effects) > 1 {
		out.detail.Effects = out.effects
		out.detail.EffectsRevision = hash(string(auditPayload(out.effects)))
	}
	return out, nil
}

func observeWorkspaceMove(ctx context.Context, root *workspacefs.Root,
	op domain.WorkspaceOperation, limit int64, confirmed bool, opts workspacefs.FileMutationObserveOptions) (observation, error) {
	var plan workspacefs.FileMutationPlan
	expectedEffects := 2
	if op.Kind == "delete" {
		expectedEffects = 1
	}
	if err := json.Unmarshal(op.FileMovePlan, &plan); err != nil || plan.SourceBefore.Path != op.Path ||
		string(plan.Kind) != op.Kind || op.PreimageHash != plan.SourceBefore.SHA256 ||
		op.PreimageSize != plan.SourceBefore.Size || len(op.Effects) != expectedEffects {
		return observation{}, domain.PreconditionFailed
	}
	actual, err := root.ObserveFileMutationWithOptions(ctx, plan, limit, opts)
	if err != nil {
		return observation{}, domain.Problem{Code: domain.PreconditionFailed, Message: "无法核验路径操作的原文件或目标，执行锁仍保留"}
	}
	expectedDev := plan.SourceBefore.Dev
	if opts.AllowRemountedVolume {
		expectedDev = root.RootDevice()
	}
	before, after := actual.MatchesBeforeWithDevice(plan, expectedDev), actual.MatchesAfterWithDevice(plan, expectedDev)
	complete := (before || after) && op.ErrorCode != workspaceMoveDisplaced
	if confirmed && complete && after {
		actual, err = root.VerifyFileMutationWithOptions(ctx, plan, limit, opts)
		if err != nil {
			return observation{}, domain.Problem{Code: domain.PreconditionFailed, Message: "无法同步并复核路径操作，执行锁仍保留"}
		}
		before, after = actual.MatchesBeforeWithDevice(plan, expectedDev), actual.MatchesAfterWithDevice(plan, expectedDev)
		complete = after
	}
	out := observation{sameBefore: before, sameAfter: after, detail: domain.ReconcileDetail{
		OperationID: op.ID, Path: op.Path, PreimageHash: op.PreimageHash, PreimageExists: op.PreimageExists,
		ObservedHash: actual.Source.SHA256, ObservedExists: actual.Source.Kind != "absent",
		EffectsRevision: hash(string(auditPayload(actual))), EffectsIncomplete: !complete,
	}, size: actual.Source.Size}
	for _, effect := range op.Effects {
		var observed workspacefs.CreateTreeEffect
		switch {
		case effect.Path == plan.SourceBefore.Path:
			observed = actual.Source
		case actual.Destination != nil && effect.Path == plan.Destination:
			observed = *actual.Destination
		default:
			return observation{}, domain.PreconditionFailed
		}
		state := createTreePathState(observed)
		effect.Observed = &state
		out.effects = append(out.effects, effect)
	}
	out.detail.Effects = out.effects
	return out, nil
}
