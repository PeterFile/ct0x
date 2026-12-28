package platform

import (
	"context"
	"errors"

	"agentworkspace/internal/domain"
)

func (s *Service) scheduledInspectionAccess(r domain.Reader, target domain.ScheduleTarget) (inspectionAccess, error) {
	if target.GrantID == "" || target.BotID == "" || target.ProjectID == "" || target.Kind != "inspection" ||
		target.DirectChatID != "" || target.AllowDuplicateRemoval || target.Content != "" {
		return inspectionAccess{}, domain.Invalid
	}
	a, err := s.grantedInspection(r, target.GrantID)
	if errors.Is(err, domain.NotFound) {
		return inspectionAccess{}, invalidInspectionGrant
	}
	if err != nil {
		return inspectionAccess{}, err
	}
	if a.grant.BotID != target.BotID || a.grant.ProjectID != target.ProjectID {
		return inspectionAccess{}, invalidInspectionGrant
	}
	return a, nil
}

func (s *Service) startScheduledInspection(ctx context.Context, id domain.ID) error {
	var job inspectionJob
	if err := s.updateRecords(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		run, p, err := unsentSchedule(tx, id)
		if err != nil {
			return err
		}
		a, err := s.scheduledInspectionAccess(tx, p.Target)
		if err != nil {
			return err
		}
		job, err = s.reserveInspection(tx, a, run.ID)
		return err
	}); err != nil {
		if errors.Is(err, inspectionFull) {
			return nil
		}
		return err
	}
	job.scheduled = true
	s.wg.Go(func() { s.runScheduledInspection(ctx, &job) })
	return nil
}

func (s *Service) runScheduledInspection(ctx context.Context, job *inspectionJob) {
	runCtx, cancel := context.WithTimeout(ctx, inspectionTimeout)
	proposals, runErr := s.runRegisteredInspection(runCtx, cancel, job)
	cancel()
	_ = s.persistInspection(ctx, job, proposals, runErr)
}

func settleScheduledInspection(tx domain.Transaction, run domain.ScheduleRun, in domain.Inspection) error {
	if run.InspectionID != in.ID || run.ID != in.ID {
		return domain.PreconditionFailed
	}
	switch in.State {
	case domain.InspectionSucceeded:
		return settleSchedule(tx, run, domain.ScheduleSucceeded, "")
	case domain.InspectionFailed:
		return settleSchedule(tx, run, domain.ScheduleFailed, in.Error)
	default:
		return domain.PreconditionFailed
	}
}

func recoverInspections(tx domain.Transaction) error {
	if err := tx.RecoverInspections(now()); err != nil {
		return err
	}
	runs, err := tx.RunningScheduledInspections()
	if err != nil {
		return err
	}
	for _, run := range runs {
		in, err := tx.Inspection(run.InspectionID)
		if err != nil {
			return err
		}
		if err := settleScheduledInspection(tx, run, in); err != nil {
			return err
		}
	}
	return nil
}
