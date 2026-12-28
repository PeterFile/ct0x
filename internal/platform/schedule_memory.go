package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

const scheduledMemoryOperation = "organize_scheduled_memory"

func (s *Service) organizeScheduledMemory(ctx context.Context, p domain.Schedule, run domain.ScheduleRun) error {
	if p.Version != run.Version || !p.Target.AllowDuplicateRemoval {
		return scheduleChanged
	}
	key := domain.BotDocumentKey{BotID: p.Target.BotID, Kind: domain.MemoryDocument}
	action, err := s.scheduledMemoryAction(ctx, key)
	if err != nil || len(action.Selections) == 0 {
		return err
	}
	action.ScheduleRunID = run.ID
	m := domain.Mutation{Key: string(run.ID), PayloadSHA256: hash(string(run.ID))}
	_, err = s.ApplyMemoryAction(ctx, key.BotID, action, m)
	return err
}

func (s *Service) scheduledMemoryAction(ctx context.Context, key domain.BotDocumentKey) (domain.MemoryAction, error) {
	var input domain.MemoryAction
	roots, err := s.openDocumentRoots(ctx)
	if err != nil {
		return input, err
	}
	defer roots.data.Close()
	doc, release, err := s.lockDocument(key, roots, false)
	if err != nil {
		return input, err
	}
	defer release()
	snap, err := doc.disk.Read("")
	if err != nil {
		return input, documentError(err)
	}
	if cursor, ok := s.documentScans.Load(key); ok && cursor.(documentScan).invalid != "" {
		return input, documentConflict
	}
	err = s.read(ctx, func(r domain.Reader) error {
		if _, err := r.Bot(key.BotID); err != nil {
			return err
		}
		pending, err := r.PendingDocumentWrite(key)
		if err != nil {
			return err
		}
		current, err := r.BotDocumentVersion(key, "")
		if err != nil {
			return err
		}
		if pending != nil || current.Missing || current.File != snap.File || current.Content != snap.Content {
			return documentChanged
		}
		memory, err := memoryForDocument(r, current, now())
		if err != nil {
			return err
		}
		if memory.Conflict {
			return documentConflict
		}
		suggestions, err := memoryOrganization(r, memory)
		if err != nil {
			return err
		}
		input = domain.MemoryAction{Action: "organize", BaseRevision: current.Revision}
		for _, item := range suggestions {
			if item.Reason == "duplicate" {
				input.Selections = append(input.Selections, item)
			}
		}
		return nil
	})
	return input, err
}

func beginScheduledMemory(tx domain.Transaction, bot domain.ID, action domain.MemoryAction) error {
	run, p, err := unsentSchedule(tx, action.ScheduleRunID)
	if err != nil {
		return err
	}
	if p.Target.Kind != "memory" || p.Target.BotID != bot || !p.Target.AllowDuplicateRemoval || action.Action != "organize" {
		return domain.Forbidden
	}
	for _, item := range action.Selections {
		if item.Reason != "duplicate" {
			return domain.Forbidden
		}
	}
	return settleSchedule(tx, run, domain.ScheduleUnknown, "记忆写入待核对，请打开 Bot 记忆查看")
}

func finishScheduledMemory(tx domain.Transaction, write domain.DocumentWrite, conflict bool) error {
	run, err := tx.ScheduleRun(domain.ID(write.Request.Key))
	if err != nil {
		return err
	}
	if run.State != domain.ScheduleUnknown || write.Memory == nil || write.Memory.Organization == nil {
		return domain.PreconditionFailed
	}
	if conflict {
		return settleSchedule(tx, run, domain.ScheduleFailed, "记忆版本有冲突，请核对文档和备份")
	}
	run.RemovedCount = len(write.Memory.Organization.Selections)
	return settleSchedule(tx, run, domain.ScheduleSucceeded, "")
}
