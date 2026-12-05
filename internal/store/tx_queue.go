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
	return wakeupSelect + ` WHERE state='pending' AND (created_at,id)>(?,?)
		AND reason` + operator + `('` + strings.Join(interactiveWakeupReasons, "','") + `')`
}

const readyWakeupScopes = ` AND (project_id,channel_id,member_id) IN (
	SELECT project_id,channel_id,id FROM channel_members WHERE provider_id IN (SELECT value FROM json_each(?))`

const modelWakeupScopes = ` OR (model <> '' AND provider_id IN (SELECT value FROM json_each(?)))`

var wakeupLaneTail = ` AND ` + activeQueueScope("wakeups") + ` AND NOT EXISTS(SELECT 1 FROM turns t WHERE t.state IN ` + activeRunStates + `
	AND (t.project_id,t.channel_id,t.thread_id,t.member_id) =
		(wakeups.project_id,wakeups.channel_id,wakeups.thread_id,wakeups.member_id))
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
		args := []any{stamp(from), after.ID}
		if len(providers) != 0 {
			query += readyWakeupScopes
			args = append(args, ready)
			if len(modelIDs) != 0 {
				query += modelWakeupScopes
				args = append(args, models)
			}
			query += ")"
		}
		rows, err := readList(r, scanWakeup, query+wakeupLaneTail, append(args, n)...)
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
