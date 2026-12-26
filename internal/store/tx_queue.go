package store

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const backgroundWakeupOffset = 5 * time.Second

var interactiveWakeupReasons = []string{"message", "task_input", "decision_answer", "discussion_reply"}

var wakeupQueueLanes = [...]struct {
	query  string
	offset time.Duration
}{
	{wakeupLaneQuery(" IN "), 0},
	{wakeupLaneQuery(" NOT IN "), backgroundWakeupOffset},
}

func wakeupLaneQuery(operator string) string {
	return wakeupSelect + ` WHERE state='pending' AND (created_at,id)>(?,?) AND (not_before IS NULL OR not_before<=?)
		AND reason` + operator + `('` + strings.Join(interactiveWakeupReasons, "','") + `')`
}

const readyWakeupScopes = ` AND ((project_id,channel_id,member_id) IN (
	SELECT project_id,channel_id,id FROM channel_members WHERE provider_id IN (SELECT value FROM json_each(?))`

const modelWakeupScopes = ` OR (model <> '' AND provider_id IN (SELECT value FROM json_each(?)))`

const pendingDelegationHandover = `wakeups.reason='delegation_report' AND EXISTS(SELECT 1 ` + decisionFrom + `
	WHERE d.kind='handover' AND d.project_id=wakeups.project_id AND d.channel_id=wakeups.channel_id
		AND d.task_id=wakeups.task_id AND d.assignment_id=wakeups.assignment_id AND ` + pendingDecisionFilter + `)`

