package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

func (s *Service) AdvanceMessageRouteForTest(ctx context.Context, scope domain.Scope, id domain.ID) error {
	intent, err := view(ctx, s, func(r domain.Reader) (domain.DispatchIntent, error) {
		return r.LatestMessageDispatch(scope, id)
	})
	if err != nil {
		return err
	}
	return s.routeUserMessage(ctx, intent)
}
