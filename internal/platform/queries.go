package platform

import (
	"agentworkspace/internal/domain"
	"context"
	"errors"
)

func (s *Service) Workspace(ctx context.Context) (domain.Workspace, error) {
	return view(ctx, s, func(r domain.Reader) (domain.Workspace, error) { return r.Workspace() })
}

func (s *Service) Projects(ctx context.Context, q domain.PageQuery) (domain.Page[domain.Project], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Project], error) { return r.Projects(q) })
}

func (s *Service) Project(ctx context.Context, id domain.ID) (domain.Project, error) {
	return view(ctx, s, func(r domain.Reader) (domain.Project, error) { return r.Project(id) })
}

func (s *Service) Channels(ctx context.Context, project domain.ID, q domain.PageQuery) (domain.Page[domain.Channel], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Channel], error) { return r.Channels(project, q) })
}

func (s *Service) Channel(ctx context.Context, scope domain.Scope) (domain.Channel, error) {
	return view(ctx, s, func(r domain.Reader) (domain.Channel, error) { return r.Channel(scope) })
}

func (s *Service) ChannelByName(ctx context.Context, project domain.ID, name string) (domain.Channel, error) {
	return view(ctx, s, func(r domain.Reader) (domain.Channel, error) { return r.ChannelByName(project, name) })
}

func (s *Service) Profiles(ctx context.Context, q domain.PageQuery) (domain.Page[domain.AgentProfile], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.AgentProfile], error) { return r.Profiles(q) })
}

func (s *Service) Members(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Member], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Member], error) { return r.Members(scope, q) })
}

func (s *Service) MemberDirectory(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Member], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Member], error) { return r.MemberDirectory(scope, q) })
}

func (s *Service) MemberWork(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.MemberWorkItem], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.MemberWorkItem], error) {
		if _, err := r.Member(scope, id); err != nil {
			return domain.Page[domain.MemberWorkItem]{}, err
		}
		return r.MemberWork(scope, id, q)
	})
}

func (s *Service) History(ctx context.Context, scope domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	q.IncludeReplySteps = true
	page, err := view(ctx, s, func(r domain.Reader) (domain.Page[domain.Message], error) { return r.History(scope, q) })
	for i := range page.Items {
		displayOwnerAnnouncement(&page.Items[i])
	}
	return page, err
}

func (s *Service) Sessions(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Session], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Session], error) { return r.Sessions(scope, q) })
}

func (s *Service) Tasks(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Task], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Task], error) {
		page, err := r.Tasks(scope, q)
		if err != nil || len(page.Items) == 0 {
			return page, err
		}
		ids := make([]domain.ID, len(page.Items))
		for i, task := range page.Items {
			ids[i] = task.ID
		}
		previews, err := r.SubareaPreviews(scope, ids)
		for i := range page.Items {
			page.Items[i].Preview = previews[page.Items[i].ID]
		}
		return page, err
	})
}

func (s *Service) Task(ctx context.Context, scope domain.Scope, id domain.ID) (domain.TaskDetails, error) {
	return view(ctx, s, func(r domain.Reader) (domain.TaskDetails, error) {
		task, err := r.TaskView(scope, id)
		if err == nil {
			task.Activity, err = r.TaskActivity(scope, id)
		}
		if err != nil || !task.Startable {
			return task, err
		}
		if _, err = taskAuthority(r, scope, task); err == nil {
			err = checkAttemptRoot(r, scope, task)
		}
		if errors.Is(err, domain.Forbidden) || errors.Is(err, domain.PreconditionFailed) || errors.Is(err, domain.NotFound) {
			task.Startable = false
			task.RetryExecutorSwitch = nil
			return task, nil
		}
		return task, err
	})
}

func (s *Service) Attempts(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.Attempt], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Attempt], error) { return r.Attempts(scope, id, q) })
}

func (s *Service) WorkInputs(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.TaskWorkInput], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.TaskWorkInput], error) { return r.WorkInputs(scope, id, q) })
}

