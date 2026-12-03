package platform_test

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestUnpinnedAcceptedDependencyRebindsToDirectRepair(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	tasks := channelAPI(f.scope) + "/tasks/"
	upstream := sliceTask(t, h, f, "原上游", nil)
	downstream := sliceTask(t, h, f, "等待接纳的下游", domain.DependencyInput{
		DependencyTaskID: upstream.ID, ReadyWhen: domain.DependencyAccepted,
	})
	owner := f.member(t, "原上游负责人", domain.Permanent)
	sliceAssign(t, f, upstream, owner, false)
	sliceAssign(t, f, downstream, f.member(t, "下游负责人", domain.Permanent), false)
	downstreamPath := tasks + string(downstream.ID)
	upstreamPath := tasks + string(upstream.ID)
	rebindPath := downstreamPath + "/dependencies/" + string(upstream.ID) + "/rebind"
	sliceRequest(t, h, "POST", downstreamPath+"/attempts", domain.AttemptInput{}, "before upstream acceptance", 409, nil)

	start := func(taskPath, key string) domain.Attempt {
		t.Helper()
		var attempt domain.Attempt
		sliceRequest(t, h, "POST", taskPath+"/attempts", domain.AttemptInput{}, key, 201, &attempt)
		return attempt
	}
	submit := func(taskPath, summary string, attempt domain.Attempt, version domain.ArtifactVersion) domain.Submission {
		t.Helper()
		var sub domain.Submission
		sliceRequest(t, h, "POST", taskPath+"/submissions", domain.SubmissionInput{AttemptID: attempt.ID, Summary: summary,
			Artifacts: []domain.ArtifactRef{{ArtifactID: version.ArtifactID, VersionID: version.ID}}}, summary, 201, &sub)
		return sub
	}

	firstAttempt := start(upstreamPath, "first upstream attempt")
	firstVersion := slicePublish(t, h, f, upstream, "第一次原成果", domain.ArtifactVersion{})
	firstSubmission := submit(upstreamPath, "第一次原提交", firstAttempt, firstVersion)
	firstPin := slicePin(firstSubmission, firstVersion)
	pinned := sliceTask(t, h, f, "已钉选另一原提交的下游", domain.DependencyInput{
		DependencyTaskID: upstream.ID, ReadyWhen: domain.DependencyAccepted, Pin: &firstPin,
	})
	sliceRequest(t, h, "POST", upstreamPath+"/reviews", domain.ReviewInput{SubmissionID: firstSubmission.ID,
		Outcome: domain.ReviewRejected, Reason: "原任务继续尝试"}, "reject first submission", 201, nil)

	secondAttempt := start(upstreamPath, "second upstream attempt")
	sliceRequest(t, h, "POST", upstreamPath+"/submissions", domain.SubmissionInput{AttemptID: firstAttempt.ID, Summary: "重用旧尝试"},
		"submit old attempt", 409, nil)
	original := slicePublish(t, h, f, upstream, "被拒收的原成果", firstVersion)
	sub := submit(upstreamPath, "被拒收的原提交", secondAttempt, original)
	var rejected domain.Review
	sliceRequest(t, h, "POST", upstreamPath+"/reviews", domain.ReviewInput{SubmissionID: sub.ID,
		Outcome: domain.ReviewRejected, Reason: "请另建修复任务", Repair: true}, "reject with repair", 201, &rejected)
	var repair domain.TaskDetails
	repairPath := tasks + string(rejected.RepairTaskID)
	sliceRequest(t, h, "GET", repairPath, nil, "", 200, &repair)
	if len(repair.Lineage) != 1 || repair.Lineage[0].Kind != "repair" ||
		repair.Lineage[0].ChildTaskID != repair.ID || repair.Lineage[0].ParentTaskID != upstream.ID ||
		repair.Lineage[0].ParentSubmissionID != sub.ID || repair.Lineage[0].ParentReviewID != rejected.ID {
		t.Fatalf("repair has no direct rejection lineage: %+v", repair.Lineage)
	}

	artifact := slicePublish(t, h, f, repair.Task, "新版修复成果", domain.ArtifactVersion{})
	repaired := submit(repairPath, "待接纳的修复提交", start(repairPath, "start repair"), artifact)
	repairPin := slicePin(repaired, artifact)
	unrelated := sliceTask(t, h, f, "无关同频道任务", nil)
	unrelatedVersion := slicePublish(t, h, f, unrelated, "无关任务成果", domain.ArtifactVersion{})
	unrelatedSubmission := sliceSubmit(t, h, f, unrelated, unrelatedVersion)
	sliceRequest(t, h, "POST", tasks+string(unrelated.ID)+"/reviews", domain.ReviewInput{SubmissionID: unrelatedSubmission.ID,
		Outcome: domain.ReviewAccepted}, "accept unrelated", 201, nil)
	sliceRequest(t, h, "POST", rebindPath, slicePin(sub, original), "rejected original", 409, nil)
	sliceRequest(t, h, "POST", rebindPath, slicePin(unrelatedSubmission, unrelatedVersion), "unrelated task", 412, nil)
	t.Run("requires acceptance", func(t *testing.T) {
		sliceRequest(t, h, "POST", rebindPath, repairPin, "unaccepted repair", 409, nil)
	})

	sliceRequest(t, h, "POST", repairPath+"/reviews", domain.ReviewInput{SubmissionID: repaired.ID,
		Outcome: domain.ReviewAccepted}, "accept repair", 201, nil)
	sliceRequest(t, h, "POST", tasks+string(pinned.ID)+"/dependencies/"+string(upstream.ID)+"/rebind", repairPin, "wrong parent submission", 412, nil)
	sliceRequest(t, h, "POST", rebindPath, slicePin(repaired, original), "wrong repair version", 412, nil)
	other := sliceChannel(t, f, true)
	otherTask := sliceTask(t, h, other, "其他项目的上游", nil)
	otherVersion := slicePublish(t, h, other, otherTask, "其他项目的成果", domain.ArtifactVersion{})
	otherSub := sliceSubmit(t, h, other, otherTask, otherVersion)
	sliceRequest(t, h, "POST", rebindPath, slicePin(otherSub, otherVersion), "outside source scope", 404, nil)
	sliceRequest(t, h, "POST", channelAPI(other.scope)+"/tasks", domain.TaskInput{Title: "未钉选跨项目依赖", Acceptance: "核对",
		Dependencies: []domain.DependencyInput{{SourceChannel: domain.SourceChannel{SourceProjectID: f.scope.ProjectID, SourceChannelID: f.scope.ChannelID},
			DependencyTaskID: upstream.ID, ReadyWhen: domain.DependencyAccepted}}}, "unpinned cross scope", 400, nil)

	t.Run("existing repair dependency", func(t *testing.T) {
		var dependent domain.Task
		sliceRequest(t, h, "POST", channelAPI(f.scope)+"/tasks", domain.TaskInput{Title: "已有修复依赖", Acceptance: "核对",
			Dependencies: []domain.DependencyInput{
				{DependencyTaskID: upstream.ID, ReadyWhen: domain.DependencyAccepted},
				{DependencyTaskID: repair.ID, ReadyWhen: domain.DependencyAccepted, Pin: &repairPin},
			}}, "two existing dependencies", 201, &dependent)
		path := tasks + string(dependent.ID)
		sliceRequest(t, h, "POST", path+"/dependencies/"+string(upstream.ID)+"/rebind", repairPin, "duplicate repair edge", 409, nil)
		var detail domain.TaskDetails
		sliceRequest(t, h, "GET", path, nil, "", 200, &detail)
		if len(detail.Pins) != 2 {
			t.Fatalf("failed rebind changed dependency count: %+v", detail.Pins)
		}
		for _, dep := range detail.Pins {
			if dep.ReboundAt != nil || (dep.DependencyTaskID == upstream.ID && dep.Pin != nil) {
				t.Fatalf("failed rebind changed the original dependency: %+v", dep)
			}
		}
	})

	var rebound domain.Dependency
	response := sliceRequest(t, h, "POST", rebindPath, repairPin, "rebind accepted repair", 200, &rebound)
	if rebound.Pin == nil || *rebound.Pin != repairPin || rebound.DependencyTaskID != repair.ID ||
		rebound.ReadyWhen != domain.DependencyAccepted || rebound.ReboundAt == nil || rebound.ReboundFromVersionID != "" ||
		rebound.SourceChannel.Scope() != f.scope || !rebound.CreatedAt.Equal(downstream.CreatedAt) {
		t.Fatalf("rebind changed dependency metadata or selected the wrong source: %+v", rebound)
	}
	if replay := sliceRequest(t, h, "POST", rebindPath, repairPin, "rebind accepted repair", 200, nil); replay != response {
		t.Fatalf("replaying at the original URI yielded %s, want %s", replay, response)
	}
	sliceRequest(t, h, "POST", rebindPath, slicePin(sub, original), "rebind accepted repair", 409, nil)
	sliceRequest(t, h, "POST", rebindPath, repairPin, "new request to former edge", 404, nil)
	start(downstreamPath, "after repair rebind")

	var detail domain.TaskDetails
	sliceRequest(t, h, "GET", downstreamPath, nil, "", 200, &detail)
	if len(detail.Pins) != 1 || detail.Pins[0].Pin == nil || *detail.Pins[0].Pin != repairPin ||
		detail.Pins[0].DependencyTaskID != repair.ID || detail.Pins[0].ReboundAt == nil || !rebound.ReboundAt.Equal(*detail.Pins[0].ReboundAt) {
		t.Fatalf("task did not retain the single repaired dependency after starting: %+v", detail.Pins)
	}
	sliceRequest(t, h, "GET", versionAPI(f.scope, original), nil, "", 200, nil)
	sliceRequest(t, h, "GET", versionAPI(f.scope, artifact), nil, "", 200, nil)
}
