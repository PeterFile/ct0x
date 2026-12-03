package store

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"modernc.org/sqlite"
)

func TestWakeupQueuePaginatesAcrossEqualEffectiveTimes(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	background := f.at.Add(-5 * time.Second)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, input := range []struct {
			id     domain.ID
			reason string
			at     time.Time
		}{
			{"06", "discussion_reply", f.at},
			{"04", "background_dispatch", background},
			{"02", "message", f.at},
			{"05", "decision_answer", f.at},
			{"07", "task_input", f.at},
			{"01", "background_dispatch", background.Add(-time.Nanosecond)},
			{"03", "background_dispatch", background},
			{"08", "delegation_report", background.Add(time.Nanosecond)},
		} {
			message := f.message(input.id)
			message.CreatedAt = input.at
			_, err := tx.InsertMessage(message)
			requireOK(t, err)
			requireOK(t, tx.InsertDelivery(domain.Delivery{ID: input.id, Scope: f.scope, MessageID: input.id,
				RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: input.at}))
			requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: input.id, Scope: f.scope, DeliveryID: input.id,
				MemberID: "owner", Reason: input.reason, State: domain.WakeupPending, CreatedAt: input.at, UpdatedAt: input.at}))
		}
		return nil
	}))

	var after domain.Wakeup
	for _, want := range [][]domain.ID{{"01", "02"}, {"03", "04"}, {"05", "06"}, {"07", "08"}, nil} {
		requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
			page, err := r.WakeupQueue(2, after)
			if err != nil {
				return err
			}
			var got []domain.ID
			for _, w := range page {
				got = append(got, w.ID)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("after %q got %v, want %v", after.ID, got, want)
			}
			if len(page) > 0 {
				after = page[len(page)-1]
			}
			return nil
		}))
	}
}

func TestWakeupQueueFiltersModelOverrideProviders(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		r := tx.(repository)
		requireOK(t, r.exec(`UPDATE channel_members SET provider_id='pi' WHERE id='owner'`))
		requireOK(t, r.exec(`UPDATE channel_members SET provider_id='ready' WHERE id='worker'`))
		requireOK(t, tx.SaveMember(domain.Member{ID: "alternate", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
			MemberInput: domain.MemberInput{Name: "alternate", Role: "worker", ProviderID: "pi", Model: "vendor/model", Lifecycle: domain.Permanent},
			Status:      domain.MemberActive, JoinKind: domain.ManualJoin, CreatedAt: f.at}))
		for _, input := range []struct {
			id, member domain.ID
			reason     string
		}{
			{"01", "owner", "message"},
			{"02", "worker", "message"},
			{"03", "alternate", "background_dispatch"},
		} {
			_, err := tx.InsertMessage(f.message(input.id))
			requireOK(t, err)
			requireOK(t, tx.InsertDelivery(domain.Delivery{ID: input.id, Scope: f.scope, MessageID: input.id,
				RecipientMemberID: input.member, State: domain.DeliveryQueued, CreatedAt: f.at}))
			requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: input.id, Scope: f.scope, DeliveryID: input.id, MemberID: input.member,
				Reason: input.reason, State: domain.WakeupPending, CreatedAt: f.at, UpdatedAt: f.at}))
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		providers := []domain.WakeupProvider{{ID: "ready"}, {ID: "pi", RequiresModel: true}}
		first, err := r.WakeupQueue(1, domain.Wakeup{}, providers...)
		requireOK(t, err)
		if len(first) != 1 || first[0].ID != "02" {
			t.Fatalf("first wakeup page = %+v, want ready default member", first)
		}
		next, err := r.WakeupQueue(1, first[0], providers...)
		requireOK(t, err)
		if len(next) != 1 || next[0].ID != "03" {
			t.Fatalf("second wakeup page = %+v, want explicit alternate model member", next)
		}
		return nil
	}))
}

func TestWakeupQueueBoundsPageAccesses(t *testing.T) {
	const backlog, pageSize, maxPageAccesses = 1000, 100, 1000
	for _, reason := range []string{"message", "background_dispatch"} {
		t.Run(reason, func(t *testing.T) {
			f := newFixture(t)
			f.seed(t)
			f.db.readDB.SetMaxOpenConns(1)
			requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
				r := tx.(repository)
				requireOK(t, r.exec(`UPDATE channel_members SET provider_id='ready' WHERE id='owner'`))
				requireOK(t, r.exec(`WITH RECURSIVE numbers(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM numbers WHERE n<?)
					INSERT INTO messages(sequence,id,project_id,channel_id,thread_id,sender_id,content,created_at)
					SELECT n,printf('w-%05d', n),'p','c','t','user','queued input',? FROM numbers`, backlog, stamp(f.at)))
				requireOK(t, r.exec(`INSERT INTO deliveries(id,project_id,channel_id,thread_id,message_id,recipient_member_id,created_at)
					SELECT id,project_id,channel_id,thread_id,id,'owner',created_at FROM messages`))
				return r.exec(`INSERT INTO wakeups(id,project_id,channel_id,thread_id,delivery_id,member_id,reason,created_at,updated_at)
					SELECT id,project_id,channel_id,thread_id,id,recipient_member_id,?,created_at,created_at FROM deliveries`, reason)
			}))
			for _, start := range []int{1, backlog - pageSize + 1} {
				var after domain.Wakeup
				if start > 1 {
					requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
						var err error
						after, err = r.Wakeup(domain.ID(fmt.Sprintf("w-%05d", start-1)))
						return err
					}))
				}
				for _, providers := range [][]domain.WakeupProvider{nil, {{ID: "ready"}}} {
					before := wakeupQueuePageAccesses(t, f)
					requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
						page, err := r.WakeupQueue(pageSize, after, providers...)
						if err != nil {
							return err
						}
						if len(page) != pageSize {
							t.Fatalf("after %q got %d wakeups, want %d", after.ID, len(page), pageSize)
						}
						for i, w := range page {
							if want := domain.ID(fmt.Sprintf("w-%05d", start+i)); w.ID != want {
								t.Fatalf("after %q row %d = %q, want %q", after.ID, i, w.ID, want)
							}
						}
						return nil
					}))
					accesses := wakeupQueuePageAccesses(t, f) - before
					t.Logf("providers %v after %q: %d SQLite page accesses for %d wakeups", providers, after.ID, accesses, pageSize)
					if accesses > maxPageAccesses {
						t.Errorf("providers %v after %q: %d SQLite page accesses, want at most %d", providers, after.ID, accesses, maxPageAccesses)
					}
				}
			}
		})
	}
}

func wakeupQueuePageAccesses(t *testing.T, f testFixture) int {
	t.Helper()
	conn, err := f.db.readDB.Conn(f.ctx)
	requireOK(t, err)
	defer func() { requireOK(t, conn.Close()) }()
	var accesses int
	requireOK(t, conn.Raw(func(driverConn any) error {
		status := driverConn.(sqlite.DBStatus)
		for _, op := range []sqlite.DBStatusOp{sqlite.DBStatusCacheHit, sqlite.DBStatusCacheMiss} {
			count, _, err := status.Status(op, false)
			if err != nil {
				return err
			}
			accesses += count
		}
		return nil
	}))
	return accesses
}
