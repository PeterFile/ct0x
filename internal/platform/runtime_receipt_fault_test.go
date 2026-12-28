package platform_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

var errRunReceiptCommit = errors.New("injected run receipt commit failure")

type runReceiptFaultStore struct {
	domain.Store
	state domain.RunState
	fired atomic.Bool
	hit   chan domain.ID
}

type runReceiptFaultTx struct {
	domain.Transaction
	state domain.RunState
	turn  domain.ID
}

func (s *runReceiptFaultStore) Update(ctx context.Context, apply func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		probe := &runReceiptFaultTx{Transaction: tx, state: s.state}
		if err := apply(probe); err != nil {
			return err
		}
		if probe.turn != "" && s.fired.CompareAndSwap(false, true) {
			s.hit <- probe.turn
			return errRunReceiptCommit
		}
		return nil
	})
}

func (tx *runReceiptFaultTx) UpdateTurn(turn domain.Turn, claimToken string) error {
	if err := tx.Transaction.UpdateTurn(turn, claimToken); err != nil {
		return err
	}
	if turn.State == tx.state {
		tx.turn = turn.ID
	}
	return nil
}

func openRunReceiptEvents(t *testing.T, f fixture, cursor string) (*bufio.Scanner, func()) {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	t.Cleanup(server.Close)
	api, err := httpapi.NewServerWithConfig(httpapi.Config{Address: server.Listener.Addr().String()}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = api.Handler
	server.Start()
	query := url.Values{}
	if f.scope.ProjectID != "" {
		query.Set("project_id", string(f.scope.ProjectID))
	}
	if f.scope.ChannelID != "" {
		query.Set("channel_id", string(f.scope.ChannelID))
	}
	ctx, cancel := context.WithTimeout(t.Context(), launchTestTimeout)
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/events?"+query.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if cursor != "" {
		request.Header.Set("Last-Event-ID", cursor)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	closeStream := func() {
		cancel()
		_ = response.Body.Close()
	}
	t.Cleanup(closeStream)
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE response: status=%d content-type=%s", response.StatusCode, response.Header.Get("Content-Type"))
	}
	return bufio.NewScanner(response.Body), closeStream
}

func readRunReceiptEvent(t *testing.T, stream *bufio.Scanner, kind domain.EventType, entity domain.ID) domain.Event {
	t.Helper()
	var id string
	for stream.Scan() {
		line := stream.Text()
		if value, ok := strings.CutPrefix(line, "id: "); ok {
			id = value
		}
		if value, ok := strings.CutPrefix(line, "data: "); ok {
			var event domain.Event
			if err := json.Unmarshal([]byte(value), &event); err != nil {
				t.Fatal(err)
			}
			if event.Type == kind && event.EntityID == entity {
				if id == "" || id != event.ID {
					t.Fatalf("SSE cursor %q does not match event %q", id, event.ID)
				}
				return event
			}
		}
		if line == "" {
			id = ""
		}
	}
	t.Fatalf("SSE ended before %s for %s: %v", kind, entity, stream.Err())
	return domain.Event{}
}

