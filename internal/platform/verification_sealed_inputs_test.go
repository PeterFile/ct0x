package platform_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestVerificationSealsInputsInMessageOrder(t *testing.T) {
	for _, tc := range []struct {
		name       string
		lateInputs int
		byMember   bool
	}{
		{name: "local submission with reversed clock", lateInputs: 1},
		{name: "member submission with oversized later input", lateInputs: 9, byMember: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			defer close(owner.release)
			path := f.path()
			at := time.Now().UTC()
			first := insertVerificationInputAt(t, f, "first", "封存前发出的资料甲", at.Add(2*time.Hour))
			second := insertVerificationInputAt(t, f, "second", "封存前发出的资料乙", at.Add(-time.Minute))
			var sub domain.Submission
			if tc.byMember {
				sub = f.submitForVerification(t, owner, []domain.ArtifactRef{})
			} else {
				sliceRequest(t, f.server.Handler, "POST", path+"/submissions", domain.SubmissionInput{
					AttemptID: owner.identity.AttemptID, Summary: "可复核的文字交付",
				}, "submit-text", http.StatusCreated, &sub)
			}
			if !first.CreatedAt.After(sub.CreatedAt) || !second.CreatedAt.Before(sub.CreatedAt) {
				t.Fatalf("fixture did not reverse the pre-submission wall times: %s, %s, submission %s", first.CreatedAt, second.CreatedAt, sub.CreatedAt)
			}
			for i := range tc.lateInputs {
				content := "封存后收到的材料"
				if tc.lateInputs > 1 {
					content = strings.Repeat("x", 8<<10)
				}
				insertVerificationInputAt(t, f, domain.ID(fmt.Sprintf("late-%d", i)), content, sub.CreatedAt.Add(-time.Hour))
			}
			response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
			verifier := f.next(t)
			defer close(verifier.release)
			_, body, _ := strings.Cut(verifier.request.Prompt, "\n")
			var snapshot struct {
				WorkInputs []struct {
					SourceID       domain.ID `json:"source_message_id"`
					SourceSequence int64     `json:"source_sequence"`
					Content        string    `json:"content"`
				} `json:"work_inputs"`
			}
			if err := json.Unmarshal([]byte(body), &snapshot); err != nil {
				t.Fatal(err)
			}
			if len(snapshot.WorkInputs) != 2 {
				t.Fatalf("verifier received %d inputs, want two pre-submission inputs", len(snapshot.WorkInputs))
			}
			for i, want := range []domain.Message{second, first} {
				if got := snapshot.WorkInputs[i]; got.SourceID != want.ID || got.SourceSequence != want.Sequence || got.Content != want.Content {
					t.Errorf("sealed input %d = %+v, want source %s at sequence %d", i, got, want.ID, want.Sequence)
				}
			}
			toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification",
				`{"idempotency_key":"passed-sealed-inputs","outcome":"passed","evidence":"已按封存时的资料核对"}`))
			sliceRequest(t, f.server.Handler, "POST", path+"/reviews", domain.ReviewInput{
				SubmissionID: sub.ID, Outcome: domain.ReviewAccepted,
			}, "accept-sealed-inputs", http.StatusCreated, nil)
		})
	}
}

func TestVerificationRejectsLegacyInputsWithoutSubmissionSeal(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	at := time.Now().UTC()
	insertVerificationInputAt(t, f, "unknown-order", "遗留补充资料", at.Add(-time.Hour))
	sub := domain.Submission{ID: "legacy-submission", TaskID: f.task.ID, TaskRevision: f.task.Revision,
		SubmittedBy: domain.LocalUser, CreatedAt: at, SubmissionInput: domain.SubmissionInput{AttemptID: owner.identity.AttemptID, Summary: "历史交付"}}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		task, err := tx.Task(f.scope, f.task.ID)
		if err != nil {
			return err
		}
		if err := tx.InsertSubmission(f.scope, sub); err != nil {
			return err
		}
		task.Status, task.CurrentSubmissionID = domain.TaskSubmitted, sub.ID
		return tx.SaveTask(task.Task)
	}); err != nil {
		t.Fatal(err)
	}
	problem := response[struct{ Error domain.Problem }](t, f.requestVerifier(sub, f.child.ID), http.StatusPreconditionFailed).Error
	if problem.Code != domain.PreconditionFailed || !strings.Contains(problem.Message, "封存") {
		t.Fatalf("legacy verification problem = %+v", problem)
	}
	submissions := response[domain.Page[domain.Submission]](t, f.request("GET", f.path()+"/submissions", "", "", ""), http.StatusOK)
	if len(submissions.Items) != 1 || submissions.Items[0].ID != sub.ID || submissions.Items[0].Summary != sub.Summary {
		t.Fatal("legacy submission was not preserved")
	}
}

