package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestDelegatedPromptUsesCurrentGoalScope(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "样本整理负责人", domain.Permanent)
	delegate := f.member(t, "样本复核成员", domain.Permanent)
	const goalText = "按序归档白桦样本"
	task, goal := delegationPromptChat(t, f, owner, goalText)
	a := goal.Scope

	ownerReq := startDelegationPromptOwner(t, f)
	var identity domain.ExecutionIdentity
	waitFor(t, func() bool {
		var err error
		identity, err = f.s.AuthenticateMember(f.ctx, ownerReq.MCPToken)
		return err == nil
	})
	if identity.Scope != a || identity.TaskID != task.ID || identity.MemberID != owner.ID || identity.AttemptID == "" {
		t.Fatalf("chat did not start the owner's original task attempt: %+v", identity)
	}

	api := libraryAPI(t, f)
	dispatch := func(question, idem string) (domain.RunRequest, delegationPromptPacket) {
		d, err := policyMCP[domain.WorkDelegation](t, api, ownerReq.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: idem}, TaskID: task.ID,
			DelegationInput: domain.DelegationInput{DelegateMemberID: delegate.ID, Question: question},
		})
		if err != nil || d.Scope != a || d.AuthorID != owner.ID || d.OwnerMemberID != owner.ID ||
			d.DelegateMemberID != delegate.ID || d.AuthorTurnID != identity.TurnID || d.AuthorAttemptID != identity.AttemptID {
			t.Fatalf("delegation lost its source attempt or scope: %+v, %v", d, err)
		}
		req := nextRun(t, f.p)
		run, err := f.s.AgentRun(f.ctx, req.SessionID)
		if err != nil || run.Scope != a || run.MemberID != delegate.ID || run.DeliveryID != d.DeliveryID {
			t.Fatalf("provider request was not bound to the delegate's delivery: %+v, %v", run, err)
		}
		return req, readDelegationPrompt(t, req, d)
	}

	firstReq, visible := dispatch("清单有待复核的条目吗？", "delegate-visible-goal")
	if visible.Title != task.Title || !strings.Contains(firstReq.Prompt, goalText) {
		t.Fatalf("delegation did not use the authorized goal: %s", firstReq.Prompt)
	}
	const noise = "与任务无关的频道讨论"
	f.message(t, domain.MessageInput{Content: noise, RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("unlinked conversation"))
	historical, err := f.s.Task(f.ctx, a, task.ID)
	if err != nil || historical.Mandate == nil || historical.Title != task.Title || historical.Description != task.Description ||
		historical.Mandate.Objective != task.Title || historical.Mandate.Description != task.Description {
		t.Fatalf("channel discussion changed the authorized task or mandate: %+v, %v", historical, err)
	}

	req, corrected := dispatch("登记时间有漏项吗？", "delegate-corrected-goal")
	if corrected.Title != task.Title || !strings.Contains(req.Prompt, goalText) || strings.Contains(req.Prompt, noise) {
		t.Fatalf("delegation did not retain the authorized goal without unrelated chat: %s", req.Prompt)
	}
}

