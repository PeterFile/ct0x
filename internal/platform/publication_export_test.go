package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

func (s *Service) PublishGrantedWorktreeForTest(ctx context.Context, project, attempt domain.ID, action domain.PublicationAction, m domain.Mutation, grant func(domain.Reader, domain.WorktreePublication) error) (domain.PublicationView, error) {
	return s.publishWorktree(ctx, project, attempt, domain.PublicationInput{Action: action}, m, &publicationGrant{check: grant})
}

func (s *Service) RunPublicationRequestForTest(ctx context.Context, scope domain.Scope, message domain.ID) error {
	q, err := view(ctx, s, func(r domain.Reader) (domain.PublicationRequest, error) {
		return r.PublicationRequest(scope, message)
	})
	if err != nil {
		return err
	}
	if q.State != domain.PublicationReady || len(q.Targets) != 1 || q.Targets[0].Result != "" {
		return domain.Invalid
	}
	return s.runPublicationRequest(ctx, publicationJob{q.PublicationAuthority, q.Targets[0], 0})
}