func insertVerificationInputAt(t *testing.T, f collaborationFixture, id domain.ID, content string, at time.Time) domain.Message {
	t.Helper()
	var source domain.Message
	scope := f.scope
	scope.ThreadID = f.task.ThreadID
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		task, err := tx.Task(scope, f.task.ID)
		if err != nil {
			return err
		}
		source, err = tx.InsertMessage(domain.Message{ID: "input-source-" + id, Scope: scope, SenderID: domain.LocalUser,
			SourceKind: domain.SourceUser, Content: content, CreatedAt: at})
		if err != nil {
			return err
		}
		return tx.InsertWorkInput(domain.TaskWorkInput{ID: "input-" + id, Scope: scope, TaskID: task.ID, TaskRevision: task.Revision,
			AssignmentID: task.Assignment.ID, MandateID: task.Mandate.ID, WorkerMemberID: f.owner.ID, SourceMessageID: source.ID,
			Content: content, Status: "pending", CreatedAt: at})
	}); err != nil {
		t.Fatal(err)
	}
	return source
}

func TestVerificationFindsLocalSubmissionSealFromLinkedAttempt(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer func() {
		if owner.release != nil {
			close(owner.release)
		}
	}()
	path := f.path()
	linked := f.message(t, domain.MessageInput{Content: "新话题：在关联话题交付", Routing: domain.RoutePublic}, key("linked delivery topic")).Message
	var selected domain.TaskWorkInput
	sliceRequest(t, f.server.Handler, "POST", path+"/work-inputs", domain.WorkInput{
		ThreadID: linked.ThreadID, Content: "本版必须保留抽样列表", Constraint: "仅用本话题的样本",
	}, "linked-work-input", http.StatusCreated, &selected)
	close(owner.release)
	owner.release = nil
	owner = f.next(t)
	if owner.identity.ThreadID != linked.ThreadID || linked.ThreadID == f.task.ThreadID {
		t.Fatalf("the new attempt did not start in the linked topic: %+v", owner.identity)
	}
	var sub domain.Submission
	const summary = "关联话题结果"
	sliceRequest(t, f.server.Handler, "POST", path+"/submissions", domain.SubmissionInput{
		AttemptID: owner.identity.AttemptID, Summary: summary,
	}, "submit-to-original-topic", http.StatusCreated, &sub)
	origin := domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, ThreadID: f.task.ThreadID}
	receipts, err := f.s.History(f.ctx, origin, domain.HistoryQuery{Text: "已提交供你验收：" + summary})
	if err != nil || len(receipts.Items) != 1 || receipts.Items[0].ThreadID != origin.ThreadID {
		t.Fatalf("local submission notice not in the original topic: %+v, %v", receipts.Items, err)
	}
	response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
	verifier := f.next(t)
	defer close(verifier.release)
	identity, err := f.s.AuthenticateVerifier(f.ctx, verifier.request.MCPToken)
	if err != nil || identity.ThreadID != linked.ThreadID || !strings.Contains(verifier.request.Prompt, selected.Content) ||
		strings.Contains(verifier.request.Prompt, string(receipts.Items[0].ID)) {
		t.Fatalf("verifier did not get the sealed linked input in scope: %s, %v", identity.ThreadID, err)
	}
}
