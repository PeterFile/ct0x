package httpapi

import (
	"time"

	"agentworkspace/internal/domain"
)

func usageRoute(s domain.Service) Route {
	return read("/api/v1/me/usage", pageFields+" "+scopeFields+" task_id member_id session_id run_id account_id model from to", func(q request) (domain.UsageReport, error) {
		for _, field := range []string{"task_id", "session_id", "run_id", "member_id", "account_id"} {
			if q.query.Has(field) && (q.query.Get(field) == "" || !bounded(q.query.Get(field), 256)) {
				return domain.UsageReport{}, domain.Invalid
			}
		}
		filter := domain.UsageQuery{Scope: q.scope, PageQuery: q.page,
			AccountID: domain.ID(q.query.Get("account_id")),
			TaskID:    domain.ID(q.query.Get("task_id")), MemberID: domain.ID(q.query.Get("member_id")),
			SessionID: domain.ID(q.query.Get("session_id")), RunID: domain.ID(q.query.Get("run_id")), Model: q.query.Get("model"),
			MissingModel: q.query.Has("model") && q.query.Get("model") == ""}
		for field, target := range map[string]*time.Time{"from": &filter.From, "to": &filter.To} {
			if q.query.Has(field) {
				value, err := time.ParseInLocation(time.DateOnly, q.query.Get(field), time.Local)
				if err != nil || value.IsZero() {
					return domain.UsageReport{}, domain.Invalid
				}
				*target = value
			}
		}
		return s.Usage(q.ctx, filter)
	})
}
