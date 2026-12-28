package platform

import (
	"context"
	"encoding/json"
	"errors"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type documentReceipt struct {
	Revision string
	Conflict bool
}

func (s *Service) SaveBotDocument(ctx context.Context, id domain.ID, kind domain.BotDocumentKind, in domain.BotDocumentInput, m domain.Mutation) (domain.BotDocument, error) {
	if m.Key == "" || len(m.PayloadSHA256) != 64 || (in.Content != nil) == (in.RestoreRevision != "") {
		return domain.BotDocument{}, domain.Invalid
	}
	if in.BaseRevision == "" {
		return domain.BotDocument{}, domain.Problem{Code: domain.PreconditionRequired, Message: "请先读取文档的当前版本"}
	}
	if in.Content != nil {
		if err := domain.ValidateBotDocument(*in.Content); err != nil {
			return domain.BotDocument{}, err
		}
	}
	return s.withBotDocument(ctx, id, kind, func(doc botDocument, current domain.BotDocument) (domain.BotDocument, error) {
		return doc.save(ctx, current, in, nil, m)
	})
}

func (d botDocument) save(ctx context.Context, current domain.BotDocument, in domain.BotDocumentInput, action *domain.MemoryAction, m domain.Mutation) (domain.BotDocument, error) {
	operation := "save_bot_document"
	payload, err := json.Marshal(in)
	if action != nil {
		operation = "apply_memory_action"
		if action.ScheduleRunID != "" {
			if string(action.ScheduleRunID) != m.Key || action.Action != "organize" {
				return current, domain.Invalid
			}
			operation = scheduledMemoryOperation
		}
		payload, err = json.Marshal(action)
	}
	if err != nil {
		return current, domain.Invalid
	}
	write := domain.DocumentWrite{
		Request: domain.IdempotencyRecord{
			Operation: operation, ActorID: domain.LocalUser, ScopeID: domain.ID(d.key.RelativePath()),
			Key: m.Key, PayloadSHA256: hash(m.PayloadSHA256 + string(payload)), RecordID: newID(), CreatedAt: now(),
		},
		BaseRevision: in.BaseRevision, Original: current.File, RestoreRevision: in.RestoreRevision,
	}
	reject := action != nil && action.Action == "reject"
	var replay bool
	err = d.service.db.Update(ctx, func(tx domain.Transaction) error {
		prior, err := tx.ReserveIdempotency(write.Request)
		if err != nil {
			return err
		}
		if prior != nil {
			var receipt documentReceipt
			if json.Unmarshal(prior.Result, &receipt) != nil || receipt.Conflict {
				return documentConflict
			}
			if receipt.Revision != current.Revision {
				return documentChanged
			}
			replay = true
			return nil
		}
		if in.BaseRevision != current.Revision {
			return documentChanged
		}
		if reject {
			if err := tx.ReviewMemoryCandidate(d.key.BotID, action.CandidateID, "", now()); err != nil {
				return err
			}
			write.Request.Result, _ = json.Marshal(documentReceipt{Revision: current.Revision})
			return tx.CompleteIdempotency(write.Request)
		}
		if current.Conflict && !in.ResolveConflict {
			return documentConflict
		}
		if action != nil {
			if err := planMemoryWrite(tx, current, *action, &write); err != nil {
				return err
			}
			if operation == scheduledMemoryOperation {
				if err := beginScheduledMemory(tx, current.BotID, *action); err != nil {
					return err
				}
			}
		} else if in.Content != nil {
			write.Content = *in.Content
		} else {
			version, err := tx.BotDocumentVersion(d.key, in.RestoreRevision)
			if err != nil {
				return err
			}
			write.Content, write.Missing = version.Content, version.Missing
		}
		return tx.SaveDocumentWrite(d.key, write)
	})
	if err != nil || replay {
		return current, err
	}
	if reject {
		d.notifyCandidateReview()
		return current, nil
	}
	var candidate domain.DocumentFile
	if !write.Missing {
		candidate, err = d.disk.Create(write.Request.RecordID, write.Content)
		if err != nil {
			return current, documentError(err)
		}
	}
	write.Candidate = &candidate
	if err := d.service.db.Update(ctx, func(tx domain.Transaction) error {
		return tx.SaveDocumentWrite(d.key, write)
	}); err != nil {
		return current, err
	}
	installErr := d.disk.Install(write)
	result, err := d.finish(ctx, write)
	if err != nil {
		return result, err
	}
	if result.Conflict {
		return result, documentConflict
	}
	return result, documentError(installErr)
}

func (d botDocument) finish(ctx context.Context, write domain.DocumentWrite) (domain.BotDocument, error) {
	stage, err := d.disk.Read(write.Request.RecordID)
	invalidBackup := errors.Is(err, domain.Invalid)
	if err != nil && !invalidBackup {
		return domain.BotDocument{}, documentError(err)
	}
	active, err := d.disk.Read("")
	if err != nil {
		return domain.BotDocument{}, documentError(err)
	}
	installed := write.Candidate != nil && *write.Candidate == active.File && write.Content == active.Content && write.Missing == (active.File.Identity == "")
	conflict := !installed || invalidBackup || stage.File != write.Original
	origin := domain.DocumentDisk
	if installed {
		origin = domain.DocumentEditor
		if write.RestoreRevision != "" {
			origin = domain.DocumentRestore
		}
	}
	current := d.version(write.BaseRevision, origin, active, conflict)
	if installed {
		current.RestoreRevision = write.RestoreRevision
	}
	err = d.service.db.Update(ctx, func(tx domain.Transaction) error {
		if stage.File.Identity != "" || invalidBackup {
			if !invalidBackup && stage.File != write.Original {
				copy := d.version(write.BaseRevision, domain.DocumentConflict, stage, true)
				if err := tx.InsertDocumentVersion(copy); err != nil {
					return err
				}
			}
			backup := domain.DocumentBackup{Operation: write.Request.RecordID, File: stage.File}
			if err := tx.SaveDocumentBackup(d.key, backup); err != nil {
				return err
			}
		}
		if !installed && (write.Missing || stage.File.Identity == "" || stage.Content != write.Content) {
			draft := d.version(write.BaseRevision, domain.DocumentConflict, workspacefs.DocumentSnapshot{Content: write.Content}, true)
			draft.Missing, draft.RestoreRevision = write.Missing, write.RestoreRevision
			draft.File.SHA256 = hash(write.Content)
			if err := tx.InsertDocumentVersion(draft); err != nil {
				return err
			}
		}
		if !conflict {
			if err := finishMemoryWrite(tx, current, write.Memory); errors.Is(err, domain.NotFound) || errors.Is(err, domain.Conflict) {
				current.Conflict, conflict = true, true
			} else if err != nil {
				return err
			}
		}
		if err := insertCurrentDocument(tx, current, write.Memory); err != nil {
			return err
		}
		write.Request.Result, _ = json.Marshal(documentReceipt{Revision: current.Revision, Conflict: conflict})
		if err := tx.CompleteIdempotency(write.Request); err != nil {
			return err
		}
		if write.Request.Operation == scheduledMemoryOperation {
			if err := finishScheduledMemory(tx, write, conflict); err != nil {
				return err
			}
		}
		return tx.FinishDocumentWrite(d.key, write.Request.RecordID)
	})
	if err == nil && !conflict && write.Memory != nil && write.Memory.CandidateID != "" {
		d.notifyCandidateReview()
	}
	return current, err
}
