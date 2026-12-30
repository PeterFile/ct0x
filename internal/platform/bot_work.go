package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

func (s *Service) BotWorkLog(ctx context.Context, id domain.ID, q domain.BotWorkQuery) (domain.Page[domain.BotWorkEntry], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.BotWorkEntry], error) {
		if _, err := r.Bot(id); err != nil {
			return domain.Page[domain.BotWorkEntry]{}, err
		}
		return r.BotWorkLog(id, q)
	})
}
