package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

func (s *Service) PublishGrantedWorktreeForTest(ctx context.Context, project, attempt domain.ID, action domain.PublicationAction, m domain.Mutation, grant func(domain.Reader, domain.WorktreePublication) error) (domain.PublicationView, error) {
	return s.publishWorktree(ctx, project, attempt, domain.PublicationInput{Action: action}, m, &publicationGrant{check: grant})
}
