package store

import (
	_ "embed"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

//go:embed root_budget.sql
var rootBudgetSchemaSQL string

func (r repository) RootBudgetActivity(scope domain.Scope, delivery domain.ID) (domain.RootBudgetActivity, error) {
	return readOne(r, func(row scanner) (a domain.RootBudgetActivity, err error) {
		err = row.Scan(&a.ProjectID, &a.ChannelID, &a.DeliveryID, &a.RootMessageID, &a.ActorID, &a.RecipientID,
			&a.DiscussionHops, &a.DelegationDepth, &a.Directed)
		return
	}, `SELECT project_id,channel_id,delivery_id,root_message_id,actor_id,recipient_id,discussion_hops,delegation_depth,directed
		FROM root_budget_deliveries WHERE project_id=? AND channel_id=? AND delivery_id=?`,
		scope.ProjectID, scope.ChannelID, delivery)
}

func (r repository) InsertRootBudgetActivity(a domain.RootBudgetActivity) error {
	return r.change(`INSERT INTO root_budget_deliveries(delivery_id,project_id,channel_id,root_message_id,actor_id,recipient_id,
		discussion_hops,delegation_depth,directed) VALUES(?,?,?,?,?,?,?,?,?)`, domain.PreconditionFailed,
		a.DeliveryID, a.ProjectID, a.ChannelID, a.RootMessageID, a.ActorID, a.RecipientID,
		a.DiscussionHops, a.DelegationDepth, a.Directed)
}

func (r repository) RootBudgetRuntimeNotice(scope domain.Scope, root, notice domain.ID) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM audit_events
		WHERE entity_type='root_budget_notice' AND entity_id=? AND project_id=? AND channel_id=?
		AND actor_id=? AND event_type='runtime_exhausted' AND json_extract(payload_json,'$')=?)`,
		notice, scope.ProjectID, scope.ChannelID, domain.Platform, root)
}

func (r repository) ReservedSummaryDelivery(scope domain.Scope, wake, delivery domain.ID) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM audit_events
		WHERE entity_type='root_budget_summary' AND entity_id=? AND project_id=? AND channel_id=?
		AND actor_id=? AND event_type='runtime_reserved' AND json_extract(payload_json,'$')=?)`,
		wake, scope.ProjectID, scope.ChannelID, domain.Platform, delivery)
}

func (r repository) RootBudgetUsage(scope domain.Scope, root, actor, recipient domain.ID, at time.Time) (domain.RootBudgetUsage, error) {
	var usage domain.RootBudgetUsage
	row := r.tx.QueryRowContext(r.ctx, `SELECT COUNT(*),COUNT(CASE WHEN ?<>'' AND ?<>? AND
		((a.actor_id=? AND a.recipient_id=?) OR (a.actor_id=? AND a.recipient_id=?)) THEN 1 END)
		FROM root_budget_deliveries a
		LEFT JOIN wakeups w ON w.delivery_id=a.delivery_id AND w.project_id=a.project_id AND w.channel_id=a.channel_id
		WHERE a.project_id=? AND a.channel_id=? AND a.root_message_id=? AND a.directed=1
			AND COALESCE(w.state,'')<>'suppressed'
			AND NOT (w.state='settled' AND EXISTS(
				SELECT 1 FROM turn_wakeups tw JOIN turns t ON t.id=tw.turn_id WHERE tw.wakeup_id=w.id
			) AND NOT EXISTS(
				SELECT 1 FROM turn_wakeups tw JOIN turns t ON t.id=tw.turn_id WHERE tw.wakeup_id=w.id AND t.state<>'not_started'
			))`,
		actor, actor, recipient, actor, recipient, recipient, actor, scope.ProjectID, scope.ChannelID, root)
	if err := row.Scan(&usage.DirectedWakeups, &usage.PairWakeups); err != nil {
		return usage, err
	}
	rows, err := r.tx.QueryContext(r.ctx, `SELECT DISTINCT t.id,t.state,t.created_at,t.updated_at,
		CASE WHEN t.state IN ('unknown','failed_reconciled','aborted_after_crash') THEN `+confirmedExit+` END
		FROM root_budget_deliveries a JOIN wakeups w ON w.delivery_id=a.delivery_id
		JOIN turn_wakeups tw ON tw.wakeup_id=w.id JOIN turns t ON t.id=tw.turn_id
		WHERE a.project_id=? AND a.channel_id=? AND a.root_message_id=? AND t.state<>'not_started'`, scope.ProjectID, scope.ChannelID, root)
	if err != nil {
		return usage, err
	}
	defer rows.Close()
	for rows.Next() {
		var id domain.ID
		var state domain.RunState
		var start, end time.Time
		var exited *time.Time
		if err := rows.Scan(&id, &state, when(&start), when(&end), maybeWhen(&exited)); err != nil {
			return usage, err
		}
		usage.Turns++
		if scheduler.Active(state) && exited == nil {
			end = at
		} else {
			usage.FinishedTurns++
		}
		if exited != nil {
			end = *exited
		}
		usage.RunTime += max(0, end.Sub(start))
	}
	return usage, rows.Err()
}
