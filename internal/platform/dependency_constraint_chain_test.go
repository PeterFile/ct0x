package platform_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestConstraintChangeWithdrawsTransitiveDependencySubmissions(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	channel := func(name string) fixture {
		t.Helper()
		other, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: name}, key(name))
		if err != nil {
			t.Fatal(err)
		}
		copy := f
		copy.scope.ChannelID = other.ID
		return copy
	}
	type node struct {
		scope   domain.Scope
		task    domain.Task
		path    string
		version domain.ArtifactVersion
		sub     domain.Submission
		pin     domain.DependencyPin
		grant   domain.ArtifactReadGrant
	}
	create := func(f fixture, name string, submit bool, sources ...node) node {
		t.Helper()
		dest := channelAPI(f.scope)
		n := node{scope: f.scope}
		in := domain.TaskInput{Title: name, Acceptance: "核对交付"}
		for _, source := range sources {
			in.Dependencies = append(in.Dependencies, domain.DependencyInput{
				SourceChannel:    domain.SourceChannel{SourceProjectID: source.scope.ProjectID, SourceChannelID: source.scope.ChannelID},
				DependencyTaskID: source.task.ID,
				ReadyWhen:        domain.DependencySubmitted,
				Pin:              &source.pin,
			})
		}
		sliceRequest(t, h, "POST", dest+"/tasks", in, name, 201, &n.task)
		n.path = dest + "/tasks/" + string(n.task.ID)
		worker := f.member(t, name+"执行者", domain.Permanent)
		attempt := sliceAssign(t, f, n.task, worker, submit)
		for _, source := range sources {
			sliceRequest(t, h, "POST", dest+"/artifact-read-grants", sliceGrant(source.scope, n.task, worker, source.version),
				name+"-grant-"+source.task.Title, 201, &n.grant)
		}
		if submit {
			n.version = slicePublish(t, h, f, n.task, name+"成果正文", domain.ArtifactVersion{})
			ref := domain.ArtifactRef{ArtifactID: n.version.ArtifactID, VersionID: n.version.ID}
			sliceRequest(t, h, "POST", n.path+"/submissions", domain.SubmissionInput{AttemptID: attempt.ID, Summary: name + "交付", Artifacts: []domain.ArtifactRef{ref}},
				name+"-submit", 201, &n.sub)
			n.pin = slicePin(n.sub, n.version)
		}
		return n
	}
	bChannel, cChannel, dChannel := channel("B群"), channel("C群"), channel("D群")
	a := create(f, "A", true)
	b := create(bChannel, "B", true, a)
	parallel := create(bChannel, "B2", true, a)
	c := create(cChannel, "C", true, b, parallel)
	d := create(dChannel, "D", false, c)
	awaitingReview := create(dChannel, "等待验收", true, c)
	accepted := create(bChannel, "已接纳", true, a)
	sliceRequest(t, h, "POST", accepted.path+"/reviews", domain.ReviewInput{SubmissionID: accepted.sub.ID, Outcome: domain.ReviewAccepted},
		"accept unchanged branch", 201, nil)
	unchanged := create(dChannel, "依赖已接纳成果", false, accepted)
	inboxPath := "/api/v1/me/pending-decisions?project_id=" + string(d.scope.ProjectID) + "&channel_id=" + string(d.scope.ChannelID)
	var pending domain.Page[domain.Decision]
	sliceRequest(t, h, "GET", inboxPath, nil, "", 200, &pending)
	if len(pending.Items) != 1 || pending.Items[0].Question.SubmissionID != awaitingReview.sub.ID {
		t.Fatalf("missing review before constraint change: %+v", pending.Items)
	}
	oldDecision := pending.Items[0]

	input := domain.WorkInput{Content: "来源频道私有原文", Constraint: "必须核对来源频道私有约束"}
	var changed, replay domain.TaskWorkInput
	sliceRequest(t, h, "POST", a.path+"/work-inputs", input, "change constraint", 201, &changed)
	sliceRequest(t, h, "POST", a.path+"/work-inputs", input, "change constraint", 201, &replay)
	if changed.ID == "" || changed.ID != replay.ID {
		t.Fatalf("constraint replay changed the receipt: %s, %s", changed.ID, replay.ID)
	}

	t.Run("start with stale transitive pin", func(t *testing.T) {
		sliceRequest(t, h, "POST", d.path+"/attempts", domain.AttemptInput{}, "start with stale transitive pin", 409, nil)
		var attempts domain.Page[domain.Attempt]
		sliceRequest(t, h, "GET", d.path+"/attempts", nil, "", 200, &attempts)
		if len(attempts.Items) != 0 {
			t.Fatalf("rejected start created attempts: %+v", attempts.Items)
		}
	})
	t.Run("review using stale transitive pin", func(t *testing.T) {
		var pending domain.Page[domain.Decision]
		sliceRequest(t, h, "GET", inboxPath, nil, "", 200, &pending)
		if len(pending.Items) != 0 {
			t.Errorf("obsolete transitive review remains pending: %+v", pending.Items)
		}
		accept := domain.ReviewInput{SubmissionID: awaitingReview.sub.ID, Outcome: domain.ReviewAccepted}
		sliceRequest(t, h, "POST", awaitingReview.path+"/reviews", accept, "accept stale transitive result", 412, nil)
		sliceRequest(t, h, "POST", "/api/v1/me/decisions/"+string(oldDecision.ID)+"/answer",
			domain.AnswerInput{Version: oldDecision.Version, Review: &accept}, "answer stale transitive review", 412, nil)
	})
	for _, n := range []node{b, parallel, c, d, awaitingReview} {
		var current domain.TaskDetails
		body := sliceRequest(t, h, "GET", n.path, nil, "", 200, &current)
		if current.Revision != n.task.Revision || current.Status != domain.TaskOpen || current.CurrentSubmissionID != "" || len(current.Impacts) != 1 {
			t.Errorf("%s did not record one withdrawal: status=%s current=%s impacts=%+v", n.task.Title, current.Status,
				current.CurrentSubmissionID, current.Impacts)
			continue
		}
		impact := current.Impacts[0]
		if impact.Kind != "stale_pinned_dependency" || impact.TaskID != n.task.ID || impact.AffectedSubmissionID != n.sub.ID {
			t.Errorf("%s has the wrong impact: %+v", n.task.Title, impact)
		}
		if len(current.Pins) != len(n.task.Dependencies) {
			t.Fatalf("%s lost a dependency: %+v", n.task.Title, current.Pins)
		}
		for _, old := range n.task.Dependencies {
			found := false
			for _, dep := range current.Pins {
				found = found || dep.DependencyTaskID == old.DependencyTaskID && dep.Pin != nil && *dep.Pin == *old.Pin
			}
			if !found {
				t.Errorf("%s lost its exact pin: %+v", n.task.Title, old)
			}
		}
		var notices domain.Page[domain.Message]
		body += sliceRequest(t, h, "GET", channelAPI(n.scope)+"/history?message_id="+string(impact.NoticeMessageID), nil, "", 200, &notices)
		if len(notices.Items) != 1 || notices.Items[0].ThreadID != n.task.ThreadID || notices.Items[0].SourceKind != domain.SourcePlatform ||
			strings.Contains(body, input.Constraint) || strings.Contains(body, string(changed.ID)) {
			t.Errorf("%s did not get a scoped notice: %+v", n.task.Title, notices.Items)
		}
	}

	var historical domain.Page[domain.Submission]
	sliceRequest(t, h, "GET", c.path+"/submissions", nil, "", 200, &historical)
	if len(historical.Items) != 1 || historical.Items[0].ID != c.sub.ID ||
		len(historical.Items[0].Artifacts) != 1 || historical.Items[0].Artifacts[0] != c.pin.ArtifactRef {
		t.Fatalf("withdrawal changed historical submission: %+v", historical.Items)
	}
	content := versionAPI(d.scope, c.version) + "?thread_id=" + string(d.task.ThreadID) + "&read_grant_id=" + string(d.grant.ID)
	if body := sliceRequest(t, h, "GET", content, nil, "", 200, nil); !strings.Contains(body, "C成果正文") {
		t.Fatal("explicit grant lost the ability to read the original artifact version")
	}
	var preserved domain.TaskDetails
	sliceRequest(t, h, "GET", accepted.path, nil, "", 200, &preserved)
	if preserved.Status != domain.TaskAccepted || preserved.CurrentSubmissionID != accepted.sub.ID || len(preserved.Impacts) != 0 {
		t.Fatalf("accepted branch changed: %+v", preserved)
	}
	sliceRequest(t, h, "POST", unchanged.path+"/attempts", domain.AttemptInput{}, "start unchanged branch", 201, nil)
}

