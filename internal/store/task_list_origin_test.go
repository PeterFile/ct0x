package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestTasksListPopulatesOriginMessageID(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s, at := f.scope, f.at
	revokedAt := at.Add(2 * time.Minute)
	cancelledAt := at.Add(3 * time.Minute)

	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{
			"msg-active", "msg-old", "msg-new",
			"msg-active-low", "msg-revoked-high",
			"msg-fallback", "msg-rev-1", "msg-rev-2",
		} {
			_, err := tx.InsertMessage(f.message(id))
			requireOK(t, err)
		}

		saveTask := func(id domain.ID, offset time.Duration, status domain.TaskStatus) {
			task := domain.Task{
				ID: id, ProjectID: s.ProjectID, ChannelID: s.ChannelID,
				TaskInput: domain.TaskInput{Title: string(id), AssigneeMemberID: "owner", Kind: domain.GeneralTask},
				Status:    status, Revision: 1, CreatedAt: at.Add(offset),
			}
			if status == domain.TaskCancelled {
				task.CancelledAt = &cancelledAt
			}
			requireOK(t, tx.SaveTask(task))
		}
		saveMandate := func(id, taskID, origin domain.ID, gen int64, status domain.MandateStatus) {
			m := domain.Mandate{
				ID: id, Scope: s, TaskID: taskID, TaskRevision: 1, AuthorityGeneration: gen,
				AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1, OriginMessageID: origin,
				Objective: string(taskID), AssigneeMemberID: "owner", Status: status, CreatedAt: at,
			}
			if status == domain.MandateRevoked {
				m.RevokedAt = &revokedAt
			}
			requireOK(t, tx.InsertMandate(m))
		}

		saveTask("active-only", 0, domain.TaskOpen)
		saveMandate("m-active-1", "active-only", "msg-active", 1, domain.MandateActive)

		saveTask("active-over-superseded", time.Second, domain.TaskOpen)
		saveMandate("m-sup-1", "active-over-superseded", "msg-old", 1, domain.MandateSuperseded)
		saveMandate("m-sup-2", "active-over-superseded", "msg-new", 2, domain.MandateActive)

		saveTask("active-over-higher-revoked", 2*time.Second, domain.TaskOpen)
		saveMandate("m-mix-1", "active-over-higher-revoked", "msg-active-low", 1, domain.MandateActive)
		saveMandate("m-mix-2", "active-over-higher-revoked", "msg-revoked-high", 2, domain.MandateRevoked)

		saveTask("active-empty-origin", 3*time.Second, domain.TaskOpen)
		saveMandate("m-empty-1", "active-empty-origin", "msg-fallback", 1, domain.MandateSuperseded)
		saveMandate("m-empty-2", "active-empty-origin", "", 2, domain.MandateActive)

		saveTask("revoked-cancelled", 4*time.Second, domain.TaskCancelled)
		saveMandate("m-rev-1", "revoked-cancelled", "msg-rev-1", 1, domain.MandateRevoked)
		saveMandate("m-rev-2", "revoked-cancelled", "msg-rev-2", 2, domain.MandateRevoked)

		saveTask("no-mandate", 5*time.Second, domain.TaskOpen)
		return nil
	}))

	want := map[domain.ID]domain.ID{
		"active-only":                "msg-active",
		"active-over-superseded":     "msg-new",
		"active-over-higher-revoked": "msg-active-low",
		"active-empty-origin":        "msg-fallback",
		"revoked-cancelled":          "msg-rev-2",
		"no-mandate":                 "",
	}

	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		page, err := r.Tasks(s, domain.PageQuery{Limit: 20})
		requireOK(t, err)
		if len(page.Items) != len(want) {
			t.Fatalf("got %d tasks, want %d", len(page.Items), len(want))
		}
		byID := make(map[domain.ID]domain.Task, len(page.Items))
		for _, item := range page.Items {
			byID[item.ID] = item
			if item.OriginMessageID != want[item.ID] {
				t.Fatalf("task %s origin_message_id = %q, want %q", item.ID, item.OriginMessageID, want[item.ID])
			}
		}

		rawWith, err := json.Marshal(byID["active-only"])
		requireOK(t, err)
		if !strings.Contains(string(rawWith), `"origin_message_id":"msg-active"`) {
			t.Fatalf("expected origin_message_id in json: %s", rawWith)
		}
		rawWithout, err := json.Marshal(byID["no-mandate"])
		requireOK(t, err)
		if strings.Contains(string(rawWithout), "origin_message_id") {
			t.Fatalf("expected origin_message_id omitted in json: %s", rawWithout)
		}

		details, err := r.Task(s, "active-only")
		requireOK(t, err)
		if details.Task.OriginMessageID != "" || details.Mandate == nil || details.Mandate.OriginMessageID != "msg-active" {
			t.Fatalf("Task() = %+v", details)
		}

		active, err := r.ActiveTasks(s)
		requireOK(t, err)
		for _, item := range active {
			if item.OriginMessageID != "" {
				t.Fatalf("ActiveTasks() task %s unexpectedly populated origin_message_id=%q", item.ID, item.OriginMessageID)
			}
		}

		assigned, err := r.TasksByAssignee(s, "owner")
		requireOK(t, err)
		for _, item := range assigned {
			if item.OriginMessageID != "" {
				t.Fatalf("TasksByAssignee() task %s unexpectedly populated origin_message_id=%q", item.ID, item.OriginMessageID)
			}
		}
		return nil
	}))
}
