package httpapi

import (
	"time"

	"agentworkspace/internal/domain"
)

func usageRoute(s domain.Service) Route {
	const fields = pageFields + " " + scopeFields + " task_id member_id session_id run_id account_id model from to summary timezone agent_id provider_id"
	return read("/api/v1/me/usage", fields, func(q request) (any, error) {
		for _, field := range []string{"task_id", "session_id", "run_id", "member_id", "account_id", "agent_id", "provider_id"} {
			if q.query.Has(field) && (q.query.Get(field) == "" || !bounded(q.query.Get(field), 256)) {
				return nil, domain.Invalid
			}
		}
		filter := domain.UsageQuery{Scope: q.scope, PageQuery: q.page,
			AccountID: domain.ID(q.query.Get("account_id")),
			TaskID:    domain.ID(q.query.Get("task_id")), MemberID: domain.ID(q.query.Get("member_id")),
			SessionID: domain.ID(q.query.Get("session_id")), RunID: domain.ID(q.query.Get("run_id")), Model: q.query.Get("model"),
			MissingModel: q.query.Has("model") && q.query.Get("model") == "",
			Summary:      domain.UsageDimension(q.query.Get("summary")), AgentID: q.query.Get("agent_id"),
			ProviderID: q.query.Get("provider_id"), Location: time.Local}
		if q.query.Has("summary") {
			if filter.Summary == "" || q.query.Has("limit") || q.query.Has("before") || q.query.Has("from") != q.query.Has("to") {
				return nil, domain.Invalid
			}
			if q.query.Has("timezone") {
				zone := q.query.Get("timezone")
				location, err := time.LoadLocation(zone)
				if err != nil || zone == "" || zone == "Local" {
					return nil, domain.Invalid
				}
				filter.Location = location
			}
		} else if q.query.Has("timezone") || q.query.Has("agent_id") || q.query.Has("provider_id") {
			return nil, domain.Invalid
		}
		for field, target := range map[string]*time.Time{"from": &filter.From, "to": &filter.To} {
			if q.query.Has(field) {
				value, err := time.ParseInLocation(time.DateOnly, q.query.Get(field), filter.Location)
				if err != nil || value.IsZero() {
					return nil, domain.Invalid
				}
				*target = value
			}
		}
		report, err := s.Usage(q.ctx, filter)
		if filter.Summary != "" {
			return report.UsageSummaryReport, err
		}
		return report, err
	})
}