func (r repository) DelegationHandoverPending(id domain.ID) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM wakeups WHERE id=? AND `+pendingDelegationHandover+`)`, id, nowUTC())
}

var wakeupLaneTail = ` AND ` + activeQueueScope("wakeups") + `
	AND (wakeups.task_id IS NULL OR NOT EXISTS (
		SELECT 1 FROM task_executor_switches x WHERE x.assignment_id=wakeups.assignment_id AND x.member_id=wakeups.member_id
			AND x.status='ready' AND x.delivery_id<>'' AND x.wakeup_id<>wakeups.id))
	AND NOT (` + pendingDelegationHandover + `)
	AND (wakeups.reason NOT LIKE 'delegation:%' OR NOT EXISTS(
		SELECT 1 FROM task_work_delegations d
		JOIN tasks t ON t.id=d.task_id AND t.revision=d.task_revision AND t.status='open'
		JOIN assignments a ON a.id=d.assignment_id AND a.status='active'
		JOIN mandates m ON m.id=d.mandate_id AND m.status='active' AND m.authority_generation=d.authority_generation
		WHERE d.delivery_id=wakeups.delivery_id AND ` + waitingDelegation + `))
	AND (wakeups.reason<>'task_input' OR NOT EXISTS(SELECT 1 FROM wakeups seed
		WHERE seed.project_id=wakeups.project_id AND seed.channel_id=wakeups.channel_id AND seed.task_id=wakeups.task_id
			AND seed.assignment_id=wakeups.assignment_id AND seed.member_id=wakeups.member_id
			AND seed.reason='authorized_work' AND seed.state='pending'))
	AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.id=wakeups.task_id AND t.status='open' AND (
		(` + taskPauseEvent + `)='pause_requested' OR
		(` + taskDependenciesWaiting + ` AND EXISTS(SELECT 1 FROM assignments a WHERE a.id=wakeups.assignment_id AND a.status='active'))))
	AND NOT EXISTS(SELECT 1 FROM turns t WHERE t.state IN ` + activeRunStates + `
	AND (t.project_id,t.channel_id,t.member_id) =
		(wakeups.project_id,wakeups.channel_id,wakeups.member_id) AND t.task_id IS wakeups.task_id)
	ORDER BY created_at,id LIMIT ?`

func activeQueueScope(table string) string {
	return `EXISTS(SELECT 1 FROM projects p JOIN channels c ON c.project_id=p.id
		WHERE c.project_id=` + table + `.project_id AND c.id=` + table + `.channel_id
		AND p.archived_at IS NULL AND c.archived_at IS NULL)`
}

func wakeupOrderTime(w domain.Wakeup) time.Time {
	if slices.Contains(interactiveWakeupReasons, w.Reason) {
		return w.CreatedAt
	}
	return w.CreatedAt.Add(backgroundWakeupOffset)
}

func (r repository) WakeupQueue(n int, after domain.Wakeup, providers ...domain.WakeupProvider) ([]domain.Wakeup, error) {
	n = limit(n)
	var readyIDs, modelIDs []string
	for _, provider := range providers {
		if provider.RequiresModel {
			modelIDs = append(modelIDs, provider.ID)
		} else {
			readyIDs = append(readyIDs, provider.ID)
		}
	}
	ready, models := jsonArray(readyIDs), jsonArray(modelIDs)
	var queue []domain.Wakeup
	for _, lane := range wakeupQueueLanes {
		from := after.CreatedAt
		if after.ID != "" {
			from = wakeupOrderTime(after).Add(-lane.offset)
		}
		query := lane.query
		args := []any{stamp(from), after.ID, nowUTC()}
		if len(providers) != 0 {
			query += readyWakeupScopes
			args = append(args, ready)
			if len(modelIDs) != 0 {
				query += modelWakeupScopes
				args = append(args, models)
			}
			query += `) OR (wakeups.task_id IS NOT NULL AND EXISTS (SELECT 1 FROM task_executor_switches x
				WHERE x.assignment_id=wakeups.assignment_id AND x.member_id=wakeups.member_id AND x.status IN ('ready','applied'))))`
		}
		rows, err := readList(r, scanWakeup, query+wakeupLaneTail, append(args, nowUTC(), n)...)
		if err != nil {
			return nil, err
		}
		queue = append(queue, rows...)
	}
	slices.SortFunc(queue, func(a, b domain.Wakeup) int {
		if order := wakeupOrderTime(a).Compare(wakeupOrderTime(b)); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return queue[:min(n, len(queue))], nil
}

func (r repository) PendingChatWakeups(s domain.Scope, member domain.ID, n int) ([]domain.Wakeup, error) {
	return readList(r, scanWakeup, wakeupSelect+`
		WHERE project_id=? AND channel_id=? AND member_id=? AND task_id IS NULL AND state='pending'
		AND (not_before IS NULL OR not_before<=?)
		ORDER BY (SELECT m.sequence FROM deliveries d JOIN messages m ON m.id=d.message_id
			WHERE d.id=wakeups.delivery_id),id LIMIT ?`, s.ProjectID, s.ChannelID, member, nowUTC(), limit(n))
}

func (r repository) TurnWakeups(turn domain.ID) ([]domain.Wakeup, error) {
	return readList(r, scanWakeup, wakeupSelect+`
		WHERE id IN (SELECT wakeup_id FROM turn_wakeups WHERE turn_id=?1)
		ORDER BY (SELECT ordinal FROM turn_wakeups WHERE turn_id=?1 AND wakeup_id=wakeups.id)`, turn)
}

func (r repository) TurnHasAdditionalInput(turn domain.ID) (bool, error) {
	var more bool
	err := r.tx.QueryRowContext(r.ctx, `SELECT EXISTS(SELECT 1 FROM turn_wakeups WHERE turn_id=?1 AND ordinal>0)
		OR EXISTS(SELECT 1 FROM message_steers WHERE turn_id=?1 AND state<>'rejected')`, turn).Scan(&more)
	return more, err
}

func (r repository) InsertTurnWakeup(turn, wake domain.ID) error {
	return r.change(`INSERT INTO turn_wakeups(turn_id,wakeup_id,ordinal)
		SELECT id,?,(SELECT COALESCE(MAX(ordinal),-1)+1 FROM turn_wakeups WHERE turn_id=turns.id)
		FROM turns WHERE id=? AND state='starting'`, domain.PreconditionFailed, wake, turn)
}