func TestReopenedTransitiveDependencyRejectsWithdrawnAncestor(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	other := sliceChannel(t, f, false)
	dest := channelAPI(f.scope)
	source := channelAPI(other.scope)

	a := sliceTask(t, h, f, "旧库 A", nil)
	aVersion := slicePublish(t, h, f, a, "旧库 A 成果", domain.ArtifactVersion{})
	aPin := slicePin(sliceSubmit(t, h, f, a, aVersion), aVersion)
	b := sliceTask(t, h, other, "旧库 B", sliceDependency(f.scope, a, &aPin))
	bVersion := slicePublish(t, h, other, b, "旧库 B 成果", domain.ArtifactVersion{})
	bPin := slicePin(sliceSubmit(t, h, other, b, bVersion), bVersion)
	c := sliceTask(t, h, f, "旧库 C", sliceDependency(other.scope, b, &bPin))
	cVersion := slicePublish(t, h, f, c, "旧库 C 成果", domain.ArtifactVersion{})
	cSub := sliceSubmit(t, h, f, c, cVersion)
	cPin := slicePin(cSub, cVersion)
	d := sliceTask(t, h, other, "旧库 D", sliceDependency(f.scope, c, &cPin))
	worker := other.member(t, "旧库 D 执行者", domain.Permanent)
	sliceAssign(t, other, d, worker, false)
	sliceRequest(t, h, "POST", source+"/artifact-read-grants", sliceGrant(f.scope, d, worker, cVersion), "grant original C", 201, nil)
	inReview := sliceTask(t, h, other, "旧库待验收", sliceDependency(f.scope, c, &cPin))
	oldSubmission := sliceSubmit(t, h, other, inReview)

	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		root, err := tx.Task(f.scope, a.ID)
		if err != nil {
			return err
		}
		root.Revision++
		root.Status, root.ActiveAttemptID, root.CurrentSubmissionID = domain.TaskOpen, "", ""
		if err := tx.SaveTask(root.Task); err != nil {
			return err
		}
		direct, err := tx.Task(other.scope, b.ID)
		if err != nil {
			return err
		}
		direct.Status, direct.CurrentSubmissionID = domain.TaskOpen, ""
		return tx.SaveTask(direct.Task)
	}); err != nil {
		t.Fatal(err)
	}
	reopenFixture(t, &f)
	h = sliceRoutes(t, f)

	t.Run("start with a withdrawn ancestor", func(t *testing.T) {
		sliceRequest(t, h, "POST", source+"/tasks/"+string(d.ID)+"/attempts", domain.AttemptInput{}, "start with old chain", 409, nil)
	})
	t.Run("review with a withdrawn ancestor", func(t *testing.T) {
		path := source + "/tasks/" + string(inReview.ID) + "/reviews"
		accept := domain.ReviewInput{SubmissionID: oldSubmission.ID, Outcome: domain.ReviewAccepted}
		sliceRequest(t, h, "POST", path, accept, "accept with old chain", 412, nil)
		reject := domain.ReviewInput{SubmissionID: oldSubmission.ID, Outcome: domain.ReviewRejected, Reason: "重新核对依赖"}
		sliceRequest(t, h, "POST", path, reject, "reject with old chain", 201, nil)
	})
	var original domain.TaskDetails
	sliceRequest(t, h, "GET", dest+"/tasks/"+string(c.ID), nil, "", 200, &original)
	if original.Status != domain.TaskSubmitted || original.CurrentSubmissionID != cSub.ID || len(original.Impacts) != 0 {
		t.Fatalf("readiness checks changed the historical pending submission: %+v", original)
	}
}
