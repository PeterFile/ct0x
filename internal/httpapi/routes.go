package httpapi

import (
	"net/http"
	"strings"

	"agentworkspace/internal/domain"
)

const worktreeDiscardPath = attemptPath + "/worktree/discard"

func restRoutes(s domain.Service) []Route {
	return []Route{
		usageRoute(s),
		read("/api/v1/workspace", "", func(q request) (domain.Workspace, error) {
			return s.Workspace(q.ctx)
		}),
		read("/api/v1/providers", "", func(q request) ([]domain.ProviderStatus, error) {
			return s.Providers(q.ctx)
		}),
		read("/api/v1/providers/candidates", "", func(q request) ([]domain.ProviderInstallations, error) {
			return s.ProviderInstallations(q.ctx)
		}),
		read("/api/v1/skills", pageFields+" "+scopeFields+" "+"q", func(q request) (domain.Page[domain.SkillSnapshot], error) {
			return s.Skills(q.ctx, q.scope, q.query.Get("q"), q.page)
		}),
		read("/api/v1/skills/{skill}", scopeFields, func(q request) (domain.SkillSnapshot, error) {
			return s.Skill(q.ctx, q.scope, q.id("skill"))
		}),
		read("/api/v1/agent-profiles", pageFields, func(q request) (domain.Page[domain.AgentProfile], error) {
			return s.Profiles(q.ctx, q.page)
		}),
		read("/api/v1/projects", pageFields, func(q request) (domain.Page[domain.Project], error) {
			return s.Projects(q.ctx, q.page)
		}),
		read("/api/v1/me/inbox", "", func(q request) ([]domain.InboxChannel, error) {
			return s.Inbox(q.ctx)
		}),
		read(channelPath+"/inbox", pageFields+" mentions", func(q request) (domain.Page[domain.InboxMessage], error) {
			switch q.query.Get("mentions") {
			case "", "false", "true":
				return s.InboxMessages(q.ctx, q.scope, q.query.Get("mentions") == "true", q.page)
			default:
				return domain.Page[domain.InboxMessage]{}, domain.Invalid
			}
		}),
		read("/api/v1/me/pending-decisions", pageFields+" "+scopeFields+" status", func(q request) (domain.Page[domain.Decision], error) {
			switch status := q.query.Get("status"); status {
			case "", string(domain.DecisionOpen):
				return s.PendingDecisions(q.ctx, q.scope, q.page)
			case string(domain.DecisionAnswered):
				return s.DecisionReceipts(q.ctx, q.scope, q.page)
			default:
				return domain.Page[domain.Decision]{}, domain.Invalid
			}
		}),
		read("/api/v1/me/unknown-attempts", pageFields+" "+scopeFields, func(q request) (domain.Page[domain.UnknownAttempt], error) {
			return s.UnknownAttempts(q.ctx, q.scope, q.page)
		}),
		read("/api/v1/me/agent-runs", pageFields+" "+scopeFields+" "+"member_id", func(q request) (domain.Page[domain.AgentRun], error) {
			return s.AgentRuns(q.ctx, q.scope, domain.ID(q.query.Get("member_id")), q.page)
		}),
		read("/api/v1/me/agent-runs/{run}", "", func(q request) (domain.AgentRun, error) {
			return s.AgentRun(q.ctx, q.id("run"))
		}),
		read("/api/v1/me/agent-runs/{run}/trace", "", func(q request) (domain.RunTrace, error) {
			return s.AgentRunTrace(q.ctx, q.id("run"))
		}),
		read("/api/v1/me/agent-runs/{run}/activity", pageFields, func(q request) (domain.RunActivity, error) {
			return s.AgentRunActivity(q.ctx, q.id("run"), q.page)
		}),
		read(projectPath, "", func(q request) (domain.Project, error) {
			return s.Project(q.ctx, q.id("project"))
		}),
		read(projectPath+"/changes", pageFields+" channel_id task_id run_id message_ids", func(q request) (domain.Page[domain.RunChanges], error) {
			query := domain.ChangesQuery{PageQuery: q.page, TaskID: domain.ID(q.query.Get("task_id")), RunID: domain.ID(q.query.Get("run_id"))}
			for _, key := range []string{"task_id", "run_id"} {
				if q.query.Has(key) && (q.query.Get(key) == "" || !bounded(q.query.Get(key), 256)) {
					return domain.Page[domain.RunChanges]{}, domain.Invalid
				}
			}
			if q.query.Has("message_ids") {
				for id := range strings.SplitSeq(q.query.Get("message_ids"), ",") {
					if id == "" || !bounded(id, 256) || len(query.MessageIDs) == 50 {
						return domain.Page[domain.RunChanges]{}, domain.Invalid
					}
					query.MessageIDs = append(query.MessageIDs, domain.ID(id))
				}
			}
			return s.Changes(q.ctx, q.scope, query)
		}),
		read(projectPath+"/changes/{run}/file", "key", func(q request) (domain.WorktreeDiffPage, error) {
			key := q.query.Get("key")
			if !worktreeDigest(key) {
				return domain.WorktreeDiffPage{}, domain.Invalid
			}
			return s.ChangeFile(q.ctx, q.scope.ProjectID, q.id("run"), key)
		}),
		read(projectPath+"/channels", pageFields, func(q request) (domain.Page[domain.Channel], error) {
			return s.Channels(q.ctx, q.id("project"), q.page)
		}),
		read(channelPath, "", func(q request) (domain.Channel, error) {
			return s.Channel(q.ctx, q.scope)
		}),
		read(channelByNamePath, "", func(q request) (domain.Channel, error) {
			return s.ChannelByName(q.ctx, q.id("project"), q.r.PathValue("name"))
		}),
		read(channelPath+"/members", pageFields+" include_left", func(q request) (domain.Page[domain.Member], error) {
			switch q.query.Get("include_left") {
			case "", "false":
				return s.Members(q.ctx, q.scope, q.page)
			case "true":
				return s.MemberDirectory(q.ctx, q.scope, q.page)
			default:
				return domain.Page[domain.Member]{}, domain.Invalid
			}
		}),
		read(channelPath+"/members/{member}/work", pageFields, func(q request) (domain.Page[domain.MemberWorkItem], error) {
			return s.MemberWork(q.ctx, q.scope, q.id("member"), q.page)
		}),
		read(messagesPath, pageFields+" q message_id after_sequence", func(q request) (domain.Page[domain.Message], error) {
			return s.History(q.ctx, q.scope, q.history)
		}),
		read(channelPath+"/history", pageFields+" q message_id after_sequence", func(q request) (domain.Page[domain.Message], error) {
			return s.History(q.ctx, q.scope, q.history)
		}),
		read(channelPath+"/submission-receipts", "message_ids", func(q request) ([]domain.SubmissionReceipt, error) {
			var ids []domain.ID
			for id := range strings.SplitSeq(q.query.Get("message_ids"), ",") {
				if len(ids) == 50 || id == "" || !bounded(id, 256) {
					return nil, domain.Invalid
				}
				ids = append(ids, domain.ID(id))
			}
			return s.SubmissionReceipts(q.ctx, q.scope, ids)
		}),
		read(channelPath+"/policy", "", func(q request) (domain.Policy, error) {
			return s.Policy(q.ctx, q.scope)
		}),
		read(channelPath+"/workspace-grants", pageFields, func(q request) (domain.Page[domain.WorkspaceGrant], error) {
			return s.Grants(q.ctx, q.scope, q.page)
		}),
		read(channelPath+"/artifact-read-grants", pageFields, func(q request) (domain.Page[domain.ArtifactReadGrant], error) {
			return s.ArtifactGrants(q.ctx, q.scope, q.page)
		}),
		read(channelPath+"/sessions", pageFields, func(q request) (domain.Page[domain.Session], error) {
			return s.Sessions(q.ctx, q.scope, q.page)
		}),
		read(channelPath+"/sessions/{session}/context", pageFields, func(q request) (domain.SessionContext, error) {
			return s.SessionContext(q.ctx, q.scope, q.id("session"), q.page)
		}),
		read(channelPath+"/tasks", pageFields, func(q request) (domain.Page[domain.Task], error) {
			return s.Tasks(q.ctx, q.scope, q.page)
		}),
		read(taskPath, "", func(q request) (domain.TaskDetails, error) {
			return s.Task(q.ctx, q.scope, q.id("task"))
		}),
		read(taskPath+"/attempts", pageFields, func(q request) (domain.Page[domain.Attempt], error) {
			return s.Attempts(q.ctx, q.scope, q.id("task"), q.page)
		}),
		read(worktreeDiscardPath, "", func(q request) (domain.WorktreeDiscardPreview, error) {
			return s.WorktreeDiscardPreview(q.ctx, q.id("project"), q.id("attempt"))
		}),
		read(attemptPath+"/worktree", "start revision", func(q request) (domain.WorktreeReview, error) {
			start, err := worktreeStart(q.query.Get("start"))
			if err != nil {
				return domain.WorktreeReview{}, err
			}
			revision := q.query.Get("revision")
			if q.query.Has("revision") && !worktreeDigest(revision) {
				return domain.WorktreeReview{}, domain.Invalid
			}
			return s.WorktreeReview(q.ctx, q.id("project"), q.id("attempt"), domain.WorktreeReviewQuery{Start: start, Revision: revision})
		}),
		read(attemptPath+"/worktree/file", "revision key cursor", func(q request) (domain.WorktreeDiffPage, error) {
			revision, fileKey := q.query.Get("revision"), q.query.Get("key")
			if !worktreeDigest(revision) || !worktreeDigest(fileKey) {
				return domain.WorktreeDiffPage{}, domain.Invalid
			}
			offset, digest, err := worktreeDiffCursor(q.query.Get("cursor"))
			if err != nil {
				return domain.WorktreeDiffPage{}, err
			}
			return s.WorktreeDiffFile(q.ctx, q.id("project"), q.id("attempt"), revision, fileKey, offset, digest)
		}),
		read(worktreeThreeWayPath, "revision", func(q request) (domain.WorktreeMergePlan, error) {
			revision := q.query.Get("revision")
			if !worktreeDigest(revision) {
				return domain.WorktreeMergePlan{}, domain.Invalid
			}
			return s.WorktreeThreeWay(q.ctx, q.id("project"), q.id("attempt"), revision)
		}),
		read(worktreeThreeWayDiffPath, "revision version file cursor", func(q request) (domain.WorktreeDiffPage, error) {
			revision, version, file := q.query.Get("revision"), q.query.Get("version"), q.query.Get("file")
			if !worktreeDigest(revision) || !worktreeDigest(version) || !worktreeDigest(file) {
				return domain.WorktreeDiffPage{}, domain.Invalid
			}
			offset, digest, err := worktreeDiffCursor(q.query.Get("cursor"))
			if err != nil {
				return domain.WorktreeDiffPage{}, err
			}
			return s.WorktreeThreeWayDiff(q.ctx, q.id("project"), q.id("attempt"), revision, version, file, offset, digest)
		}),
		{http.MethodGet, worktreePatchPath, downloadWorktreePatch(s)},
		read(taskPath+"/work-inputs", pageFields, func(q request) (domain.Page[domain.TaskWorkInput], error) {
			return s.WorkInputs(q.ctx, q.scope, q.id("task"), q.page)
		}),
		read(taskPath+"/delegations", pageFields, func(q request) (domain.Page[domain.WorkDelegation], error) {
			return s.Delegations(q.ctx, q.scope, q.id("task"), q.page)
		}),
		read(taskPath+"/reports", pageFields, func(q request) (domain.Page[domain.WorkReport], error) {
			return s.WorkReports(q.ctx, q.scope, q.id("task"), q.page)
		}),
		read(taskPath+"/submissions", pageFields, func(q request) (domain.Page[domain.Submission], error) {
			return s.Submissions(q.ctx, q.scope, q.id("task"), q.page)
		}),
		read(taskPath+"/verifications", pageFields, func(q request) (domain.Page[domain.Verification], error) {
			return s.Verifications(q.ctx, q.scope, q.id("task"), q.page)
		}),
		read(taskPath+"/verification-candidates", pageFields+" submission_id", func(q request) (domain.VerificationCandidatePage, error) {
			submission := q.query.Get("submission_id")
			if submission == "" || !bounded(submission, 256) {
				return domain.VerificationCandidatePage{}, domain.Invalid
			}
			return s.VerificationCandidates(q.ctx, q.scope, q.id("task"), domain.ID(submission), q.page)
		}),
		read(taskPath+"/reviews", pageFields, func(q request) (domain.Page[domain.Review], error) {
			return s.Reviews(q.ctx, q.scope, q.id("task"), q.page)
		}),
		read(channelPath+"/artifacts", pageFields, func(q request) (domain.Page[domain.Artifact], error) {
			return s.Artifacts(q.ctx, q.scope, q.page)
		}),
		read(channelPath+"/artifacts/{artifact}/versions", pageFields, func(q request) (domain.Page[domain.ArtifactVersion], error) {
			return s.ArtifactVersions(q.ctx, q.scope, q.id("artifact"), q.page)
		}),
		read(versionPath+"/content", "read_grant_id", func(q request) (domain.ArtifactContent, error) {
			ref := domain.ArtifactRef{ArtifactID: q.id("artifact"), VersionID: q.id("version")}
			if q.query.Has("read_grant_id") {
				return s.GrantedArtifactContent(q.ctx, q.scope, ref, domain.ID(q.query.Get("read_grant_id")))
			}
			return s.ArtifactContent(q.ctx, q.scope, ref)
		}),
		read(versionPath+"/diff", "against", func(q request) (domain.ArtifactDiff, error) {
			return s.ArtifactDiff(q.ctx, q.scope, domain.ArtifactRef{ArtifactID: q.id("artifact"), VersionID: q.id("version")}, domain.ID(q.query.Get("against")))
		}),
		read(projectPath+"/project-experiences", pageFields+" "+"q"+" "+"channel_id", func(q request) (domain.Page[domain.ProjectExperience], error) {
			return s.Experiences(q.ctx, q.scope, q.query.Get("q"), q.page)
		}),
		change(http.MethodPost, "/api/v1/providers/reprobe", "", http.StatusOK, func(q request, _ noBody, _ domain.Mutation) ([]domain.ProviderStatus, error) {
			return s.ReprobeProviders(q.ctx)
		}),
		change(http.MethodPost, "/api/v1/providers/{provider}/selection", "", http.StatusOK, func(q request, body domain.ProviderBinary, mutation domain.Mutation) (domain.ProviderBinary, error) {
			return s.SelectProviderBinary(q.ctx, string(q.id("provider")), body, mutation)
		}),
		change(http.MethodPost, "/api/v1/providers/pi/connection", "", http.StatusOK, func(q request, body domain.PiModel, mutation domain.Mutation) (domain.PiModel, error) {
			return s.SelectPiModel(q.ctx, body, mutation)
		}),
		change(http.MethodPost, "/api/v1/skills", "", http.StatusCreated, func(q request, body domain.SkillInput, mutation domain.Mutation) (domain.SkillSnapshot, error) {
			return s.SaveSkill(q.ctx, body, mutation)
		}),
		change(http.MethodPost, "/api/v1/agent-profiles", "", http.StatusCreated, func(q request, body domain.ProfileInput, mutation domain.Mutation) (domain.AgentProfile, error) {
			return s.SaveProfile(q.ctx, "", body, mutation)
		}),
		change(http.MethodPut, "/api/v1/agent-profiles/{profile}", "", http.StatusOK, func(q request, body domain.ProfileInput, mutation domain.Mutation) (domain.AgentProfile, error) {
			return s.SaveProfile(q.ctx, q.id("profile"), body, mutation)
		}),
		change(http.MethodDelete, "/api/v1/agent-profiles/{profile}", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.AgentProfile, error) {
			return s.ArchiveProfile(q.ctx, q.id("profile"), mutation)
		}),
		change(http.MethodPost, "/api/v1/projects", "", http.StatusCreated, func(q request, body domain.ProjectInput, mutation domain.Mutation) (domain.Project, error) {
			return s.CreateProject(q.ctx, body, mutation)
		}),
		change(http.MethodPatch, projectPath, "", http.StatusOK, func(q request, body domain.ScopeUpdate, mutation domain.Mutation) (domain.Project, error) {
			return s.UpdateProject(q.ctx, q.id("project"), body, mutation)
		}),
		change(http.MethodPatch, channelPath, "", http.StatusOK, func(q request, body domain.ScopeUpdate, mutation domain.Mutation) (domain.Channel, error) {
			return s.UpdateChannel(q.ctx, q.scope, body, mutation)
		}),
		change(http.MethodDelete, projectPath, "", http.StatusOK, func(q request, body domain.ScopeDeleteInput, mutation domain.Mutation) (domain.ScopeDeleteReceipt, error) {
			return s.DeleteScope(q.ctx, domain.Scope{ProjectID: q.id("project")}, body, mutation)
		}),
		change(http.MethodDelete, channelPath, "", http.StatusOK, func(q request, body domain.ScopeDeleteInput, mutation domain.Mutation) (domain.ScopeDeleteReceipt, error) {
			return s.DeleteScope(q.ctx, q.scope, body, mutation)
		}),
		change(http.MethodPost, "/api/v1/me/inbox/read", "", http.StatusOK, func(q request, body domain.InboxReadInput, mutation domain.Mutation) (int, error) {
			return s.MarkInboxRead(q.ctx, body, mutation)
		}),
		change(http.MethodPost, "/api/v1/me/decisions/{decision}/answer", "", http.StatusOK, func(q request, body domain.AnswerInput, mutation domain.Mutation) (domain.Decision, error) {
			return s.AnswerDecision(q.ctx, q.id("decision"), body, mutation)
		}),
		change(http.MethodPost, projectPath+"/channels", "", http.StatusCreated, func(q request, body domain.ChannelInput, mutation domain.Mutation) (domain.Channel, error) {
			return s.CreateChannel(q.ctx, q.id("project"), body, mutation)
		}),
		change(http.MethodPost, channelPath+"/members", "", http.StatusCreated, func(q request, body domain.MemberInput, mutation domain.Mutation) (domain.Member, error) {
			return s.SaveMember(q.ctx, q.scope, "", body, mutation)
		}),
		change(http.MethodPatch, channelPath+"/members/{member}", "", http.StatusOK, func(q request, body domain.MemberInput, mutation domain.Mutation) (domain.Member, error) {
			return s.SaveMember(q.ctx, q.scope, q.id("member"), body, mutation)
		}),
		change(http.MethodDelete, channelPath+"/members/{member}", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.Member, error) {
			return s.LeaveMember(q.ctx, q.scope, q.id("member"), mutation)
		}),
		change(http.MethodPost, messagesPath, "", http.StatusCreated, func(q request, body domain.MessageInput, mutation domain.Mutation) (domain.MessageResult, error) {
			return s.SendMessage(q.ctx, q.scope, body, mutation)
		}),
		change(http.MethodPost, messagesPath+"/{message}/reroute", "", http.StatusOK, func(q request, body domain.RerouteMessageInput, mutation domain.Mutation) (domain.MessageResult, error) {
			return s.RerouteMessage(q.ctx, q.scope, q.id("message"), body, mutation)
		}),
		change(http.MethodPut, channelPath+"/policy", "", http.StatusOK, func(q request, body domain.PolicyInput, mutation domain.Mutation) (domain.Policy, error) {
			return s.SavePolicy(q.ctx, q.scope, body, mutation)
		}),
		change(http.MethodPost, channelPath+"/policy/preview", "", http.StatusOK, func(q request, body domain.PolicyPreviewInput, _ domain.Mutation) (domain.PolicyPreview, error) {
			return s.PreviewPolicy(q.ctx, q.scope, body)
		}),
		change(http.MethodPost, channelPath+"/workspace-grants", "", http.StatusCreated, func(q request, body domain.GrantInput, mutation domain.Mutation) (domain.WorkspaceGrant, error) {
			return s.SaveGrant(q.ctx, q.scope, "", body, mutation)
		}),
		change(http.MethodPatch, channelPath+"/workspace-grants/{grant}", "", http.StatusOK, func(q request, body domain.GrantInput, mutation domain.Mutation) (domain.WorkspaceGrant, error) {
			return s.SaveGrant(q.ctx, q.scope, q.id("grant"), body, mutation)
		}),
		change(http.MethodDelete, channelPath+"/workspace-grants/{grant}", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.WorkspaceGrant, error) {
			return s.RevokeGrant(q.ctx, q.scope, q.id("grant"), mutation)
		}),
		change(http.MethodPost, channelPath+"/artifact-read-grants", "", http.StatusCreated, func(q request, body domain.ArtifactReadGrantInput, mutation domain.Mutation) (domain.ArtifactReadGrant, error) {
			return s.GrantArtifactRead(q.ctx, q.scope, body, mutation)
		}),
		change(http.MethodDelete, channelPath+"/artifact-read-grants/{grant}", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.ArtifactReadGrant, error) {
			return s.RevokeArtifactRead(q.ctx, q.scope, q.id("grant"), mutation)
		}),
		change(http.MethodPost, channelPath+"/sessions/{session}/compact", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.Session, error) {
			return s.CompactSession(q.ctx, q.scope, q.id("session"), mutation)
		}),
		change(http.MethodPost, channelPath+"/sessions/{session}/recover-compaction", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.Session, error) {
			return s.RecoverCompaction(q.ctx, q.scope, q.id("session"), mutation)
		}),
		change(http.MethodPost, channelPath+"/tasks", "", http.StatusCreated, func(q request, body domain.TaskInput, mutation domain.Mutation) (domain.Task, error) {
			return s.CreateTask(q.ctx, q.scope, body, mutation)
		}),
		change(http.MethodPost, taskPath+"/cancel", "", http.StatusAccepted, func(q request, body cancelTaskInput, mutation domain.Mutation) (domain.Task, error) {
			return s.CancelTask(q.ctx, q.scope, q.id("task"), body.Reason, mutation)
		}),
		change(http.MethodPost, taskPath+"/dependencies/{dep}/rebind", "", http.StatusOK, func(q request, body domain.DependencyPin, mutation domain.Mutation) (domain.Dependency, error) {
			return s.RebindDependency(q.ctx, q.scope, q.id("task"), q.id("dep"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/attempts", "", http.StatusCreated, func(q request, body domain.AttemptInput, mutation domain.Mutation) (domain.Attempt, error) {
			return s.StartAttempt(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/work-inputs", "", http.StatusCreated, func(q request, body domain.WorkInput, mutation domain.Mutation) (domain.TaskWorkInput, error) {
			return s.AddWorkInput(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/delegations", "", http.StatusCreated, func(q request, body domain.DelegationInput, mutation domain.Mutation) (domain.WorkDelegation, error) {
			return s.DelegateWork(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/handbacks", "", http.StatusCreated, func(q request, body domain.HandbackInput, mutation domain.Mutation) (domain.WorkReport, error) {
			return s.HandbackWork(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/submissions", "", http.StatusCreated, func(q request, body domain.SubmissionInput, mutation domain.Mutation) (domain.Submission, error) {
			return s.Submit(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/verifications", "", http.StatusCreated, func(q request, body domain.VerificationInput, mutation domain.Mutation) (domain.Verification, error) {
			return s.Verify(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, verificationRequestsPath, "", http.StatusCreated, func(q request, body domain.VerificationRequestInput, mutation domain.Mutation) (domain.Verification, error) {
			return s.RequestVerification(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/reviews", "", http.StatusCreated, func(q request, body domain.ReviewInput, mutation domain.Mutation) (domain.Review, error) {
			return s.Review(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, channelPath+"/artifacts", "", http.StatusCreated, func(q request, body domain.PublishInput, mutation domain.Mutation) (domain.ArtifactVersion, error) {
			return s.PublishArtifact(q.ctx, q.scope, body, mutation)
		}),
		artifactUploadRoute(s),
		change(http.MethodPost, worktreeDiscardPath, "", http.StatusOK, func(q request, body domain.WorktreeDiscardInput, mutation domain.Mutation) (domain.Attempt, error) {
			return s.DiscardWorktree(q.ctx, q.id("project"), q.id("attempt"), body, mutation)
		}),
		change(http.MethodPost, attemptPath+"/release-worktree", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.Attempt, error) {
			return s.ReleaseWorktree(q.ctx, q.id("project"), q.id("attempt"), mutation)
		}),
		change(http.MethodPost, attemptPath+"/apply-worktree", "", http.StatusOK, func(q request, body domain.WorktreeApplyInput, mutation domain.Mutation) (domain.WorktreeApplyResult, error) {
			return s.ApplyWorktree(q.ctx, q.id("project"), q.id("attempt"), body, mutation)
		}),
		change(http.MethodPost, attemptPath+"/cancel", "", http.StatusAccepted, func(q request, _ noBody, mutation domain.Mutation) (domain.Attempt, error) {
			return s.CancelAttempt(q.ctx, q.id("project"), q.id("attempt"), mutation)
		}),
		change(http.MethodPost, attemptPath+"/reconcile", "", http.StatusOK, func(q request, body domain.ReconcileInput, mutation domain.Mutation) (domain.ReconcileResult, error) {
			return s.ReconcileAttempt(q.ctx, q.id("project"), q.id("attempt"), body, mutation)
		}),
		change(http.MethodPost, projectPath+"/project-experiences", "", http.StatusCreated, func(q request, body domain.ExperienceInput, mutation domain.Mutation) (domain.ProjectExperience, error) {
			return s.SaveExperience(q.ctx, q.id("project"), body, mutation)
		}),
		change(http.MethodPost, projectPath+"/project-experiences/{experience}/retire", "", http.StatusOK, func(q request, body domain.RetireExperienceInput, mutation domain.Mutation) (domain.ProjectExperience, error) {
			return s.RetireExperience(q.ctx, q.id("project"), q.id("experience"), body, mutation)
		}),
		change(http.MethodPost, projectPath+"/project-experiences/{experience}/share", "", http.StatusCreated, func(q request, body domain.ShareExperienceInput, mutation domain.Mutation) (domain.MessageResult, error) {
			return s.ShareExperience(q.ctx, q.id("project"), q.id("experience"), body, mutation)
		}),
	}
}
