package platform

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/store"
)

type batchFixtureProvider struct {
	domain.Provider
	inspection *atomic.Value
}

func (batchFixtureProvider) Probe(context.Context) ([]domain.ProviderStatus, error) {
	return []domain.ProviderStatus{{
		DriverSpec: domain.DriverSpec{ID: "batch-fixture"},
		Path:       "/fixture/batch",
		Version:    "1",
		Install:    domain.InstallPresent,
		Account:    domain.AccountLoggedIn,
	}}, nil
}

func (batchFixtureProvider) LaunchBootID() (string, error) { return "batch-fixture-boot", nil }
func (batchFixtureProvider) GatesLaunch(id string) bool    { return id == "batch-fixture" }

func (p batchFixtureProvider) Inspect(_ context.Context, providerID string, _ domain.ProcessIdentity) (domain.ProcessState, error) {
	if providerID != "batch-fixture" {
		return domain.ProcessMismatch, domain.PreconditionFailed
	}
	return p.inspection.Load().(domain.ProcessState), nil
}

var errBatchWrite = errors.New("injected batch member write failure")

type batchFixtureStore struct {
	domain.Store
	failAdditional atomic.Bool
}

type batchFixtureTx struct {
	domain.Transaction
	failAdditional *atomic.Bool
}

func (db *batchFixtureStore) Update(ctx context.Context, write func(domain.Transaction) error) error {
	return db.Store.Update(ctx, func(tx domain.Transaction) error {
		return write(batchFixtureTx{Transaction: tx, failAdditional: &db.failAdditional})
	})
}

func (tx batchFixtureTx) InsertTurnWakeup(turn, wakeup domain.ID) error {
	if tx.failAdditional.CompareAndSwap(true, false) {
		return errBatchWrite
	}
	return tx.Transaction.InsertTurnWakeup(turn, wakeup)
}

