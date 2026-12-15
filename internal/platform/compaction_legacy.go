package platform

import (
	"errors"
	"unicode/utf8"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func decodeSessionSummary(session domain.Session) (*contextpack.Summary, error) {
	if session.CompactionSummaryJSON == "" {
		return nil, nil
	}
	summary, err := contextpack.DecodeSummary([]byte(session.CompactionSummaryJSON))
	if err != nil {
		return nil, err
	}
	anchor := contextpack.Source{Scope: session.Scope, ID: session.CompactedThroughMessageID, Sequence: session.CompactedThroughSequence}
	if summary.Scope != session.Scope || summary.CoverageAnchor != anchor {
		return nil, nil
	}
	return summary, nil
}

func loadSessionSummary(r domain.Reader, session domain.Session, assignment domain.ID, input *contextpack.Input) error {
	summary, err := decodeSessionSummary(session)
	if err != nil || summary == nil {
		return err
	}
	if summary.Version == contextpack.StructuredSummaryVersion {
		input.Summary, input.SummarySnapshot, input.SummaryManifest, err = readStructuredSummary(r, session, input.TaskID, input.TaskRevision, assignment)
		if input.TaskID == "" {
			for _, source := range input.SummaryManifest {
				if source.Message.SubareaID != input.SubareaID {
					input.Summary, input.SummarySnapshot, input.SummaryManifest = nil, nil, nil
					break
				}
			}
		}
		return err
	}
	var allowedSource domain.ID
	if input.TaskID != "" {
		task, err := r.Task(session.Scope, input.TaskID)
		if err != nil {
			return err
		}
		if task.Revision != input.TaskRevision || task.Mandate == nil || task.Assignment == nil ||
			task.Assignment.ID != assignment || task.Assignment.MemberID != session.MemberID ||
			task.Mandate.OriginMessageID == "" || task.Mandate.Scope != session.Scope {
			return nil
		}
		allowedSource = task.Mandate.OriginMessageID
	}
	input.Summary, input.SummaryEvidence, err = readLegacySummary(r, session, summary, allowedSource)
	if input.TaskID == "" {
		for _, source := range input.SummaryEvidence {
			if source.SubareaID != input.SubareaID {
				input.Summary, input.SummaryEvidence = nil, nil
				break
			}
		}
	}
	return err
}

func readLegacySummary(r domain.Reader, session domain.Session, summary *contextpack.Summary, allowedSource domain.ID) (*contextpack.Summary, []domain.Message, error) {
	anchor := summary.CoverageAnchor
	verified := make(map[contextpack.Source]bool, len(summary.Statements))
	evidence := make([]domain.Message, 0, len(summary.Statements))
	kept := summary.Statements[:0]
	var latest contextpack.Source
statements:
	for _, statement := range summary.Statements {
		if len(statement.Sources) == 0 {
			continue
		}
		for _, source := range statement.Sources {
			if source.Scope != session.Scope || source.Sequence > anchor.Sequence ||
				(allowedSource != "" && source.ID != allowedSource) {
				continue statements
			}
			if verified[source] {
				continue
			}
			message, err := r.Message(session.Scope, source.ID)
			if errors.Is(err, domain.NotFound) {
				continue statements
			}
			if err != nil {
				return nil, nil, err
			}
			if session.TaskID == "" {
				visible, err := chatContextMessages(r, session, []domain.Message{message})
				if err != nil {
					return nil, nil, err
				}
				if len(visible) == 0 {
					continue statements
				}
				message = visible[0]
			}
			if current, ok := scopedSummarySource(session.Scope, message); !ok || current != source {
				continue statements
			}
			verified[source] = true
			evidence = append(evidence, message)
		}
		for _, source := range statement.Sources {
			if source.Sequence > latest.Sequence {
				latest = source
			}
		}
		kept = append(kept, statement)
	}
	if latest.ID == "" {
		return nil, nil, nil
	}
	notices, err := sanitizePreparationMessages(r, session.Scope, evidence)
	if err != nil {
		return nil, nil, err
	}
	for i, statement := range kept {
		for _, source := range statement.Sources {
			if notice, restricted := notices[source.ID]; restricted {
				kept[i].Text = "历史消息原文见来源"
				if len(statement.Sources) == 1 {
					text := preparationNoticeText(notice.Title, notice.Description, notice.Requirement)
					if len(text) > 256 {
						cut := 256
						for !utf8.RuneStart(text[cut]) {
							cut--
						}
						text = text[:cut] + "…"
					}
					kept[i].Text = "历史消息摘录：" + text
				}
				break
			}
		}
	}
	summary.Statements, summary.CoverageAnchor = kept, latest
	return summary, evidence, nil
}
