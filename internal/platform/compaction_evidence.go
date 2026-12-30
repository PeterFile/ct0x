package platform

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

const compactionRecentMessages = 8
const compactionMaxSources = 64

type deliveredContext struct {
	Scope        domain.Scope         `json:"scope"`
	SessionID    domain.ID            `json:"session_id"`
	MemberID     domain.ID            `json:"member_id"`
	NativeID     string               `json:"native_session_id,omitempty"`
	TaskID       domain.ID            `json:"task_id,omitempty"`
	TaskRevision int64                `json:"task_revision,omitempty"`
	AssignmentID domain.ID            `json:"assignment_id,omitempty"`
	Sources      []contextpack.Source `json:"sources"`
	WorkInputIDs []domain.ID          `json:"work_input_ids,omitempty"`

	workspaceBots []domain.BotRosterEntry
	teammates     map[domain.ID]bool
}

func describeDeliveredContext(raw []byte, job run, taskID domain.ID, taskRevision int64, assignment domain.ID) (deliveredContext, error) {
	out := deliveredContext{Scope: job.turn.Scope, SessionID: job.session.ID, MemberID: job.member.ID,
		TaskID: taskID, TaskRevision: taskRevision, AssignmentID: assignment}
	if usesTaskLocalContext(job.wakeup.Reason) {
		return deliveredContext{}, nil
	}
	var sent struct {
		Teammates     []contextpack.Teammate       `json:"teammates"`
		TaskBoard     []contextpack.TaskCard       `json:"task_board"`
		WorkspaceBots []domain.BotRosterEntry      `json:"workspace_bots"`
		History       []contextpack.HistoryMessage `json:"history"`
		Pending       []domain.Message             `json:"pending"`
		Retained      []domain.Message             `json:"retained"`
		WorkInputs    []contextpack.WorkInput      `json:"work_inputs"`
	}
	if err := json.Unmarshal(raw, &sent); err != nil {
		return deliveredContext{}, err
	}
	out.workspaceBots = sent.WorkspaceBots
	out.teammates = make(map[domain.ID]bool)
	for _, task := range sent.TaskBoard {
		sent.Teammates = append(sent.Teammates, task.Team...)
	}
	for _, member := range sent.Teammates {
		out.teammates[member.ID] = true
	}
	parts := [][]domain.Message{sent.Pending}
	if taskID == "" {
		parts = append(parts, sent.Retained)
		for _, item := range sent.History {
			if !item.ExcerptOnly {
				if source, ok := scopedSummarySource(out.Scope, item.Message); ok {
					out.Sources = append(out.Sources, source)
				}
			}
		}
	}
	for _, input := range sent.WorkInputs {
		if slices.ContainsFunc(sent.Pending, func(message domain.Message) bool { return message.ID == input.SourceMessageID }) {
			out.WorkInputIDs = append(out.WorkInputIDs, input.ID)
		}
	}
	for _, part := range parts {
		for _, message := range part {
			if source, ok := scopedSummarySource(out.Scope, message); ok {
				out.Sources = append(out.Sources, source)
			}
		}
	}
	slices.SortFunc(out.Sources, compactionSourceOrder)
	out.Sources = slices.Compact(out.Sources)
	return out, nil
}

func scopedSummarySource(scope domain.Scope, message domain.Message) (contextpack.Source, bool) {
	return contextpack.Source{Scope: scope, ID: message.ID, Sequence: message.Sequence},
		message.Scope == scope && message.ID != "" && message.Sequence > 0
}

func compactionSourceOrder(a, b contextpack.Source) int {
	switch {
	case a.Sequence < b.Sequence:
		return -1
	case a.Sequence > b.Sequence:
		return 1
	default:
		return strings.Compare(string(a.ID), string(b.ID))
	}
}

func deliveryProofKey(turn domain.Turn) domain.IdempotencyRecord {
	return domain.IdempotencyRecord{Operation: "delivered_context_v2", ActorID: domain.Platform,
		ScopeID: turn.ChannelID, Key: string(turn.ID), RecordID: turn.SessionID, PayloadSHA256: hash(string(turn.ID))}
}

func recordDeliveredContext(tx domain.Transaction, turn domain.Turn, native string, proof deliveredContext) error {
	if len(proof.Sources) == 0 {
		return nil
	}
	if proof.Scope != turn.Scope || proof.SessionID != turn.SessionID || proof.MemberID != turn.MemberID {
		return domain.PreconditionFailed
	}
	proof.NativeID = native
	payload, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	record := deliveryProofKey(turn)
	record.CreatedAt, record.Result = now(), payload
	prior, err := tx.ReserveIdempotency(record)
	if err != nil {
		return err
	}
	if prior != nil {
		if !bytes.Equal(prior.Result, payload) {
			return domain.PreconditionFailed
		}
		return nil
	}
	return tx.CompleteIdempotency(record)
}

