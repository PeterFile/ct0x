package platform

import (
	"agentworkspace/internal/domain"
	"context"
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

func (s *Service) Threads(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Thread], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Thread], error) { return r.Threads(scope, q) })
}

func (s *Service) History(ctx context.Context, scope domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Message], error) { return r.History(scope, q) })
}

func (s *Service) Grants(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.WorkspaceGrant], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.WorkspaceGrant], error) { return r.Grants(scope, q) })
}

func (s *Service) Sessions(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Session], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Session], error) { return r.Sessions(scope, q) })
}

func (s *Service) Tasks(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Task], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Task], error) { return r.Tasks(scope, q) })
}

func (s *Service) Task(ctx context.Context, scope domain.Scope, id domain.ID) (domain.TaskDetails, error) {
	return view(ctx, s, func(r domain.Reader) (domain.TaskDetails, error) { return r.Task(scope, id) })
}

func (s *Service) Attempts(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.Attempt], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Attempt], error) { return r.Attempts(scope, id, q) })
}

func (s *Service) WorkInputs(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.TaskWorkInput], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.TaskWorkInput], error) { return r.WorkInputs(scope, id, q) })
}

func (s *Service) Submissions(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.Submission], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Submission], error) { return r.Submissions(scope, id, q) })
}

func (s *Service) Verifications(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.Verification], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Verification], error) { return r.Verifications(scope, id, q) })
}

func (s *Service) Reviews(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.Review], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Review], error) { return r.Reviews(scope, id, q) })
}

func (s *Service) Artifacts(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Artifact], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Artifact], error) { return r.Artifacts(scope, q) })
}

func (s *Service) ArtifactVersions(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.ArtifactVersion], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.ArtifactVersion], error) {
		return r.ArtifactVersions(scope, id, q)
	})
}

func (s *Service) Experiences(ctx context.Context, scope domain.Scope, component string, q domain.PageQuery) (domain.Page[domain.ProjectExperience], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.ProjectExperience], error) {
		return r.Experiences(scope, component, q)
	})
}

func (s *Service) Skills(ctx context.Context, scope domain.Scope, search string, q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.SkillSnapshot], error) { return r.Skills(scope, search, q) })
}

func (s *Service) Skill(ctx context.Context, scope domain.Scope, id domain.ID) (domain.SkillSnapshot, error) {
	return view(ctx, s, func(r domain.Reader) (domain.SkillSnapshot, error) { return r.Skill(scope, id) })
}

func (s *Service) PendingDecisions(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Decision], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Decision], error) { return r.PendingDecisions(scope, q) })
}

func (s *Service) UnknownAttempts(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.UnknownAttempt], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.UnknownAttempt], error) { return r.UnknownAttempts(scope, q) })
}

func (s *Service) AgentRuns(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.AgentRun], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.AgentRun], error) { return r.AgentRuns(scope, id, q) })
}

func (s *Service) AgentRun(ctx context.Context, id domain.ID) (domain.AgentRun, error) {
	return view(ctx, s, func(r domain.Reader) (domain.AgentRun, error) { return r.AgentRun(id) })
}

func (s *Service) AgentRunActivity(ctx context.Context, id domain.ID, q domain.PageQuery) (domain.RunActivity, error) {
	return view(ctx, s, func(r domain.Reader) (domain.RunActivity, error) { return r.AgentRunActivity(id, q) })
}

func (s *Service) ThreadState(ctx context.Context, scope domain.Scope) ([]domain.ThreadFact, error) {
	return view(ctx, s, func(r domain.Reader) ([]domain.ThreadFact, error) {
		out := []domain.ThreadFact{}
		scopes := []domain.Scope{scope}
		if scope.ThreadID == "" {
			scopes = nil
			for q := (domain.PageQuery{Limit: 100}); ; {
				page, err := r.Threads(scope, q)
				if err != nil {
					return nil, err
				}
				for _, thread := range page.Items {
					ts := scope
					ts.ThreadID = thread.ID
					scopes = append(scopes, ts)
				}
				if page.NextCursor == "" {
					break
				}
				q.Before = page.NextCursor
			}
		}
		for _, scope := range scopes {
			facts, err := r.ThreadState(scope, "")
			if err != nil {
				return nil, err
			}
			out = append(out, facts...)
			tasks, err := r.ThreadTasks(scope)
			if err != nil {
				return nil, err
			}
			for _, task := range tasks {
				if task.Status == domain.TaskCancelled {
					continue
				}
				facts, err := r.ThreadState(scope, task.ID)
				if err != nil {
					return nil, err
				}
				out = append(out, facts...)
			}
		}
		return out, nil
	})
}

func (s *Service) Policy(ctx context.Context, scope domain.Scope) (domain.Policy, error) {
	return view(ctx, s, func(r domain.Reader) (domain.Policy, error) {
		if err := validatePolicyScope(r, scope); err != nil {
			return domain.Policy{}, err
		}
		p, err := policy(r, scope)
		if err != nil {
			return p, err
		}
		p.EffectiveNetworkMode, err = policyNetworkMode(r, p)
		return p, err
	})
}
