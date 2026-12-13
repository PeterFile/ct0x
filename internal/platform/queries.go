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

func (s *Service) SubmissionReceipts(ctx context.Context, scope domain.Scope, ids []domain.ID) ([]domain.SubmissionReceipt, error) {
	return view(ctx, s, func(r domain.Reader) ([]domain.SubmissionReceipt, error) { return r.SubmissionReceipts(scope, ids) })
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
		p.EffectiveNetworkMode, err = policyNetworkMode(r, p)
		return p, err
	})
}