func workInputDelivered(r domain.Reader, turn domain.Turn, inputID domain.ID) (bool, error) {
	if turn.TaskID == "" || turn.State != domain.RunRunning || turn.AcceptedAt == nil {
		return false, nil
	}
	record, err := r.Idempotency(deliveryProofKey(turn))
	if err != nil || record == nil {
		return false, err
	}
	var proof deliveredContext
	if err := json.Unmarshal(record.Result, &proof); err != nil {
		return false, err
	}
	if proof.Scope != turn.Scope || proof.SessionID != turn.SessionID || proof.TaskID != turn.TaskID || proof.MemberID != turn.MemberID {
		return false, domain.PreconditionFailed
	}
	return slices.Contains(proof.WorkInputIDs, inputID), nil
}

func readDeliveredContext(r domain.Reader, run domain.AgentRun, wake domain.Wakeup, delivery domain.Delivery) (deliveredContext, error) {
	record, err := r.Idempotency(deliveryProofKey(run.Turn))
	if err != nil {
		return deliveredContext{}, err
	}
	if record != nil {
		var proof deliveredContext
		if err := json.Unmarshal(record.Result, &proof); err != nil {
			return deliveredContext{}, err
		}
		if proof.Scope != run.Scope || proof.SessionID != run.SessionID || proof.MemberID != run.MemberID ||
			proof.NativeID != run.Receipt.NativeSessionID || proof.TaskID != wake.TaskID || proof.AssignmentID != wake.AssignmentID {
			return deliveredContext{}, domain.PreconditionFailed
		}
		return proof, nil
	}
	proof := deliveredContext{
		Scope: run.Scope, SessionID: run.SessionID, MemberID: run.MemberID, NativeID: run.Receipt.NativeSessionID,
		TaskID: wake.TaskID, AssignmentID: wake.AssignmentID,
	}
	if wake.TaskID != "" {
		if run.Attempt == nil || run.Attempt.TaskID != wake.TaskID || run.Attempt.AssignmentID != wake.AssignmentID {
			return deliveredContext{}, nil
		}
		proof.TaskRevision = run.Attempt.TaskRevision
	}
	if run.Trigger != nil && delivery.MessageID == run.Trigger.ID {
		if source, ok := scopedSummarySource(run.Scope, *run.Trigger); ok {
			proof.Sources = []contextpack.Source{source}
		}
	}
	return proof, nil
}

