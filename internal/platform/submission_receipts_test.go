package platform_test

import (
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChatSubmissionReceipts(t *testing.T) {
	for _, tc := range []struct {
		name           string
		outcome        domain.ReviewOutcome
		repair, direct bool
	}{
		{"accepted", domain.ReviewAccepted, false, false},
		{"rejected", domain.ReviewRejected, false, false},
		{"with repair", domain.ReviewRejected, true, false},
		{"from task", domain.ReviewAccepted, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, task, sub := submitForVerification(t, true, true)
			api := sliceRoutes(t, f)
			pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(pending.Items) != 1 {
				t.Fatalf("submission decision: %v %v", pending.Items, err)
			}
			d := pending.Items[0]
			load := func(ids string) domain.SubmissionReceipt {
				t.Helper()
				var batch []domain.SubmissionReceipt
				sliceRequest(t, api, "GET", channelAPI(f.scope)+"/submission-receipts?message_ids="+ids, nil, "", 200, &batch)
				if len(batch) != 1 || batch[0].SubmissionID != sub.ID || batch[0].TaskID != task.ID || batch[0].TaskRevision != sub.TaskRevision || batch[0].SourceMessageID != d.SourceMessageID {
					t.Fatalf("expected scoped receipt for submission %s: %+v", sub.ID, batch)
				}
				return batch[0]
			}
			source := string(d.SourceMessageID)
			if r := load(source); !r.Pending || r.AnswerReview != nil || len(r.Verifications) != 0 {
				t.Fatalf("new submission: %+v", r)
			}
			if _, err := f.s.Verify(f.ctx, f.scope, task.ID, domain.VerificationInput{SubmissionID: sub.ID, Kind: "核查表头", Outcome: domain.VerificationPassed, Evidence: "空文件首行保留表头"}, key("verify")); err != nil {
				t.Fatal(err)
			}
			if r := load(source); !r.Pending || r.AnswerReview != nil || !slices.Equal(r.Verifications, []domain.VerificationOutcome{domain.VerificationPassed}) {
				t.Fatalf("verified submission: %+v", r)
			}
			in := domain.ReviewInput{SubmissionID: sub.ID, Outcome: tc.outcome, Repair: tc.repair, Reason: "已核对样本"}
			var answer domain.ID
			if tc.direct {
				if _, err := f.s.Review(f.ctx, f.scope, task.ID, in, key("review")); err != nil {
					t.Fatal(err)
				}
			} else {
				result, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, Review: &in}, key("answer"))
				if err != nil || result.AnswerMessageID == "" {
					t.Fatalf("decision answer: %v %v", result, err)
				}
				answer = result.AnswerMessageID
			}
			api = reopenDecisionREST(t, f).Handler
			batches := []string{source}
			if answer != "" {
				batches = append(batches, string(answer), source+","+string(answer))
			}
			for _, ids := range batches {
				r := load(ids)
				if r.Pending || r.AnswerMessageID != answer || r.AnswerReview == nil || r.AnswerReview.Outcome != in.Outcome || r.AnswerReview.Reason != in.Reason || r.AnswerReview.Repair != tc.repair || !slices.Equal(r.Verifications, []domain.VerificationOutcome{domain.VerificationPassed}) {
					t.Fatalf("unexpected receipt after restart: %+v %+v", r, r.AnswerReview)
				}
			}
		})
	}
}