func TestChatRunRestartsAfterReceiptCommitFailure(t *testing.T) {
	for _, window := range []struct {
		name  string
		state domain.RunState
	}{
		{name: "CLI_input_accepted_before_durable_ack", state: domain.RunRunning},
		{name: "terminal_receipt_before_commit", state: domain.RunSucceeded},
	} {
		t.Run(window.name, func(t *testing.T) {
			const rolledBackReply = "这条回复尚未提交"
			fault := &runReceiptFaultStore{state: window.state, hit: make(chan domain.ID, 1)}
			f, path := routedFixture(t, nil, func(db *store.Store) domain.Store {
				fault.Store = db
				return fault
			})
			a := f.member(t, "A", domain.Permanent)
			b := f.member(t, "B", domain.Permanent)
			setChatDefault(t, f, a.ID, "receipt fault default")
			late := make(chan func(domain.ProviderEvent) error, 1)
			f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
					return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, err
				}
				select {
				case late <- emit:
				default:
				}
				at := time.Now().UTC()
				receipt := domain.ExecutionReceipt{State: domain.RunUnknown, Process: process, WriteEvidence: domain.WriteNoneConfirmed, NativeSessionID: "receipt-fault-native", AcceptedAt: &at}
				if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: receipt.NativeSessionID}); err != nil {
					return receipt, err
				}
				receipt.State, receipt.Text, receipt.FinishedAt = domain.RunSucceeded, rolledBackReply, &at
				return receipt, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			before, closeBefore := openRunReceiptEvents(t, f, "")
			input := domain.MessageInput{Content: "请核对旧版 CSV 表头"}
			inputKey := key("receipt fault original")
			first := f.message(t, input, inputKey).Message
			oldCursor := readRunReceiptEvent(t, before, domain.EventMessage, first.ID).ID
			closeBefore()
			var failed domain.ID
			select {
			case failed = <-fault.hit:
			case <-time.After(launchTestTimeout):
				t.Fatal("receipt transaction did not reach the fault")
			}
			if got := runInput(t, nextRun(t, f.p)); got != input.Content {
				t.Fatalf("first provider input: %q", got)
			}
			waitForLaunchTest(t, func() bool {
				run, err := f.s.AgentRun(f.ctx, failed)
				if err != nil {
					t.Fatal(err)
				}
				if run.State != domain.RunUnknown {
					return false
				}
				if run.Trigger == nil || run.Trigger.ID != first.ID || run.Reply != nil || run.Process != process ||
					(run.AcceptedAt != nil) != (window.state == domain.RunSucceeded) {
					t.Fatalf("frozen turn %s: trigger=%v process=%+v accepted=%t reply=%s",
						run.ID, run.Trigger != nil && run.Trigger.ID == first.ID, run.Process, run.AcceptedAt != nil, run.ReplyMessageID)
				}
				return true
			})
			at := time.Now().UTC()
			if err := (<-late)(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "late-session"}); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("late receipt was not fenced: %v", err)
			}
			nextInput := domain.MessageInput{Content: "请再核对空 CSV 的列顺序"}
			nextKey := key("receipt fault next")
			next := f.message(t, nextInput, nextKey).Message
			assertBlocked := func() {
				t.Helper()
				queued := routeMessage(t, f, next.ID, domain.MessageRouteResolved)
				if queued.Route.QueueState != "awaiting_reconciliation" {
					t.Fatalf("same lane was not awaiting reconciliation: %+v", queued.Route)
				}
			}
			assertBlocked()
			if len(f.p.runs) != 0 {
				t.Fatal("provider was invoked again before restart")
			}
			if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			adapter := &testProvider{runs: make(chan domain.RunRequest, 4)}
			s, err := platform.New(f.serviceConfig, db, adapter)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			f.s = s
			if err := s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			after, _ := openRunReceiptEvents(t, f, oldCursor)
			reset := readRunReceiptEvent(t, after, domain.EventReset, "")
			if reset.Scope != f.scope || reset.ID == oldCursor {
				t.Fatalf("invalid restart reset: %+v", reset)
			}
			if repeated := f.message(t, input, inputKey).Message; repeated.ID != first.ID {
				t.Fatalf("first message replay created a different id: %s", repeated.ID)
			}
			if repeated := f.message(t, nextInput, nextKey).Message; repeated.ID != next.ID {
				t.Fatalf("queued message replay created a different id: %s", repeated.ID)
			}
			assertBlocked()
			other := domain.MessageInput{Content: "只讨论 CSV 审计摘要", RecipientMemberIDs: []domain.ID{b.ID}}
			sentToB := f.message(t, other, key("receipt fault other lane")).Message
			if got := runInput(t, nextRun(t, adapter)); got != other.Content {
				t.Fatalf("independent lane was overtaken by a replay: %q", got)
			}
			waitForLaunchTest(t, func() bool {
				routed, err := s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: sentToB.ID})
				if err != nil {
					t.Fatal(err)
				}
				return len(routed.Items) == 1 && routed.Items[0].Route != nil && routed.Items[0].Route.QueueState == "settled"
			})
			assertBlocked()
			adapter.inspect.Store(domain.ProcessAbsent)
			if got := runInput(t, nextRun(t, adapter)); got != nextInput.Content {
				t.Fatalf("provider after reconciliation consumed %q, want only the queued next message", got)
			}
			var reply domain.ID
			waitForLaunchTest(t, func() bool {
				runs, err := s.AgentRuns(f.ctx, f.scope, a.ID, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				if len(runs.Items) < 2 || runs.Items[0].State != domain.RunSucceeded {
					return false
				}
				last, old := runs.Items[0], runs.Items[1]
				if len(runs.Items) != 2 || last.Trigger == nil || last.Trigger.ID != next.ID || last.ReplyMessageID == "" ||
					old.ID != failed || old.State != domain.RunFailedReconciled || old.Reply != nil {
					t.Fatalf("want one reconciled run and one successful next run, got %d runs ending %s and %s",
						len(runs.Items), old.State, last.State)
				}
				reply = last.ReplyMessageID
				return true
			})
			reconciled, err := s.AgentRun(f.ctx, failed)
			if err != nil || reconciled.Reconciliation == nil || reconciled.Reconciliation.Process != process {
				t.Fatalf("missing reconciliation receipt for the original process: %+v, %v", reconciled.Reconciliation, err)
			}
			readRunReceiptEvent(t, after, domain.EventMessage, reply)
			history, err := s.History(f.ctx, f.scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 20}})
			if err != nil || len(history.Items) != 5 {
				t.Fatalf("want three user messages and two committed replies: %+v, %v", history, err)
			}
			for _, message := range history.Items {
				if message.Content == rolledBackReply {
					t.Fatalf("rolled-back reply appeared in history: %s", message.ID)
				}
			}
			t.Logf("%s → %s → %s; 重发沿用原消息 ID，SSE 重连后收到下一条回复", window.state, domain.RunUnknown, domain.RunFailedReconciled)
		})
	}
}
