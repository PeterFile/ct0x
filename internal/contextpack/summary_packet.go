package contextpack

import "agentworkspace/internal/domain"

type ProtectedFactKind string

const (
	ProtectedTurnUnknown    ProtectedFactKind = "turn_unknown"
	ProtectedWritePending   ProtectedFactKind = "write_pending"
	ProtectedWriteSyncError ProtectedFactKind = "write_sync_error"
	ProtectedQueuedInput    ProtectedFactKind = "queued_input"
	ProtectedPinnedArtifact ProtectedFactKind = "pinned_artifact"
	ProtectedHumanDecision  ProtectedFactKind = "human_decision"
	ProtectedUnfinishedTool ProtectedFactKind = "unfinished_tool"
)

type ProtectedFact struct {
	Scope        domain.Scope      `json:"scope"`
	TaskID       domain.ID         `json:"task_id,omitempty"`
	TaskRevision int64             `json:"task_revision,omitempty"`
	Kind         ProtectedFactKind `json:"kind"`
	SourceID     domain.ID         `json:"source_id"`
	Text         string            `json:"text"`
}

func selectProtectedFacts(in Input) ([]ProtectedFact, error) {
	var out []ProtectedFact
	for _, fact := range in.ProtectedFacts {
		if fact.Scope != in.Scope || (fact.TaskID != "" && (fact.TaskID != in.TaskID || fact.TaskRevision != in.TaskRevision)) {
			continue
		}
		if !validSummaryID(string(fact.SourceID)) || !validSummaryText(fact.Text) ||
			(fact.TaskID == "") != (fact.TaskRevision == 0) || fact.TaskRevision < 0 {
			return nil, ErrInvalid
		}
		switch fact.Kind {
		case ProtectedTurnUnknown, ProtectedWritePending, ProtectedWriteSyncError, ProtectedQueuedInput,
			ProtectedPinnedArtifact, ProtectedHumanDecision, ProtectedUnfinishedTool:
		default:
			return nil, ErrInvalid
		}
		out = append(out, fact)
	}
	return out, nil
}

func summaryForPacket(in Input) (*Summary, map[Source]bool, []domain.Message, error) {
	switch in.Summary.Version {
	case LegacySummaryVersion:
		sources := validatedSummarySources(in)
		if sources == nil {
			return nil, nil, nil, ErrInvalid
		}
		return in.Summary, sources, nil, nil
	case StructuredSummaryVersion:
		snapshot := in.SummarySnapshot
		if snapshot == nil || snapshot.Scope != in.Scope || snapshot.TaskID != in.TaskID || snapshot.TaskRevision != in.TaskRevision {
			return nil, nil, nil, ErrInvalid
		}
		if err := VerifySummary(in.Summary, *snapshot, in.SummaryManifest); err != nil {
			return nil, nil, nil, err
		}
		refs := make(map[Source]bool, len(in.SummaryManifest))
		messages := make(map[domain.ID]domain.Message, len(in.SummaryManifest))
		for _, row := range in.SummaryManifest {
			m := row.Message
			refs[Source{Scope: in.Scope, ID: m.ID, Sequence: m.Sequence}] = true
			messages[m.ID] = m
		}
		retained := make([]domain.Message, 0, len(in.Summary.Retained))
		for _, source := range in.Summary.Retained {
			retained = append(retained, messages[source.ID])
		}
		bound := *in.Summary
		bound.Binding, bound.Retained = nil, nil
		return &bound, refs, retained, nil
	default:
		return nil, nil, nil, ErrInvalid
	}
}