func TestChatClaimFreezesBatchAcrossLateSendAndFailedClaim(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	wrapped := &batchFixtureStore{Store: db}
	var inspection atomic.Value
	inspection.Store(domain.ProcessMatching)
	service, err := New(Config{DataDir: filepath.Join(dir, "state"), MaxActive: 4}, wrapped, batchFixtureProvider{inspection: &inspection})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	if _, err := service.ReprobeProviders(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.initializeExecutionNodes(ctx); err != nil {
		t.Fatal(err)
	}
	mutation := func(key string) domain.Mutation {
		return domain.Mutation{Key: key, PayloadSHA256: hash(key)}
	}
	project, err := service.CreateProject(ctx, domain.ProjectInput{Name: "CSV 验收"}, mutation("project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "批次"}, mutation("channel"))
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	member, err := service.SaveMember(ctx, scope, "", domain.MemberInput{Name: "CSV 协作成员", Role: "回答", ProviderID: "batch-fixture"}, mutation("member"))
	if err != nil {
		t.Fatal(err)
	}
	routing := make(chan error, 1)
	go func() { routing <- service.recoverMessageRoutes(ctx) }()
	defer func() {
		cancel()
		<-routing
	}()
	send := func(content string) domain.Message {
		t.Helper()
		result, err := service.SendMessage(ctx, scope, domain.MessageInput{Content: content, RecipientMemberIDs: []domain.ID{member.ID}}, mutation(content))
		if err != nil {
			t.Fatal(err)
		}
		return result.Message
	}
	queue := func(n int) []domain.Wakeup {
		t.Helper()
		for {
			wakes, err := view(ctx, service, func(r domain.Reader) ([]domain.Wakeup, error) {
				return r.PendingChatWakeups(scope, member.ID, 16)
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(wakes) == n {
				return wakes
			}
			select {
			case <-ctx.Done():
				history, err := service.History(context.WithoutCancel(ctx), scope, domain.HistoryQuery{})
				for _, message := range history.Items {
					t.Logf("message %s route=%+v recipients=%v", message.ID, message.Route, message.RecipientMemberIDs)
				}
				t.Fatalf("pending wakeups = %d; want %d, history read error = %v", len(wakes), n, err)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	input101 := send("101 保留 CSV 列顺序")
	input102 := send("102 原始表头也需保留")
	wakes := queue(2)
	wrapped.failAdditional.Store(true)
	if _, err := service.claim(ctx, wakes[0].ID); !errors.Is(err, errBatchWrite) {
		t.Fatalf("claim fault returned %v", err)
	}
	afterRollback := queue(2)
	if afterRollback[0].ID != wakes[0].ID || afterRollback[1].ID != wakes[1].ID {
		t.Fatalf("claim rollback changed pending ids: %v", afterRollback)
	}
	type claimResult struct {
		job run
		err error
	}
	claims := make(chan claimResult, len(wakes))
	for _, wake := range wakes {
		go func() {
			job, err := service.claim(ctx, wake.ID)
			claims <- claimResult{job: job, err: err}
		}()
	}
	var job run
	var won int
	for range wakes {
		result := <-claims
		switch {
		case result.err == nil:
			job = result.job
			won++
		case errors.Is(result.err, domain.Conflict):
		default:
			t.Fatal(result.err)
		}
	}
	if won != 1 || job.turn.ContextThrough != input102.Sequence {
		t.Fatalf("claim winners = %d, boundary = %d, want exactly one and %d", won, job.turn.ContextThrough, input102.Sequence)
	}
	input103 := send("103 下一轮核对空文件")
	late := queue(1)
	if late[0].ID == wakes[0].ID || late[0].ID == wakes[1].ID {
		t.Fatalf("late wakeup not distinct: %v", late)
	}
	interrupted := job
	if !stoppedBeforeLaunch(interrupted.turn) {
		t.Fatal("claim did not seal a stopped-before-launch identity")
	}
	if err := service.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		return requeueUnstartedTurn(tx, events, interrupted.turn)
	}); err != nil {
		t.Fatal(err)
	}
	requeued := queue(3)
	if requeued[0].RetryOfTurnID != interrupted.turn.ID || requeued[1].RetryOfTurnID != interrupted.turn.ID ||
		requeued[2].RetryOfTurnID != "" {
		t.Fatalf("restart did not preserve the original batch membership: %v", requeued)
	}
	trace, err := service.AgentRunTrace(ctx, interrupted.turn.ID)
	if err != nil || len(trace.Runs) != 1 || len(trace.Links) != 1 || trace.Links[0].Kind != domain.TraceRetry || trace.Links[0].State != "pending" || trace.Links[0].ToRunID != "" {
		t.Fatalf("重试入队被记录为已执行 %+v %v", trace, err)
	}
	job, err = service.claim(ctx, requeued[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.turn.ID == interrupted.turn.ID || job.turn.ContextThrough != interrupted.turn.ContextThrough {
		t.Fatalf("retry changed claim boundary: prior=%+v retry=%+v", interrupted.turn, job.turn)
	}
	trace, err = service.AgentRunTrace(ctx, job.turn.ID)
	if err != nil || len(trace.Runs) != 2 || len(trace.Links) != 1 || trace.Links[0].Kind != domain.TraceRetry || trace.Links[0].State != "claimed" ||
		trace.Links[0].FromRunID != interrupted.turn.ID || trace.Links[0].ToRunID != job.turn.ID || trace.Links[0].FinishedAt == nil || !trace.Links[0].FinishedAt.Equal(job.turn.CreatedAt) {
		t.Fatalf("跨轮重试没有保留原始批次 %+v %v", trace, err)
	}
	plan, err := service.prepareRun(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	var packet struct {
		Pending []domain.Message `json:"pending"`
	}
	if err := json.Unmarshal([]byte(plan.request.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	got := make([]domain.ID, 0, len(packet.Pending))
	for _, message := range packet.Pending {
		got = append(got, message.ID)
	}
	if !slices.Equal(got, []domain.ID{input101.ID, input102.ID}) || strings.Contains(plan.request.Prompt, input103.Content) {
		t.Fatalf("later send entered the claimed prompt: %s", plan.request.Prompt)
	}
	at := now()
	if err := service.acceptProviderEvent(ctx, interrupted, domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "old"}, plan); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("old turn accepted late receipt: %v", err)
	}
	process := domain.ProcessIdentity{PID: 42420, PGID: 42420, BootID: "batch-fixture-boot", StartedAt: "fixture-start"}
	if err := service.acceptProviderEvent(ctx, job, domain.ProviderEvent{
		Process: &process, AcceptedAt: &at, NativeSessionID: "batch-native",
	}, plan); err != nil {
		t.Fatal(err)
	}
	if err := db.View(ctx, func(r domain.Reader) error {
		batch, err := r.TurnWakeups(job.turn.ID)
		if err != nil {
			return err
		}
		if len(batch) != 2 {
			t.Fatalf("persisted batch = %v", batch)
		}
		for _, wake := range batch {
			delivery, err := r.Delivery(scope, wake.DeliveryID)
			if err != nil {
				return err
			}
			if delivery.State != domain.DeliveryAccepted || delivery.AckedAt == nil {
				t.Fatalf("claimed input not accepted: %+v", delivery)
			}
		}
		delivery, err := r.Delivery(scope, late[0].DeliveryID)
		if err == nil && delivery.State != domain.DeliveryQueued {
			t.Fatalf("late input accepted in earlier turn: %+v", delivery)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.finishRun(ctx, job, domain.ExecutionReceipt{State: domain.RunUnknown, Process: process, WriteEvidence: domain.WriteNoneConfirmed}, plan); err != nil {
		t.Fatal(err)
	}
	readTurn := func() domain.Turn {
		t.Helper()
		turn, err := view(ctx, service, func(r domain.Reader) (domain.Turn, error) { return r.Turn(job.turn.ID) })
		if err != nil {
			t.Fatal(err)
		}
		return turn
	}
	if _, err := service.claim(ctx, late[0].ID); !errors.Is(err, domain.Conflict) {
		t.Fatalf("same lane could claim during unknown execution: %v", err)
	}
	unknown := readTurn()
	inspection.Store(domain.ProcessMismatch)
	if err := service.reconcileInterruptedRun(ctx, unknown); err != nil {
		t.Fatal(err)
	}
	if turn := readTurn(); turn.State != domain.RunUnknown {
		t.Fatalf("mismatched identity unfroze the lane: %+v", turn)
	}
	inspection.Store(domain.ProcessAbsent)
	if err := service.reconcileInterruptedRun(ctx, unknown); err != nil {
		t.Fatal(err)
	}
	afterReconcile := readTurn()
	if afterReconcile.State != domain.RunFailedReconciled || afterReconcile.ReplyMessageID != "" {
		t.Fatalf("reconciled chat did not preserve the missing reply: %+v", afterReconcile)
	}
	next, err := service.claim(ctx, late[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	nextMessages, err := view(ctx, service, func(r domain.Reader) ([]domain.Message, error) {
		return runBatchMessages(r, next.turn)
	})
	if err != nil || len(nextMessages) != 1 || nextMessages[0].ID != input103.ID {
		t.Fatalf("reconciliation replayed the earlier input: %+v, %v", nextMessages, err)
	}

}
