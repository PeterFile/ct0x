package platform

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"agentworkspace/internal/domain"
)

type nativeCapabilityPreparation struct {
	selection domain.ProviderSelection
	checkedAt time.Time
	cancel    context.CancelFunc
	done      chan struct{}
}

func (p nativeCapabilityPreparation) running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (s *Service) scheduleNativeCapabilityPreparations(ctx context.Context, jobs map[string]nativeCapabilityPreparation) {
	preparer, ok := s.provider.(domain.NativeCapabilityPreparer)
	if !ok || ctx.Err() != nil {
		return
	}
	s.probeMu.Lock()
	statuses := append([]domain.ProviderStatus(nil), s.providers...)
	s.probeMu.Unlock()
	for _, status := range statuses {
		selection := status.Selection()
		previous, exists := jobs[status.ID]
		if status.Install != domain.InstallPresent || !selection.Bound() || status.NativeExecution == nil || !status.NativeExecution.Pending {
			if exists {
				previous.cancel()
				delete(jobs, status.ID)
			}
			continue
		}
		if exists && previous.selection == selection && (previous.checkedAt.Equal(status.CheckedAt) || previous.running()) {
			continue
		}
		if exists {
			previous.cancel()
		}
		work, cancel := context.WithCancel(ctx)
		job := nativeCapabilityPreparation{selection: selection, checkedAt: status.CheckedAt, cancel: cancel, done: make(chan struct{})}
		jobs[status.ID] = job
		s.wg.Go(func() {
			defer close(job.done)
			defer cancel()
			if err := s.prepareNativeCapability(work, selection, preparer); err != nil && !errors.Is(err, domain.Conflict) && work.Err() == nil {
				slog.Warn("原生执行能力检测未完成", "provider", selection.ID, "error", err)
			}
		})
	}
}

func pendingNativeCapability(tx domain.Reader, selection domain.ProviderSelection) (domain.ProviderStatus, domain.ProviderChoice, error) {
	status, err := tx.ProviderObservation(selection.ID)
	if err != nil {
		return domain.ProviderStatus{}, domain.ProviderChoice{}, err
	}
	if status.Install != domain.InstallPresent || status.Selection() != selection || status.NativeExecution == nil || !status.NativeExecution.Pending {
		return domain.ProviderStatus{}, domain.ProviderChoice{}, domain.Conflict
	}
	choices, err := tx.ProviderChoices()
	return status, choices[selection.ID], err
}

func (s *Service) prepareNativeCapability(ctx context.Context, selection domain.ProviderSelection, preparer domain.NativeCapabilityPreparer) error {
	choice, err := view(ctx, s, func(tx domain.Reader) (domain.ProviderChoice, error) {
		_, choice, err := pendingNativeCapability(tx, selection)
		return choice, err
	})
	if err != nil {
		return err
	}
	result, err := preparer.PrepareNativeCapability(ctx, selection)
	if err != nil || result == nil {
		return err
	}
	return s.publishNativeCapability(ctx, selection, choice, *result)
}

func (s *Service) publishNativeCapability(ctx context.Context, selection domain.ProviderSelection, choice domain.ProviderChoice, result domain.NativeExecutionReadiness) error {
	if result.Pending {
		return domain.Invalid
	}
	s.reprobeMu.Lock()
	defer s.reprobeMu.Unlock()
	var observation domain.ProviderStatus
	if err := s.db.Update(ctx, func(tx domain.Transaction) error {
		status, currentChoice, err := pendingNativeCapability(tx, selection)
		if err != nil {
			return err
		}
		if currentChoice != choice {
			return domain.Conflict
		}
		snapshot, err := tx.ProviderSnapshot(selection)
		if err != nil {
			return err
		}
		status.NativeExecution, snapshot.NativeExecution = &result, &result
		if err := tx.SaveProviderObservation(status); err != nil {
			return err
		}
		if err := tx.SaveProviderSnapshot(snapshot); err != nil {
			return err
		}
		observation = status
		return nil
	}); err != nil {
		return err
	}
	s.probeMu.Lock()
	s.setProviderStatusLocked(observation)
	s.probeMu.Unlock()
	s.events.Publish(domain.Event{Type: domain.EventProvider, EntityID: domain.ID(selection.ID), At: now()})
	s.wakeScheduler()
	return nil
}
