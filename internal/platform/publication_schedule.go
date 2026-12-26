package platform

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"agentworkspace/internal/domain"
)

const publicationConcurrency = 4

type publicationSlot struct {
	task       domain.ID
	repository domain.ID
}

type publicationJob struct {
	domain.PublicationAuthority
	Target domain.PublicationTarget
	index  int
}

func (j publicationJob) slot() publicationSlot {
	return publicationSlot{j.TaskID, j.Target.RepositoryID}
}

func (j publicationJob) matches(current domain.PublicationRequest) bool {
	return j.State == domain.PublicationReady && j.PublicationAuthority == current.PublicationAuthority &&
		j.index >= 0 && j.index < len(current.Targets) && j.Target == current.Targets[j.index] && j.Target.Result == ""
}

func (s *Service) schedulePublications(ctx context.Context) {
	type completion struct {
		job publicationJob
		err error
	}
	retry := time.NewTicker(30 * time.Second)
	defer retry.Stop()
	running := make(map[publicationSlot]bool)
	deferred := make(map[publicationSlot]domain.ID)
	done := make(chan completion, publicationConcurrency)
	var workers sync.WaitGroup
	defer workers.Wait()
	for ctx.Err() == nil {
		if len(running) < publicationConcurrency {
			jobs, err := view(ctx, s, func(r domain.Reader) ([]publicationJob, error) {
				return availablePublications(r, running, deferred)
			})
			if err != nil && ctx.Err() == nil {
				slog.Warn("无法读取任务发布请求，稍后将核对原记录")
			}
			for _, job := range jobs {
				running[job.slot()] = true
				workers.Go(func() {
					done <- completion{job, s.runPublicationRequest(ctx, job)}
				})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-retry.C:
			clear(deferred)
		case <-s.publicationWake:
		case result := <-done:
			delete(running, result.job.slot())
			if result.err != nil && ctx.Err() == nil {
				deferred[result.job.slot()] = result.job.SourceMessageID
				slog.Warn("无法处理任务发布请求，稍后将核对原记录")
			}
		}
	}
}

func availablePublications(r domain.Reader, running map[publicationSlot]bool, deferred map[publicationSlot]domain.ID) ([]publicationJob, error) {
	var jobs, second []publicationJob
	counts := make(map[domain.ID]int)
	for slot := range running {
		counts[slot.task]++
	}
	var after domain.ID
	for {
		requests, err := r.ReadyPublicationRequests(after)
		if err != nil {
			return nil, err
		}
		if len(requests) == 0 {
			break
		}
		for _, q := range requests {
			if q.SourceMessageID <= after {
				return nil, domain.Invalid
			}
			after = q.SourceMessageID
			for i, target := range q.Targets {
				if counts[q.TaskID] >= 2 {
					break
				}
				job := publicationJob{q.PublicationAuthority, target, i}
				if target.Result != "" || running[job.slot()] || deferred[job.slot()] == q.SourceMessageID {
					continue
				}
				counts[q.TaskID]++
				if counts[q.TaskID] == 1 {
					jobs = append(jobs, job)
					if len(jobs)+len(running) == publicationConcurrency {
						return jobs, nil
					}
				} else if len(second) < publicationConcurrency {
					second = append(second, job)
				}
			}
		}
	}
	return append(jobs, second[:min(len(second), publicationConcurrency-len(running)-len(jobs))]...), nil
}