func TestDelegatedPromptHonorsByteBudget(t *testing.T) {
	const limit = 64 << 10
	f := newFixture(t)
	owner := f.member(t, "清单负责人", domain.Permanent)
	delegate := f.member(t, "清单复核成员", domain.Permanent)
	overflowDelegate := f.member(t, "预算复核成员", domain.Permanent)
	task, goal := delegationPromptChat(t, f, owner, "核对样本清单")

	const artifactName = "样本记录"
	content := "待复核的离线样本记录"
	first, err := f.s.PublishArtifact(f.ctx, goal.Scope, domain.PublishInput{Name: artifactName, Content: &content, SourceTaskID: task.ID},
		key("first sample version"))
	if err != nil {
		t.Fatal(err)
	}
	refs := []domain.ArtifactRef{{ArtifactID: first.ArtifactID, VersionID: first.ID}}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		previous := first.ID
		for i := range 664 {
			version := first
			version.ID = domain.ID(fmt.Sprintf("%032x", i+1))
			version.ExpectedVersionID, version.ObservedVersionID = previous, previous
			version.CreatedAt = first.CreatedAt.Add(time.Duration(i+1) * time.Microsecond)
			if err := tx.InsertArtifactVersion(goal.Scope, version); err != nil {
				return err
			}
			refs = append(refs, domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID})
			previous = version.ID
		}
		return tx.SaveArtifact(domain.Artifact{ID: first.ArtifactID, ProjectID: goal.ProjectID, ChannelID: goal.ChannelID,
			Name: artifactName, CurrentVersionID: previous, CreatedAt: first.CreatedAt})
	}); err != nil {
		t.Fatal(err)
	}

	startDelegationPromptOwner(t, f)
	ownerRun := waitProviderRun(t, f, owner.ID, domain.RunRunning)
	if ownerRun.Attempt == nil || ownerRun.Attempt.TaskID != task.ID {
		t.Fatalf("expected an owner attempt for the delegated task: %+v", ownerRun)
	}

	h := sliceRoutes(t, f)
	path := channelAPI(f.scope) + "/tasks/" + string(task.ID) + "/delegations"
	dispatch := func(recipient domain.ID, question, idem string, pins []domain.ArtifactRef) domain.WorkDelegation {
		var d domain.WorkDelegation
		sliceRequest(t, h, http.MethodPost, path, domain.DelegationInput{DelegateMemberID: recipient, Question: question, Artifacts: pins},
			idem, http.StatusCreated, &d)
		if d.TaskID != task.ID || d.TaskRevision != task.Revision || d.Question != question || d.DelegateMemberID != recipient || !slices.Equal(d.Artifacts, pins) {
			t.Fatalf("delegation did not retain all %d pinned references and its question", len(pins))
		}
		return d
	}

	const question = "请复核全部固定版本。"
	pins := refs[:650]
	sample := dispatch(delegate.ID, question, "measure-delegation-packet", pins)
	sampleReq := nextRun(t, f.p)
	readDelegationPrompt(t, sampleReq, sample)
	remaining := limit - len(sampleReq.Prompt)
	if remaining <= 0 || remaining > 1024 {
		t.Fatalf("expected the fixture within 1 KiB of the limit, got %d bytes", len(sampleReq.Prompt))
	}

	padded := question + strings.Repeat("样", remaining/len("样")) + strings.Repeat("a", remaining%len("样"))
	exact := dispatch(delegate.ID, padded, "delegate-at-budget", pins)
	exactReq := nextRun(t, f.p)
	readDelegationPrompt(t, exactReq, exact)
	if len(exactReq.Prompt) != limit {
		t.Fatalf("expected a complete %d-byte delegation prompt, got %d bytes", limit, len(exactReq.Prompt))
	}
	t.Logf("provider received a %d-byte prompt with all %d exact pinned references", len(exactReq.Prompt), len(pins))

	oversized := dispatch(overflowDelegate.ID, question, "delegate-over-budget", refs)
	var outcome domain.AgentRun
	waitFor(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, goal.Scope, overflowDelegate.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range page.Items {
			if run.DeliveryID == oversized.DeliveryID &&
				(run.State == domain.RunNotStarted || run.State == domain.RunSucceeded || run.State == domain.RunFailed) {
				outcome = run
				return true
			}
		}
		return false
	})
	select {
	case req := <-f.p.runs:
		t.Fatalf("oversized delegation reached the provider with %d bytes for %d pinned references", len(req.Prompt), len(refs))
	default:
	}
	if outcome.State != domain.RunNotStarted || outcome.AcceptedAt != nil || outcome.Receipt == nil ||
		!strings.Contains(outcome.Receipt.Reason, "上下文预算不足") {
		t.Fatalf("expected a visible budget refusal before dispatch, got state %s, receipt %+v", outcome.State, outcome.Receipt)
	}
	t.Logf("oversized delegation receipt: %s (%s)", outcome.State, outcome.Receipt.Reason)
}

func startDelegationPromptOwner(t *testing.T, f fixture) domain.RunRequest {
	t.Helper()
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if !req.SingleUse {
			<-ctx.Done()
		}
		finished := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &finished}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	return nextRun(t, f.p)
}

const delegationStartRequest = "按刚才讨论的开始做"

func delegationPromptChat(t *testing.T, f fixture, owner domain.Member, text string) (domain.Task, domain.Message) {
	t.Helper()
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true,
		AllowPreparation: true, DiscussionBudget: 4}, key("delegation prompt policy")); err != nil {
		t.Fatal(err)
	}
	goal := f.message(t, domain.MessageInput{Content: "目标：" + text, RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("sample goal")).Message
	start := f.routedMessage(t, domain.MessageInput{Content: delegationStartRequest, ReplyToMessageID: goal.ID}, key("start sample task"), fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: text, SpeakerNames: []string{owner.Name}, ObjectiveText: goal.Content})
	task, _ := approveDirectoryFixtureStart(t, libraryAPI(t, f), start, nil, "approve-sample-task")
	if task.Assignment == nil || task.Assignment.MemberID != owner.ID || !strings.Contains(task.Title, text) || !strings.Contains(task.Description, text) {
		t.Fatalf("chat did not bind the owner and original goal: %+v", task)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		last, err := r.TaskMessageTail(goal.Scope, task.ID)
		if err != nil {
			return err
		}
		links, err := r.TaskMessages(goal.Scope, task.ID, 0, last)
		if err == nil && !slices.ContainsFunc(links, func(link domain.TaskMessage) bool {
			return link.Message.ID == goal.ID && link.Message.Content == goal.Content
		}) {
			t.Fatalf("approved task has no link to the original goal: %+v", links)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return task.Task, goal
}

type delegationPromptPacket struct {
	TaskID       domain.ID            `json:"task_id"`
	TaskRevision int64                `json:"task_revision"`
	DelegationID domain.ID            `json:"delegation_id"`
	Title        string               `json:"title"`
	Question     string               `json:"question"`
	Artifacts    []domain.ArtifactRef `json:"artifacts"`
}

func readDelegationPrompt(t *testing.T, req domain.RunRequest, d domain.WorkDelegation) delegationPromptPacket {
	t.Helper()
	_, body, _ := strings.Cut(req.Prompt, "\n")
	var packet delegationPromptPacket
	if err := json.Unmarshal([]byte(body), &packet); err != nil {
		t.Fatal(err)
	}
	if !req.SingleUse || req.NativeSessionID != "" || packet.TaskID != d.TaskID || packet.TaskRevision != d.TaskRevision ||
		packet.DelegationID != d.ID || packet.Question != d.Question || !slices.Equal(packet.Artifacts, d.Artifacts) {
		t.Fatalf("provider request lost the delegation identity, question, or exact references for %s", d.ID)
	}
	return packet
}