func TestChatSubmissionReceiptsSeparateAttempts(t *testing.T) {
	f := newFixture(t)
	api := sliceRoutes(t, f)
	task := sliceTask(t, api, f, "导出字段", nil)
	first := sliceSubmit(t, api, f, task)
	pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 {
		t.Fatalf("first decision: %+v %v", pending, err)
	}
	source := string(pending.Items[0].SourceMessageID)
	path := channelAPI(f.scope) + "/tasks/" + string(task.ID)
	sliceRequest(t, api, "POST", path+"/verifications", domain.VerificationInput{SubmissionID: first.ID, Kind: "自查", Outcome: domain.VerificationPassed, Evidence: "自查通过"}, "self", 201, nil)
	sliceRequest(t, api, "POST", path+"/reviews", domain.ReviewInput{SubmissionID: first.ID, Outcome: domain.ReviewRejected, Reason: "缺少表头"}, "reject", 201, nil)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		detail, err := tx.Task(f.scope, task.ID)
		if err != nil {
			return err
		}
		attempt, err := tx.Attempt(f.scope.ProjectID, first.AttemptID)
		if err != nil {
			return err
		}
		attempt.ID = "second"
		if err := tx.SaveAttempt(attempt); err != nil {
			return err
		}
		detail.ActiveAttemptID = attempt.ID
		return tx.SaveTask(detail.Task)
	}); err != nil {
		t.Fatal(err)
	}
	var second domain.Submission
	sliceRequest(t, api, "POST", path+"/submissions", domain.SubmissionInput{AttemptID: "second", Summary: "补齐表头"}, "resubmit", 201, &second)
	pending, err = f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 || first.TaskRevision != second.TaskRevision {
		t.Fatalf("second decision: %+v %v", pending, err)
	}
	secondID := string(pending.Items[0].SourceMessageID)
	sliceRequest(t, api, "POST", path+"/reviews", domain.ReviewInput{SubmissionID: second.ID, Outcome: domain.ReviewAccepted}, "accept", 201, nil)
	query := "/submission-receipts?message_ids=" + source + "," + secondID
	var batch []domain.SubmissionReceipt
	sliceRequest(t, api, "GET", channelAPI(f.scope)+query, nil, "", 200, &batch)
	if len(batch) != 2 {
		t.Fatalf("expected both submissions: %+v", batch)
	}
	expected := map[domain.ID]domain.ReviewOutcome{first.ID: domain.ReviewRejected, second.ID: domain.ReviewAccepted}
	for _, r := range batch {
		if r.AnswerReview == nil || r.AnswerReview.Outcome != expected[r.SubmissionID] || len(r.Verifications) != 0 || r.Pending {
			t.Fatalf("unexpected receipt: %+v %+v", r, r.AnswerReview)
		}
		delete(expected, r.SubmissionID)
	}
	other := sliceChannel(t, f, false)
	sliceRequest(t, api, "GET", channelAPI(other.scope)+query, nil, "", 200, &batch)
	if len(batch) != 0 {
		t.Fatalf("leaked a receipt across channels: %+v", batch)
	}
	for _, ids := range []string{"", "a,,b", strings.Repeat("a,", 50) + "b"} {
		sliceRequest(t, api, "GET", channelAPI(f.scope)+"/submission-receipts?message_ids="+ids, nil, "", 400, nil)
	}
}

func TestChatSubmissionReceiptsVerificationPairing(t *testing.T) {
	f := newFixture(t)
	api := sliceRoutes(t, f)
	task := sliceTask(t, api, f, "核对文件", nil)
	sub := sliceSubmit(t, api, f, task)
	pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 {
		t.Fatalf("submission decision: %+v %v", pending, err)
	}
	verifier := f.member(t, "检查员", domain.Permanent)
	insert := func(id, requestID domain.ID, outcome domain.VerificationOutcome, evidence string) {
		t.Helper()
		check := domain.Verification{ID: id, TaskID: task.ID, TaskRevision: task.Revision, RequestID: requestID,
			VerifierID: verifier.ID, CreatedAt: sub.CreatedAt,
			VerificationInput: domain.VerificationInput{SubmissionID: sub.ID, Kind: "读取文件", Outcome: outcome, Evidence: evidence}}
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.InsertVerification(f.scope, check) }); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(outcomes ...domain.VerificationOutcome) {
		t.Helper()
		var batch []domain.SubmissionReceipt
		sliceRequest(t, api, "GET", channelAPI(f.scope)+"/submission-receipts?message_ids="+string(pending.Items[0].SourceMessageID), nil, "", 200, &batch)
		if len(batch) != 1 {
			t.Fatalf("expected a single receipt, got %+v", batch)
		}
		slices.Sort(batch[0].Verifications)
		slices.Sort(outcomes)
		if !slices.Equal(batch[0].Verifications, outcomes) {
			t.Fatalf("independent checks = %v, want %v", batch[0].Verifications, outcomes)
		}
	}
	insert("blank", "", domain.VerificationPassed, " \t\r\n")
	expect()
	insert("one", "one", domain.VerificationPending, "")
	insert("two", "two", domain.VerificationPending, "")
	expect(domain.VerificationPending)
	insert("passed", "one", domain.VerificationPassed, "已保留字段顺序")
	expect(domain.VerificationPassed, domain.VerificationPending)
	insert("failed", "two", domain.VerificationFailed, "表头缺失")
	expect(domain.VerificationPassed, domain.VerificationFailed)
}
