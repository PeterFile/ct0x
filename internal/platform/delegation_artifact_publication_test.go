package platform_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDelegatedArtifactUpdatesStayWithinTask(t *testing.T) {
	f := collaborationSetup(t, false)
	channel := channelAPI(f.scope)
	request := func(method, path, mutation string, input any) *httptest.ResponseRecorder {
		return libraryRequest(t, f.server, method, path, mutation, "", input)
	}
	release := func(run taskRun) func() {
		stop := sync.OnceFunc(func() { close(run.release) })
		t.Cleanup(stop)
		return stop
	}
	delegate := func(task domain.Task, owner taskRun) taskRun {
		t.Helper()
		if owner.identity.TaskID != task.ID || owner.identity.MemberID != f.owner.ID {
			t.Fatalf("expected the owner's execution for task %s, got task %s and member %s", task.ID, owner.identity.TaskID, owner.identity.MemberID)
		}
		in := domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "请整理本任务的样本"}
		path := channel + "/tasks/" + string(task.ID) + "/delegations"
		created := libraryResponse[domain.WorkDelegation](t, request(http.MethodPost, path, "delegate-"+string(task.ID), in), http.StatusCreated)
		run := f.next(t)
		if created.TaskID != task.ID || run.identity.TaskID != task.ID || run.identity.MemberID != f.child.ID || run.identity.Scope != owner.identity.Scope {
			t.Fatalf("expected a delegated execution for task %s and member %s, got task %s and member %s", task.ID, f.child.ID, run.identity.TaskID, run.identity.MemberID)
		}
		return run
	}
	publish := func(run taskRun, request domain.ToolPublishInput) (domain.ArtifactVersion, error) {
		t.Helper()
		return policyMCP[domain.ArtifactVersion](t, f.server, run.request.MCPToken, domain.ToolPublishArtifact, request)
	}

	owner := f.next(t)
	stopOwner := release(owner)
	firstDelegate := delegate(f.task, owner)
	stopFirst := release(firstDelegate)
	initialText, updatedText := "样本记录初稿", "样本记录复核稿"
	first, err := publish(firstDelegate, domain.ToolPublishInput{
		ToolWrite:    domain.ToolWrite{IdempotencyKey: "create-first-artifact"},
		PublishInput: domain.PublishInput{Name: "样本记录.txt", Content: &initialText},
	})
	if err != nil || first.ID == "" || first.ArtifactID == "" || !first.Applied || first.SourceTaskID != f.task.ID || first.AuthorID != f.child.ID {
		t.Fatalf("same-task creation did not persist the delegated member and bound task: %+v, %v", first, err)
	}
	update := domain.ToolPublishInput{
		ToolWrite:    domain.ToolWrite{IdempotencyKey: "update-first-artifact"},
		PublishInput: domain.PublishInput{Name: "样本记录.txt", ArtifactID: first.ArtifactID, ExpectedVersionID: first.ID, Content: &updatedText},
	}
	current, err := publish(firstDelegate, update)
	if err != nil || current.ArtifactID != first.ArtifactID || current.ID == "" || current.ID == first.ID ||
		!current.Applied || current.SourceTaskID != f.task.ID || current.AuthorID != f.child.ID {
		t.Fatalf("same-task update did not produce an applied version with the original scope: %+v, %v", current, err)
	}
	if replay, err := publish(firstDelegate, update); err != nil || replay.ID != current.ID || !replay.Applied {
		t.Fatalf("same-task update replay = %s (%v), want the applied version %s", replay.ID, err, current.ID)
	}
	stopFirst()
	stopOwner()
	f.waitForSettled(t, firstDelegate.identity.TurnID)
	f.waitForSettled(t, owner.identity.TurnID)

	otherTask := libraryResponse[domain.Task](t, request(http.MethodPost, channel+"/tasks", "second-task", domain.TaskInput{
		Title: "核查另一批样本", Acceptance: "有一条可复核证据", AssigneeMemberID: f.owner.ID,
	}), http.StatusCreated)
	if otherTask.ID == f.task.ID || otherTask.ChannelID != f.task.ChannelID {
		t.Fatalf("expected a different task in the same channel, got task %s in channel %s", otherTask.ID, otherTask.ChannelID)
	}
	libraryResponse[domain.MessageResult](t, request(http.MethodPost, channel+"/messages", "second-discussion", domain.MessageInput{
		RecipientMemberIDs: []domain.ID{f.owner.ID}, Content: "讨论第二项草稿，先提请授权",
	}), http.StatusCreated)
	discussion := f.next(t)
	if discussion.identity.TaskID == f.task.ID {
		release(discussion)()
		f.waitForSettled(t, discussion.identity.TurnID)
		discussion = f.next(t)
	}
	stopDiscussion := release(discussion)
	if discussion.identity.TaskID != "" || discussion.identity.MemberID != f.owner.ID {
		t.Fatalf("expected the owner's channel discussion, got %+v", discussion.identity)
	}
	decision, err := policyMCP[domain.Decision](t, f.server, discussion.request.MCPToken, domain.ToolProposeTaskDecision, domain.ToolProposeDecisionInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "ask-second-authorization"}, TaskID: otherTask.ID, Question: "授权核查另一批样本",
	})
	if err != nil || decision.Kind != domain.AuthorizationDecision || decision.TaskID != otherTask.ID {
		t.Fatalf("expected authorization for the second task: %+v, %v", decision, err)
	}
	approve := 0
	libraryResponse[domain.Decision](t, request(http.MethodPost, "/api/v1/me/decisions/"+string(decision.ID)+"/answer", "authorize-second-task",
		domain.AnswerInput{Version: decision.Version, OptionIndex: &approve}), http.StatusOK)
	stopDiscussion()
	otherOwner := f.next(t)
	release(otherOwner)
	otherDelegate := delegate(otherTask, otherOwner)
	release(otherDelegate)

	otherText := "另一批样本的记录"
	update.IdempotencyKey = "update-from-second-task"
	update.ExpectedVersionID = current.ID
	update.Content = &otherText
	if _, err := publish(otherDelegate, update); !errors.Is(err, domain.Forbidden) {
		t.Errorf("publication from a different task returned %v, want forbidden", err)
	}
	artifactsPath := channel + "/artifacts"
	artifacts := libraryResponse[domain.Page[domain.Artifact]](t, request(http.MethodGet, artifactsPath, "", nil), http.StatusOK)
	if len(artifacts.Items) != 1 || artifacts.Items[0].ID != first.ArtifactID || artifacts.Items[0].CurrentVersionID != current.ID {
		t.Errorf("publication from a different task changed the current version: %+v", artifacts.Items)
	}
	versionsPath := artifactsPath + "/" + string(first.ArtifactID) + "/versions"
	versions := libraryResponse[domain.Page[domain.ArtifactVersion]](t, request(http.MethodGet, versionsPath, "", nil), http.StatusOK)
	if len(versions.Items) != 2 || !slices.ContainsFunc(versions.Items, func(v domain.ArtifactVersion) bool { return v.ID == first.ID }) ||
		!slices.ContainsFunc(versions.Items, func(v domain.ArtifactVersion) bool { return v.ID == current.ID }) {
		t.Errorf("expected exactly the two same-task versions, got %+v", versions.Items)
	}
	for _, want := range []struct {
		id   domain.ID
		text string
	}{{first.ID, initialText}, {current.ID, updatedText}} {
		content := libraryResponse[domain.ArtifactContent](t, request(http.MethodGet, versionsPath+"/"+string(want.id)+"/content", "", nil), http.StatusOK)
		if content.Version.ID != want.id || content.Content != want.text {
			t.Errorf("version %s has content %q, want %q", want.id, content.Content, want.text)
		}
	}
}
