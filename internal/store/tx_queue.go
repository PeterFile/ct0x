package store

import (
	"cmp"
	"slices"
	"time"

	"agentworkspace/internal/domain"
)

const backgroundWakeupOffset = 5 * time.Second

var interactiveWakeupReasons = []string{"message", "task_input", "decision_answer", "discussion_reply"}

func wakeupOrderTime(w domain.Wakeup) time.Time {
	if slices.Contains(interactiveWakeupReasons, w.Reason) {
		return w.CreatedAt
	}
	return w.CreatedAt.Add(backgroundWakeupOffset)
}

func (r repository) WakeupQueue(n int, after domain.Wakeup) ([]domain.Wakeup, error) {
	n = limit(n)
	var queue []domain.Wakeup
	for _, lane := range []struct {
		operator string
		offset   time.Duration
	}{{" IN ", 0}, {" NOT IN ", backgroundWakeupOffset}} {
		from := after.CreatedAt
		if after.ID != "" {
			from = wakeupOrderTime(after).Add(-lane.offset)
		}
		args := []any{stamp(from), after.ID}
		for _, reason := range interactiveWakeupReasons {
			args = append(args, reason)
		}
		args = append(args, n)
		rows, err := readList(r, scanWakeup, wakeupSelect+` WHERE state='pending' AND (created_at,id)>(?,?)
			AND reason`+lane.operator+`(`+placeholders(len(interactiveWakeupReasons))+`)
			AND NOT EXISTS(SELECT 1 FROM turns t WHERE t.state IN `+activeRunStates+`
				AND (t.project_id,t.channel_id,t.thread_id,t.member_id) =
					(wakeups.project_id,wakeups.channel_id,wakeups.thread_id,wakeups.member_id))
			ORDER BY created_at,id LIMIT ?`, args...)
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