func compactionCandidates(r domain.Reader, session domain.Session) (deliveredContext, error) {
	var lane deliveredContext
	bound := false
	for pageIndex, q := 0, (domain.PageQuery{Limit: 60}); pageIndex < 3; pageIndex++ {
		page, err := r.AgentRuns(session.Scope, session.MemberID, q)
		if err != nil {
			return lane, err
		}
		for _, run := range page.Items {
			if run.Scope != session.Scope || run.TaskID != session.TaskID || run.SessionID != session.ID || run.Receipt == nil || run.AcceptedAt == nil ||
				run.Receipt.NativeSessionID != session.NativeSessionID || !scheduler.ProvenTerminal(run.State) {
				continue
			}
			wake, err := r.Wakeup(run.WakeupID)
			if err != nil {
				return lane, err
			}
			if wake.Scope != session.Scope || wake.TaskID != session.TaskID || wake.MemberID != session.MemberID || usesTaskLocalContext(wake.Reason) {
				continue
			}
			delivery, err := r.Delivery(session.Scope, run.DeliveryID)
			if err != nil {
				return lane, err
			}
			if delivery.State != domain.DeliveryAccepted || delivery.AckedAt == nil || delivery.RecipientMemberID != session.MemberID {
				continue
			}
			proof, err := readDeliveredContext(r, run, wake, delivery)
			if err != nil {
				return lane, err
			}
			if len(proof.Sources) == 0 {
				continue
			}
			if !bound {
				lane, bound = proof, true
				continue
			}
			if proof.TaskID == lane.TaskID && proof.TaskRevision == lane.TaskRevision && proof.AssignmentID == lane.AssignmentID {
				lane.Sources = append(lane.Sources, proof.Sources...)
			}
		}
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	slices.SortFunc(lane.Sources, compactionSourceOrder)
	lane.Sources = slices.Compact(lane.Sources)
	return lane, nil
}

func exactSummaryEvidence(r domain.Reader, session domain.Session, taskID domain.ID, taskRevision int64,
	sources []contextpack.Source, strict bool) ([]contextpack.SummaryEvidence, error) {
	for _, source := range sources {
		if source.Scope != session.Scope {
			return nil, domain.PreconditionFailed
		}
	}
	out := make([]contextpack.SummaryEvidence, 0, len(sources))
	for batch := range slices.Chunk(sources, compactionMaxSources) {
		messages, err := summaryMessages(r, session, taskID, batch, strict)
		if err != nil {
			return nil, err
		}
		for _, message := range messages {
			out = append(out, contextpack.SummaryEvidence{Message: message, TaskID: taskID, TaskRevision: taskRevision})
		}
	}
	return out, nil
}

func summaryMessages(r domain.Reader, session domain.Session, taskID domain.ID, sources []contextpack.Source, strict bool) ([]domain.Message, error) {
	scope := session.Scope
	ids := make([]domain.ID, len(sources))
	for i, source := range sources {
		ids[i] = source.ID
	}
	byID, err := r.MessagesByID(scope, ids)
	if err != nil {
		return nil, err
	}
	messages := make([]domain.Message, 0, len(sources))
	for _, source := range sources {
		message, found := byID[source.ID]
		if !found {
			if strict {
				return nil, domain.NotFound
			}
			continue
		}
		if actual, ok := scopedSummarySource(scope, message); !ok || actual != source {
			return nil, domain.PreconditionFailed
		}
		if taskID != "" && message.ReplyToMessageID != "" {
			quote, err := r.TaskHistory(scope, taskID, domain.HistoryQuery{MessageID: message.ReplyToMessageID})
			if err != nil {
				return nil, err
			}
			if len(quote.Items) != 1 || quote.Items[0].ID != message.ReplyToMessageID {
				message.ReplyToMessageID, message.QuoteExcerpt, message.QuotedSourceKind = "", "", ""
			}
		}
		messages = append(messages, message)
	}
	if taskID == "" {
		filtered, err := chatContextMessages(r, session, messages)
		if err != nil {
			return nil, err
		}
		if strict && len(filtered) != len(messages) {
			return nil, domain.PreconditionFailed
		}
		messages = filtered
	}
	return messages, nil
}

func compactionAuthority(r domain.Reader, session domain.Session, taskID domain.ID, taskRevision int64, assignment domain.ID) (string, error) {
	if taskID != session.TaskID {
		return "", domain.Forbidden
	}
	member, err := r.Member(session.Scope, session.MemberID)
	if err != nil {
		return "", err
	}
	if member.Status != domain.MemberActive || member.ProviderID != session.ProviderID ||
		(member.TaskID != "" && member.TaskID != taskID) {
		return "", domain.Forbidden
	}
	p, err := policy(r, session.Scope)
	if err != nil {
		return "", err
	}
	var mandate domain.ID
	var workspace []domain.ProjectRoot
	if taskID != "" {
		task, err := r.Task(session.Scope, taskID)
		if err != nil {
			return "", err
		}
		if task.Revision != taskRevision || task.Assignment == nil || task.Assignment.ID != assignment ||
			task.Assignment.MemberID != session.MemberID || task.Mandate == nil || task.Mandate.AssigneeMemberID != session.MemberID {
			return "", domain.PreconditionFailed
		}
		if _, err := taskAuthority(r, session.Scope, task); err != nil {
			return "", err
		}
		mandate = task.Mandate.ID
		workspace, err = taskProjectRoots(r, session.Scope, task, session.MemberID)
		if err != nil {
			return "", err
		}
		slices.SortFunc(workspace, func(a, b domain.ProjectRoot) int { return strings.Compare(string(a.ID), string(b.ID)) })
	}
	payload, err := json.Marshal(struct {
		Scope            domain.Scope
		Policy           domain.Policy
		Member           domain.ID
		Provider, Model  string
		Tools            []domain.ToolName
		Task, Assignment domain.ID
		Revision         int64
		Mandate          domain.ID
		ToolRevision     int64
		Workspace        []domain.ProjectRoot
	}{session.Scope, p, member.ID, member.ProviderID, member.Model, member.Tools, taskID, assignment, taskRevision, mandate, member.ToolRevision, workspace})
	if err != nil {
		return "", err
	}
	return hash(string(payload)), nil
}