func (s *Service) Experiences(ctx context.Context, scope domain.Scope, component string, q domain.PageQuery) (domain.Page[domain.ProjectExperience], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.ProjectExperience], error) {
		page, err := r.Experiences(scope, component, q)
		if err != nil || len(page.Items) == 0 {
			return page, err
		}
		ids := make([]domain.ID, len(page.Items))
		for i, item := range page.Items {
			ids[i] = item.ID
		}
		sources, err := r.ExperienceMemorySources(ids)
		if err != nil {
			return domain.Page[domain.ProjectExperience]{}, err
		}
		for i, item := range page.Items {
			if source, ok := sources[item.ID]; ok {
				page.Items[i].MemorySource = &source
			}
		}
		return page, nil
	})
}

func (s *Service) Skills(ctx context.Context, scope domain.Scope, search string, q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.SkillSnapshot], error) {
		return r.AvailableSkills(scope, search, q)
	})
}

func (s *Service) Skill(ctx context.Context, scope domain.Scope, id domain.ID) (domain.SkillSnapshot, error) {
	return view(ctx, s, func(r domain.Reader) (domain.SkillSnapshot, error) { return r.Skill(scope, id) })
}

func (s *Service) PendingDecisions(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Decision], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Decision], error) {
		page, err := r.PendingDecisions(scope, q)
		if err == nil {
			s.showNativeOperations(r, page.Items)
		}
		return page, err
	})
}

func (s *Service) DirectDecisions(ctx context.Context, chat domain.ID, q domain.PageQuery) (domain.Page[domain.Decision], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Decision], error) {
		c, err := s.readableDirectChat(r, chat)
		if err != nil {
			return domain.Page[domain.Decision]{}, err
		}
		page, err := r.DirectDecisions(chat, q)
		if err == nil && !c.ReadOnly {
			s.showNativeOperations(r, page.Items)
		}
		return page, err
	})
}

func (s *Service) showNativeOperations(r domain.Reader, items []domain.Decision) {
	for i, d := range items {
		if d.Status != domain.DecisionOpen || !d.Question.Permission {
			continue
		}
		if d.DirectChatID != "" {
			if q, err := s.activeDirectQuestion(r, d); err == nil {
				items[i].Question.Facts = q.operation
			}
		} else if active, ok := s.nativeQuestions.Load(d.ID); ok {
			items[i].Question.Facts = active.(*nativeQuestion).operation
		}
	}
}

func (s *Service) UnknownAttempts(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.UnknownAttempt], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.UnknownAttempt], error) { return r.UnknownAttempts(scope, q) })
}

func (s *Service) SessionLogs(ctx context.Context, query domain.SessionLogQuery) (domain.Page[domain.SessionLog], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.SessionLog], error) { return r.SessionLogs(query) })
}

func (s *Service) AgentRuns(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.AgentRun], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.AgentRun], error) { return r.AgentRuns(scope, id, q) })
}

func (s *Service) AgentRun(ctx context.Context, id domain.ID) (domain.AgentRun, error) {
	run, err := view(ctx, s, func(r domain.Reader) (domain.AgentRun, error) { return r.AgentRun(id) })
	if err == nil && (run.State == domain.RunStarting || run.State == domain.RunRunning || run.State == domain.RunCancelRequested) {
		var attempt domain.ID
		if run.Attempt != nil {
			attempt = run.Attempt.ID
		}
		activity := s.events.LiveActivity(run.Scope, run.ID, run.MemberID, attempt)
		run.ActiveTools, run.ActiveToolsCropped = activity.Tools, activity.ToolsCropped
		run.ActivePhases, run.ActivePhasesCropped = activity.Phases, activity.PhasesCropped
	}
	return run, err
}

func (s *Service) AgentRunTrace(ctx context.Context, id domain.ID) (domain.RunTrace, error) {
	return view(ctx, s, func(r domain.Reader) (domain.RunTrace, error) { return r.AgentRunTrace(id) })
}

func (s *Service) AgentRunActivity(ctx context.Context, id domain.ID, q domain.PageQuery) (domain.RunActivity, error) {
	return view(ctx, s, func(r domain.Reader) (domain.RunActivity, error) { return r.AgentRunActivity(id, q) })
}

func (s *Service) Policy(ctx context.Context, scope domain.Scope) (domain.Policy, error) {
	return view(ctx, s, func(r domain.Reader) (domain.Policy, error) {
		p, err := policy(r, scope)
		if err != nil {
			return p, err
		}
		return p, err
	})
}
