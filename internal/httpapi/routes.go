package httpapi

import (
	"net/http"
	"strings"
	"time"

	"agentworkspace/internal/agentdiscovery"
	"agentworkspace/internal/coordination/publication"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/providerdir"
	"agentworkspace/internal/remote"
)

const inspectionGrantsPath = "/api/v1/me/look-around/grants"
const inspectionPath = inspectionGrantsPath + "/{grant}/inspect"
const inspectionsPath = "/api/v1/me/look-around/inspections"
const repositoriesPath = projectPath + "/repositories"
const repositoryPath = repositoriesPath + "/{repository}"
const worktreeDiscardPath = attemptPath + "/worktree/discard"
const worktreeSyncPath = attemptPath + "/worktree/sync"
const directChatsPath = "/api/v1/direct-chats"
const directChatPath = directChatsPath + "/{chat}"
const worktreePublicationPath = attemptPath + "/worktree/publication"
const botDocumentPath = "/api/v1/bots/{bot}/documents/{kind}"
const botMemoryPath = "/api/v1/bots/{bot}/memory"

func localUserRequest(r *http.Request) bool {
	return remote.DeviceID(r.Context()) == "" && len(r.Header.Values("Authorization")) == 0 && (r.Header.Get("Sec-Fetch-Site") != "cross-site" || r.Header.Get("Origin") != "")
}

func localPromptRequest(r *http.Request) bool {
	return localUserRequest(r) && r.Header.Get("Origin") != "" && !forwardedOrAuthorized(r)
}

func forwardedOrAuthorized(r *http.Request) bool {
	for header := range r.Header {
		key := strings.ToLower(header)
		if key == "authorization" || key == "proxy-authorization" || key == "forwarded" || strings.HasPrefix(key, "x-forwarded-") {
			return true
		}
	}
	return false
}

func localAccountRoute(route Route) Route {
	handler := route.Handler
	route.Handler = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !localUserRequest(r) {
			writeProblem(w, domain.Forbidden)
			return
		}
		handler(w, r)
	}
	return route
}

func decisionRoute(route Route) Route {
	local := localAccountRoute(route)
	handler := route.Handler
	route.Handler = func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("decision")
		if strings.HasPrefix(id, domain.DirectQuestionPrefix) || id == "" && r.URL.Query().Get("project_id") == "" {
			local.Handler(w, r)
			return
		}
		handler(w, r)
	}
	return route
}

func restRoutes(s domain.Service) []Route {
	return []Route{
		localAccountRoute(read(artifactsPath+"/notes", pageFields+" artifact_id", func(q request) (domain.Page[domain.ArtifactNote], error) {
			if q.query.Has("artifact_id") && (q.query.Get("artifact_id") == "" || !bounded(q.query.Get("artifact_id"), 256)) {
				return domain.Page[domain.ArtifactNote]{}, domain.Invalid
			}
			return s.ArtifactNotes(q.ctx, q.id("project"), domain.ID(q.query.Get("artifact_id")), q.page)
		})),
		localAccountRoute(change(http.MethodPost, artifactsPath+"/notes", "", http.StatusOK, func(q request, in domain.ArtifactNoteAction, m domain.Mutation) (domain.ArtifactNoteResult, error) {
			return s.ChangeArtifactNotes(q.ctx, q.id("project"), in, m)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/me/browser-device", "", http.StatusOK, func(q request, in domain.BrowserControl, _ domain.Mutation) (domain.BrowserState, error) {
			if !localPromptRequest(q.r) {
				return domain.BrowserState{}, domain.Forbidden
			}
			return s.BrowserDevice(q.ctx, in)
		})),
		localAccountRoute(change(http.MethodPost, directChatPath+"/browser-messages", "", http.StatusCreated, func(q request, in domain.BrowserMessage, m domain.Mutation) (domain.MessageResult, error) {
			if !localPromptRequest(q.r) {
				return domain.MessageResult{}, domain.Forbidden
			}
			return s.SendBrowserMessage(q.ctx, q.id("chat"), in, m)
		})),
		localAccountRoute(read("/api/v1/me/routing", "", func(q request) (domain.RoutingReport, error) { return s.Routing(q.ctx) })),
		localAccountRoute(change(http.MethodPut, "/api/v1/me/routing", "", http.StatusOK, func(q request, body domain.RoutingPolicy, m domain.Mutation) (domain.RoutingReport, error) {
			return s.SaveRouting(q.ctx, body, m)
		})),
		localAccountRoute(read("/api/v1/me/accounts", "", func(q request) ([]domain.ProviderAccountStatus, error) {
			return s.ProviderAccounts(q.ctx)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/me/accounts", "", http.StatusCreated, func(q request, body domain.ProviderAccountInput, m domain.Mutation) (domain.ProviderAccountStatus, error) {
			return s.CreateProviderAccount(q.ctx, body, m)
		})),
		localAccountRoute(change(http.MethodPatch, "/api/v1/me/accounts/{account}", "", http.StatusOK, func(q request, body domain.ProviderAccountUpdate, m domain.Mutation) (domain.ProviderAccountStatus, error) {
			return s.UpdateProviderAccount(q.ctx, q.id("account"), body, m)
		})),
		localAccountRoute(change(http.MethodDelete, "/api/v1/me/accounts/{account}", "", http.StatusOK, func(q request, body struct {
			Revision int64 `json:"revision"`
		}, m domain.Mutation) (domain.ProviderAccount, error) {
			return s.RemoveProviderAccount(q.ctx, q.id("account"), body.Revision, m)
		})),
		localAccountRoute(read("/api/v1/me/quotas", "", func(q request) (domain.QuotaReport, error) {
			return s.Quotas(q.ctx)
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/me/quotas", "", http.StatusOK, func(q request, body domain.QuotaSettings, m domain.Mutation) (domain.QuotaReport, error) {
			return s.SetQuotaSettings(q.ctx, body, m)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/me/quotas/refresh", "", http.StatusOK, func(q request, body domain.QuotaTarget, _ domain.Mutation) (domain.QuotaReport, error) {
			return s.RefreshQuota(q.ctx, body)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/me/quotas/dismiss", "", http.StatusOK, func(q request, body struct {
			ID domain.ID `json:"id"`
		}, m domain.Mutation) (domain.QuotaReport, error) {
			return s.DismissQuotaAlert(q.ctx, body.ID, m)
		})),
		localAccountRoute(usageRoute(s)),
		localAccountRoute(read(inspectionGrantsPath, "", func(q request) ([]domain.InspectionGrant, error) {
			return s.InspectionGrants(q.ctx)
		})),
		localAccountRoute(change(http.MethodPost, inspectionGrantsPath, "", http.StatusCreated, func(q request, in domain.InspectionTarget, m domain.Mutation) (domain.InspectionGrant, error) {
			return s.GrantInspection(q.ctx, in, m)
		})),
		localAccountRoute(change(http.MethodDelete, inspectionGrantsPath+"/{grant}", "", http.StatusOK, func(q request, _ noBody, m domain.Mutation) (domain.InspectionGrant, error) {
			return s.RevokeInspection(q.ctx, q.id("grant"), m)
		})),
		localAccountRoute(change(http.MethodPost, inspectionPath, "", http.StatusOK, func(q request, _ struct{}, m domain.Mutation) (domain.Inspection, error) {
			return s.InspectProject(q.ctx, q.id("grant"), m)
		})),
		localAccountRoute(read(inspectionsPath, pageFields+" project_id", func(q request) (domain.Page[domain.Inspection], error) {
			return s.Inspections(q.ctx, q.scope.ProjectID, q.page)
		})),
		localAccountRoute(read(inspectionsPath+"/{run}", "", func(q request) (domain.InspectionReport, error) {
			return s.InspectionReport(q.ctx, q.id("run"))
		})),
		localAccountRoute(read("/api/v1/me/suggestions", pageFields+" project_id status", func(q request) (domain.Page[domain.Suggestion], error) {
			return s.Suggestions(q.ctx, q.scope.ProjectID, domain.SuggestionStatus(q.query.Get("status")), q.page)
		})),
		localAccountRoute(read("/api/v1/me/suggestions/{suggestion}/discoveries", pageFields, func(q request) (domain.Page[domain.SuggestionDiscovery], error) {
			return s.SuggestionDiscoveries(q.ctx, q.id("suggestion"), q.page)
		})),
		localAccountRoute(read("/api/v1/me/suggestions/{suggestion}/source", "", func(q request) (domain.SuggestionSource, error) {
			return s.SuggestionSource(q.ctx, q.id("suggestion"))
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/me/suggestions/{suggestion}/actions", "", http.StatusOK, func(q request, in domain.SuggestionAction, m domain.Mutation) (domain.Suggestion, error) {
			return s.ReviewSuggestion(q.ctx, q.id("suggestion"), in, m)
		})),
		localAccountRoute(read("/api/v1/me/budgets", "", func(q request) (domain.BudgetReport, error) {
			return s.Budgets(q.ctx)
		})),
		localAccountRoute(read("/api/v1/me/budgets/targets", "scope q", func(q request) (domain.Page[domain.BudgetTarget], error) {
			return s.BudgetTargets(q.ctx, domain.BudgetScope(q.query.Get("scope")), q.query.Get("q"))
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/me/budgets", "", http.StatusOK, func(q request, body domain.BudgetConfig, m domain.Mutation) (domain.BudgetReport, error) {
			return s.SaveBudgets(q.ctx, body, m)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/me/budgets/settle", "", http.StatusOK, func(q request, body struct {
			TurnID    domain.ID `json:"turn_id"`
			ActualUSD *float64  `json:"actual_usd"`
		}, m domain.Mutation) (domain.BudgetReport, error) {
			if body.ActualUSD == nil {
				return domain.BudgetReport{}, domain.Invalid
			}
			return s.SettleBudget(q.ctx, body.TurnID, *body.ActualUSD, m)
		})),
		read("/api/v1/workspace", "", func(q request) (domain.Workspace, error) {
			return s.Workspace(q.ctx)
		}),
		read("/api/v1/providers", "", func(q request) ([]domain.ProviderStatus, error) {
			return s.Providers(q.ctx)
		}),
		read("/api/v1/providers/candidates", "", func(q request) ([]domain.ProviderInstallations, error) {
			return s.ProviderInstallations(q.ctx)
		}),
		read("/api/v1/providers/directory", "q", func(q request) ([]providerdir.Entry, error) {
			return providerdir.Search(q.query.Get("q")), nil
		}),
		read("/api/v1/providers/discovered", "", func(request) ([]agentdiscovery.Discovered, error) {
			return agentdiscovery.Discover(agentdiscovery.SystemFinder(agentdiscovery.UserDirs()...)), nil
		}),
		localAccountRoute(read("/api/v1/installed-skills", pageFields+" q", func(q request) (domain.Page[domain.SkillSnapshot], error) {
			return s.InstalledSkills(q.ctx, q.query.Get("q"), q.page)
		})),
		read("/api/v1/skills", pageFields+" "+scopeFields+" "+"q", func(q request) (domain.Page[domain.SkillSnapshot], error) {
			return s.Skills(q.ctx, q.scope, q.query.Get("q"), q.page)
		}),
		localAccountRoute(read("/api/v1/skills/{skill}/versions", pageFields+" project_id", func(q request) (domain.SkillVersions, error) {
			return s.SkillVersions(q.ctx, q.scope.ProjectID, q.id("skill"), q.page)
		})),
		read("/api/v1/skills/{skill}", scopeFields, func(q request) (domain.SkillSnapshot, error) {
			return s.Skill(q.ctx, q.scope, q.id("skill"))
		}),
		localAccountRoute(read("/api/v1/bots", pageFields, func(q request) (domain.Page[domain.Bot], error) {
			return s.Bots(q.ctx, q.page)
		})),
		localAccountRoute(read("/api/v1/bots/{bot}", "", func(q request) (domain.Bot, error) {
			return s.Bot(q.ctx, q.id("bot"))
		})),
		localAccountRoute(read("/api/v1/bots/{bot}/work-log", pageFields+" day", func(q request) (domain.Page[domain.BotWorkEntry], error) {
			filter := domain.BotWorkQuery{PageQuery: q.page}
			if q.query.Has("day") {
				day, err := time.ParseInLocation(time.DateOnly, q.query.Get("day"), time.Local)
				if err != nil || day.Year() < 1 || day.IsZero() {
					return domain.Page[domain.BotWorkEntry]{}, domain.Invalid
				}
				filter.Day = day
			}
			return s.BotWorkLog(q.ctx, q.id("bot"), filter)
		})),
		localAccountRoute(read(botMemoryPath, "", func(q request) (domain.BotMemory, error) {
			return s.BotMemory(q.ctx, q.id("bot"))
		})),
		localAccountRoute(read(botMemoryPath+"/candidates", pageFields+" status", func(q request) (domain.MemoryCandidatePage, error) {
			return s.BotMemoryCandidates(q.ctx, q.id("bot"), q.query.Get("status"), q.page)
		})),
		localAccountRoute(change(http.MethodPost, botMemoryPath+"/actions", "", http.StatusOK, func(q request, body memoryActionRequest, m domain.Mutation) (domain.BotMemory, error) {
			if (body.Action == "approve" || body.Action == "reject") && body.CandidateID != "" && q.r.Header.Get("Origin") == "" {
				return domain.BotMemory{}, domain.Problem{Code: domain.Forbidden, Message: "请在本机工作区界面审核候选记忆"}
			}
			return s.ApplyMemoryAction(q.ctx, q.id("bot"), body.MemoryAction, m)
		})),
		localAccountRoute(change(http.MethodPost, botMemoryPath+"/promotions/preview", "", http.StatusOK, func(q request, body domain.MemoryPromotionDraft, _ domain.Mutation) (domain.MemoryPromotionPreview, error) {
			if q.r.Header.Get("Origin") == "" {
				return domain.MemoryPromotionPreview{}, domain.Problem{Code: domain.Forbidden, Message: "请在本机工作区界面预览项目经验"}
			}
			return s.PreviewMemoryPromotion(q.ctx, q.id("bot"), body)
		})),
		localAccountRoute(change(http.MethodPost, botMemoryPath+"/promotions", "", http.StatusCreated, func(q request, body domain.MemoryPromotionConfirmation, m domain.Mutation) (domain.ProjectExperience, error) {
			if q.r.Header.Get("Origin") == "" {
				return domain.ProjectExperience{}, domain.Problem{Code: domain.Forbidden, Message: "请在本机工作区界面确认提升"}
			}
			return s.PromoteMemory(q.ctx, q.id("bot"), body, m)
		})),
		localAccountRoute(read(botDocumentPath, "", func(q request) (domain.BotDocument, error) {
			return s.BotDocument(q.ctx, q.id("bot"), domain.BotDocumentKind(q.r.PathValue("kind")))
		})),
		localAccountRoute(read(botDocumentPath+"/versions", pageFields, func(q request) (domain.Page[domain.BotDocument], error) {
			return s.BotDocumentVersions(q.ctx, q.id("bot"), domain.BotDocumentKind(q.r.PathValue("kind")), q.page)
		})),
		localAccountRoute(change(http.MethodPut, botDocumentPath, "", http.StatusOK, func(q request, body domain.BotDocumentInput, m domain.Mutation) (domain.BotDocument, error) {
			return s.SaveBotDocument(q.ctx, q.id("bot"), domain.BotDocumentKind(q.r.PathValue("kind")), body, m)
		})),
		localAccountRoute(read("/api/v1/agent-profiles", pageFields, func(q request) (domain.Page[domain.AgentProfile], error) {
			return s.Profiles(q.ctx, q.page)
		})),
		read("/api/v1/projects", pageFields, func(q request) (domain.Page[domain.Project], error) {
			return s.Projects(q.ctx, q.page)
		}),
		read("/api/v1/me/inbox", "", func(q request) ([]domain.InboxChannel, error) {
			return s.Inbox(q.ctx)
		}),
		read(channelPath+"/inbox", pageFields+" mentions subarea_id", func(q request) (domain.Page[domain.InboxMessage], error) {
			switch q.query.Get("mentions") {
			case "", "false", "true":
				return s.InboxMessages(q.ctx, q.scope, domain.ID(q.query.Get("subarea_id")), q.query.Get("mentions") == "true", q.page)
			default:
				return domain.Page[domain.InboxMessage]{}, domain.Invalid
			}
		}),
		decisionRoute(read("/api/v1/me/pending-decisions", pageFields+" "+scopeFields+" status", func(q request) (domain.Page[domain.Decision], error) {
			switch status := q.query.Get("status"); status {
			case "", string(domain.DecisionOpen):
				return s.PendingDecisions(q.ctx, q.scope, q.page)
			case string(domain.DecisionAnswered):
				return s.DecisionReceipts(q.ctx, q.scope, q.page)
			default:
				return domain.Page[domain.Decision]{}, domain.Invalid
			}
		})),
		read("/api/v1/me/unknown-attempts", pageFields+" "+scopeFields, func(q request) (domain.Page[domain.UnknownAttempt], error) {
			return s.UnknownAttempts(q.ctx, q.scope, q.page)
		}),
		read("/api/v1/me/session-logs", pageFields+" "+scopeFields+" member_id session_id anchor_run_id", func(q request) (domain.Page[domain.SessionLog], error) {
			return s.SessionLogs(q.ctx, domain.SessionLogQuery{PageQuery: q.page, Scope: q.scope,
				MemberID: domain.ID(q.query.Get("member_id")), SessionID: domain.ID(q.query.Get("session_id")),
				AnchorRunID: domain.ID(q.query.Get("anchor_run_id"))})
		}),
		read("/api/v1/me/run-targets", scopeFields, func(q request) (domain.Page[domain.RunTarget], error) {
			return s.RunTargets(q.ctx, q.scope)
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
		localAccountRoute(read(repositoriesPath, "", func(q request) ([]domain.ProjectRepository, error) {
			return s.ProjectRepositories(q.ctx, q.id("project"))
		})),
		localAccountRoute(read(repositoryPath+"/branch-base", "", func(q request) (domain.BranchWorktree, error) {
			return s.BranchWorktreeBase(q.ctx, q.id("project"), q.id("repository"))
		})),
		localAccountRoute(read(repositoryPath+"/setup", "", func(q request) (domain.RepositorySetupPreview, error) {
			return s.RepositorySetup(q.ctx, q.id("project"), q.id("repository"))
		})),
		listArtifacts(s),
		localAccountRoute(read(artifactVersionPath, "", func(q request) (domain.ArtifactVersion, error) {
			return s.ArtifactVersion(q.ctx, q.id("project"), q.id("version"))
		})),
		localAccountRoute(Route{http.MethodGet, artifactContentPath, downloadArtifact(s)}),
		localAccountRoute(Route{http.MethodHead, artifactContentPath, downloadArtifact(s)}),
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
		read(projectPath+"/changes/{run}/file", "key content", func(q request) (domain.ChangeFilePage, error) {
			key := q.query.Get("key")
			if !worktreeDigest(key) || q.query.Has("content") && q.query.Get("content") != "1" {
				return domain.ChangeFilePage{}, domain.Invalid
			}
			if q.query.Has("content") {
				return s.ChangeFileContent(q.ctx, q.scope.ProjectID, q.id("run"), key)
			}
			page, err := s.ChangeFile(q.ctx, q.scope.ProjectID, q.id("run"), key)
			return domain.ChangeFilePage{WorktreeDiffPage: page}, err
		}),
		read(workspaceChangesPath, "", func(q request) (domain.WorkspaceChanges, error) {
			return s.WorkspaceChanges(q.ctx, q.id("project"))
		}),
		{http.MethodGet, workspaceChangesStreamPath, workspaceChangesStream(s)},
		read(workspaceChangesFilePath, "path run_id", func(q request) (domain.WorkspaceFileContent, error) {
			relPath := q.query.Get("path")
			if relPath == "" || !bounded(relPath, 2048) {
				return domain.WorkspaceFileContent{}, domain.Invalid
			}
			runID := q.query.Get("run_id")
			if q.query.Has("run_id") && (runID == "" || !bounded(runID, 256)) {
				return domain.WorkspaceFileContent{}, domain.Invalid
			}
			return s.WorkspaceFile(q.ctx, q.id("project"), relPath, domain.ID(runID))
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
		localAccountRoute(read(channelPath+"/members", pageFields+" include_left", func(q request) (domain.Page[domain.Member], error) {
			switch q.query.Get("include_left") {
			case "", "false":
				return s.Members(q.ctx, q.scope, q.page)
			case "true":
				return s.MemberDirectory(q.ctx, q.scope, q.page)
			default:
				return domain.Page[domain.Member]{}, domain.Invalid
			}
		})),
		read(channelPath+"/members/{member}/work", pageFields, func(q request) (domain.Page[domain.MemberWorkItem], error) {
			return s.MemberWork(q.ctx, q.scope, q.id("member"), q.page)
		}),
		read(channelPath+"/references", "q task_id", func(q request) (domain.ReferenceFiles, error) {
			return s.ReferenceFiles(q.ctx, q.scope, domain.ID(q.query.Get("task_id")), q.query.Get("q"))
		}),
		read(messagesPath, pageFields+" q message_id after_sequence subarea_id", func(q request) (domain.Page[domain.Message], error) {
			return s.History(q.ctx, q.scope, q.history)
		}),
		read(channelPath+"/history", pageFields+" q fuzzy message_id after_sequence subarea_id", func(q request) (domain.Page[domain.Message], error) {
			return s.History(q.ctx, q.scope, q.history)
		}),

		read(channelPath+"/policy", "", func(q request) (domain.Policy, error) {
			return s.Policy(q.ctx, q.scope)
		}),

		read(channelPath+"/sessions", pageFields, func(q request) (domain.Page[domain.Session], error) {
			return s.Sessions(q.ctx, q.scope, q.page)
		}),
		read(channelPath+"/sessions/{session}/context", pageFields, func(q request) (domain.SessionContext, error) {
			return s.SessionContext(q.ctx, q.scope, q.id("session"), q.page)
		}),
		read(channelPath+"/todos", pageFields, func(q request) (domain.Page[domain.ChannelTodo], error) {
			return s.ChannelTodos(q.ctx, q.scope, q.page)
		}),
		read(channelPath+"/tasks", pageFields, func(q request) (domain.Page[domain.Task], error) {
			return s.Tasks(q.ctx, q.scope, q.page)
		}),
		read(taskPath, "", func(q request) (domain.TaskDetails, error) {
			return s.Task(q.ctx, q.scope, q.id("task"))
		}),
		read(channelPath+"/task-graph", "", func(q request) (domain.TaskGraph, error) {
			return s.TaskGraph(q.ctx, q.scope)
		}),
		read(taskPath+"/attempts", pageFields, func(q request) (domain.Page[domain.Attempt], error) {
			return s.Attempts(q.ctx, q.scope, q.id("task"), q.page)
		}),
		localAccountRoute(read(worktreePublicationPath, "action", func(q request) (domain.PublicationView, error) {
			return s.WorktreePublication(q.ctx, q.id("project"), q.id("attempt"), domain.PublicationAction(q.query.Get("action")))
		})),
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
		read(taskPath+"/reports/{report}", "", func(q request) (domain.WorkReport, error) {
			return s.WorkReport(q.ctx, q.scope, q.id("task"), q.id("report"))
		}),

		localAccountRoute(read(projectPath+"/project-experiences", pageFields+" "+"q"+" "+"channel_id", func(q request) (domain.Page[domain.ProjectExperience], error) {
			return s.Experiences(q.ctx, q.scope, q.query.Get("q"), q.page)
		})),
		change(http.MethodPost, "/api/v1/providers/reprobe", "", http.StatusOK, func(q request, _ noBody, _ domain.Mutation) ([]domain.ProviderStatus, error) {
			return s.ReprobeProviders(q.ctx)
		}),
		change(http.MethodPost, "/api/v1/providers/{provider}/selection", "", http.StatusOK, func(q request, body domain.ProviderBinary, mutation domain.Mutation) (domain.ProviderBinary, error) {
			return s.SelectProviderBinary(q.ctx, string(q.id("provider")), body, mutation)
		}),
		change(http.MethodPost, "/api/v1/providers/{provider}/configuration", "", http.StatusOK, func(q request, body domain.ConnectionModel, mutation domain.Mutation) (domain.ConnectionModel, error) {
			return s.ConfigureProviderConnection(q.ctx, string(q.id("provider")), body, mutation)
		}),
		localAccountRoute(change(http.MethodPost, "/api/v1/skill-drafts", "", http.StatusCreated, func(q request, body domain.SkillDraftRequest, m domain.Mutation) (domain.SkillDraftJob, error) {
			if !localPromptRequest(q.r) {
				return domain.SkillDraftJob{}, domain.Forbidden
			}
			return s.DraftSkill(q.ctx, body, m)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/skill-imports/preview", "", http.StatusOK, func(q request, body domain.SkillPreviewInput, _ domain.Mutation) (domain.SkillImportPreview, error) {
			return s.PreviewSkills(q.ctx, body)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/skill-imports", "", http.StatusCreated, func(q request, body domain.SkillImportInput, m domain.Mutation) (domain.Page[domain.SkillSnapshot], error) {
			return s.ImportSkills(q.ctx, body, m)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/skills/{skill}/rollback", "", http.StatusOK, func(q request, body domain.SkillRollbackInput, m domain.Mutation) (domain.SkillSnapshot, error) {
			return s.RollbackSkill(q.ctx, q.id("skill"), body, m)
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/skills/{skill}/access", "", http.StatusOK, func(q request, body domain.SkillAccessInput, m domain.Mutation) (domain.SkillSnapshot, error) {
			return s.SetSkillAccess(q.ctx, q.id("skill"), body, m)
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/skills/{skill}/local-watch", "", http.StatusOK, func(q request, body domain.SkillWatchInput, m domain.Mutation) (domain.SkillSnapshot, error) {
			return s.SetSkillLocalWatch(q.ctx, q.id("skill"), body, m)
		})),
		change(http.MethodPost, "/api/v1/skills", "", http.StatusCreated, func(q request, body domain.SkillInput, mutation domain.Mutation) (domain.SkillSnapshot, error) {
			return s.SaveSkill(q.ctx, body, mutation)
		}),
		localAccountRoute(change(http.MethodPost, "/api/v1/bots", "", http.StatusCreated, func(q request, body domain.BotInput, mutation domain.Mutation) (domain.Bot, error) {
			return s.SaveBot(q.ctx, "", body, mutation)
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/bots/{bot}/primary", "", http.StatusOK, func(q request, _ struct{}, mutation domain.Mutation) (domain.Bot, error) {
			return s.SetPrimaryBot(q.ctx, q.id("bot"), mutation)
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/bots/{bot}", "", http.StatusOK, func(q request, body domain.BotInput, mutation domain.Mutation) (domain.Bot, error) {
			return s.SaveBot(q.ctx, q.id("bot"), body, mutation)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/agent-profiles", "", http.StatusCreated, func(q request, body domain.ProfileInput, mutation domain.Mutation) (domain.AgentProfile, error) {
			return s.SaveProfile(q.ctx, "", body, mutation)
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/agent-profiles/{profile}", "", http.StatusOK, func(q request, body domain.ProfileInput, mutation domain.Mutation) (domain.AgentProfile, error) {
			return s.SaveProfile(q.ctx, q.id("profile"), body, mutation)
		})),
		localAccountRoute(change(http.MethodDelete, "/api/v1/agent-profiles/{profile}", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.AgentProfile, error) {
			return s.ArchiveProfile(q.ctx, q.id("profile"), mutation)
		})),
		change(http.MethodPost, "/api/v1/projects", "", http.StatusCreated, func(q request, body domain.ProjectInput, mutation domain.Mutation) (domain.Project, error) {
			return s.CreateProject(q.ctx, body, mutation)
		}),
		localAccountRoute(change(http.MethodPost, repositoriesPath, "", http.StatusCreated, func(q request, body domain.ProjectRepositoryInput, m domain.Mutation) (domain.ProjectRepository, error) {
			return s.AddProjectRepository(q.ctx, q.id("project"), body, m)
		})),
		localAccountRoute(change(http.MethodPatch, repositoryPath, "", http.StatusOK, func(q request, body domain.ProjectRepositoryUpdate, m domain.Mutation) (domain.ProjectRepository, error) {
			return s.UpdateProjectRepository(q.ctx, q.id("project"), q.id("repository"), body, m)
		})),
		localAccountRoute(change(http.MethodDelete, repositoryPath, "", http.StatusOK, func(q request, _ noBody, m domain.Mutation) (domain.ProjectRepository, error) {
			return s.RemoveProjectRepository(q.ctx, q.id("project"), q.id("repository"), m)
		})),
		localAccountRoute(change(http.MethodPut, repositoryPath+"/setup/trust", "", http.StatusOK, func(q request, body domain.RepositorySetupConfirmation, m domain.Mutation) (domain.ProjectRepository, error) {
			return s.TrustRepositorySetup(q.ctx, q.id("project"), q.id("repository"), body, m)
		})),
		localAccountRoute(change(http.MethodDelete, repositoryPath+"/setup/trust", "", http.StatusOK, func(q request, _ noBody, m domain.Mutation) (domain.ProjectRepository, error) {
			return s.RevokeRepositorySetup(q.ctx, q.id("project"), q.id("repository"), m)
		})),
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
		decisionRoute(change(http.MethodPost, "/api/v1/me/decisions/{decision}/answer", "", http.StatusOK, func(q request, body decisionAnswerRequest, mutation domain.Mutation) (domain.Decision, error) {
			return s.AnswerDecision(q.ctx, q.id("decision"), body.AnswerInput, mutation)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/quick-channels", "", http.StatusCreated, func(q request, body domain.QuickChannelInput, mutation domain.Mutation) (domain.Channel, error) {
			return s.CreateQuickChannel(q.ctx, body, mutation)
		})),
		change(http.MethodPost, projectPath+"/channels", "", http.StatusCreated, func(q request, body domain.ChannelInput, mutation domain.Mutation) (domain.Channel, error) {
			return s.CreateChannel(q.ctx, q.id("project"), body, mutation)
		}),
		localAccountRoute(change(http.MethodPost, channelPath+"/members", "", http.StatusCreated, func(q request, body domain.MemberInput, mutation domain.Mutation) (domain.Member, error) {
			return s.SaveMember(q.ctx, q.scope, "", body, mutation)
		})),
		localAccountRoute(change(http.MethodPatch, channelPath+"/members/{member}", "", http.StatusOK, func(q request, body domain.MemberInput, mutation domain.Mutation) (domain.Member, error) {
			return s.SaveMember(q.ctx, q.scope, q.id("member"), body, mutation)
		})),
		localAccountRoute(change(http.MethodDelete, channelPath+"/members/{member}", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.Member, error) {
			return s.LeaveMember(q.ctx, q.scope, q.id("member"), mutation)
		})),
		change(http.MethodPost, messagesPath, "", http.StatusCreated, func(q request, body domain.MessageInput, mutation domain.Mutation) (domain.MessageResult, error) {
			if !localPromptRequest(q.r) && publication.Message(q.scope, body).Requested() {
				return domain.MessageResult{}, domain.Forbidden
			}
			return s.SendMessage(q.ctx, q.scope, body, mutation)
		}),
		localAccountRoute(read(channelPath+"/dead-letters", pageFields+" state stage recipient_member_id message_id q", func(q request) (domain.Page[domain.DeadLetter], error) {
			return s.DeadLetters(q.ctx, q.scope, domain.DeadLetterQuery{
				PageQuery: q.page, State: domain.DeadLetterState(q.query.Get("state")), Stage: domain.DeadLetterStage(q.query.Get("stage")),
				RecipientMemberID: domain.ID(q.query.Get("recipient_member_id")), MessageID: q.history.MessageID, Text: q.history.Text,
			})
		})),
		localAccountRoute(change(http.MethodPost, channelPath+"/dead-letters/actions", "", http.StatusOK, func(q request, body domain.DeadLetterInput, mutation domain.Mutation) (domain.DeadLetterResult, error) {
			return s.ResolveDeadLetters(q.ctx, q.scope, body, mutation)
		})),
		change(http.MethodPost, messagesPath+"/{message}/reroute", "", http.StatusOK, func(q request, body domain.RerouteMessageInput, mutation domain.Mutation) (domain.MessageResult, error) {
			return s.RerouteMessage(q.ctx, q.scope, q.id("message"), body, mutation)
		}),
		change(http.MethodPut, channelPath+"/policy", "", http.StatusOK, func(q request, body domain.PolicyInput, mutation domain.Mutation) (domain.Policy, error) {
			return s.SavePolicy(q.ctx, q.scope, body, mutation)
		}),

		change(http.MethodPost, channelPath+"/sessions/{session}/compact", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.Session, error) {
			return s.CompactSession(q.ctx, q.scope, q.id("session"), mutation)
		}),
		change(http.MethodPost, channelPath+"/sessions/{session}/recover-compaction", "", http.StatusOK, func(q request, _ noBody, mutation domain.Mutation) (domain.Session, error) {
			return s.RecoverCompaction(q.ctx, q.scope, q.id("session"), mutation)
		}),
		change(http.MethodPost, channelPath+"/tasks", "", http.StatusCreated, func(q request, body domain.TaskInput, mutation domain.Mutation) (domain.Task, error) {
			if body.RepositoryIDs != nil && !localUserRequest(q.r) || !localPromptRequest(q.r) && publication.Task(body).Requested() {
				return domain.Task{}, domain.Forbidden
			}
			return s.CreateTask(q.ctx, q.scope, body, mutation)
		}),
		change(http.MethodPut, taskPath+"/dependencies", "", http.StatusOK, func(q request, body domain.TaskDependencyInput, mutation domain.Mutation) (domain.Task, error) {
			return s.SetTaskDependencies(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/restore", "", http.StatusOK, func(q request, body domain.RestoreTaskInput, mutation domain.Mutation) (domain.Task, error) {
			return s.RestoreTask(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, channelPath+"/subareas", "", http.StatusCreated, func(q request, body domain.SubareaInput, mutation domain.Mutation) (domain.Task, error) {
			if (body.RepositoryIDs != nil || body.InitialBudgetUSD != nil) && !localUserRequest(q.r) || !localPromptRequest(q.r) && publication.Task(body.TaskInput).Requested() {
				return domain.Task{}, domain.Forbidden
			}
			return s.CreateSubarea(q.ctx, q.scope, body, mutation)
		}),
		change(http.MethodPost, messagesPath+"/{message}/sync", "", http.StatusOK, func(q request, body domain.SyncMessageInput, mutation domain.Mutation) (domain.TaskWorkInput, error) {
			return s.SyncMessage(q.ctx, q.scope, q.id("message"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/executor-switch", "", http.StatusOK, func(q request, body domain.ExecutorSwitchInput, mutation domain.Mutation) (domain.ExecutorSwitch, error) {
			return s.SwitchTaskExecutor(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/pause", "", http.StatusOK, func(q request, _ struct{}, mutation domain.Mutation) (domain.Task, error) {
			return s.SetTaskPause(q.ctx, q.scope, q.id("task"), true, mutation)
		}),
		change(http.MethodPost, taskPath+"/resume", "", http.StatusOK, func(q request, _ struct{}, mutation domain.Mutation) (domain.Task, error) {
			return s.SetTaskPause(q.ctx, q.scope, q.id("task"), false, mutation)
		}),
		change(http.MethodPost, taskPath+"/cancel", "", http.StatusAccepted, func(q request, body cancelTaskInput, mutation domain.Mutation) (domain.Task, error) {
			return s.CancelTask(q.ctx, q.scope, q.id("task"), body.Reason, mutation)
		}),
		change(http.MethodPost, taskPath+"/attempts", "", http.StatusCreated, func(q request, body domain.AttemptInput, mutation domain.Mutation) (domain.Attempt, error) {
			return s.StartAttempt(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/work-inputs", "", http.StatusCreated, func(q request, body domain.WorkInput, mutation domain.Mutation) (domain.TaskWorkInput, error) {
			if !localPromptRequest(q.r) && publication.Input(body).Requested() {
				return domain.TaskWorkInput{}, domain.Forbidden
			}
			return s.AddWorkInput(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/delegations", "", http.StatusCreated, func(q request, body domain.DelegationInput, mutation domain.Mutation) (domain.WorkDelegation, error) {
			return s.DelegateWork(q.ctx, q.scope, q.id("task"), body, mutation)
		}),
		change(http.MethodPost, taskPath+"/handbacks", "", http.StatusCreated, func(q request, body domain.HandbackInput, mutation domain.Mutation) (domain.WorkReport, error) {
			return s.HandbackWork(q.ctx, q.scope, q.id("task"), body, mutation)
		}),

		localAccountRoute(read("/api/v1/schedules", pageFields, func(q request) (domain.Page[domain.Schedule], error) {
			return s.Schedules(q.ctx, q.page)
		})),
		localAccountRoute(read("/api/v1/bots/{bot}/schedules", pageFields, func(q request) (domain.Page[domain.Schedule], error) {
			return s.BotSchedules(q.ctx, q.id("bot"), q.page)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/schedules/preview", "", http.StatusOK, func(q request, in domain.SchedulePreviewInput, _ domain.Mutation) (domain.SchedulePreview, error) {
			return s.PreviewSchedule(q.ctx, in)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/schedules", "", http.StatusCreated, func(q request, in domain.ScheduleInput, m domain.Mutation) (domain.Schedule, error) {
			return s.CreateSchedule(q.ctx, in, m)
		})),
		localAccountRoute(read("/api/v1/schedules/{schedule}", "", func(q request) (domain.Schedule, error) {
			return s.Schedule(q.ctx, q.id("schedule"))
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/schedules/{schedule}", "", http.StatusOK, func(q request, in domain.ScheduleEdit, m domain.Mutation) (domain.Schedule, error) {
			return s.EditSchedule(q.ctx, q.id("schedule"), in, m)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/schedules/{schedule}/actions", "", http.StatusOK, func(q request, in domain.ScheduleAction, m domain.Mutation) (domain.Schedule, error) {
			return s.ChangeSchedule(q.ctx, q.id("schedule"), in, m)
		})),
		localAccountRoute(read("/api/v1/schedules/{schedule}/runs", pageFields, func(q request) (domain.ScheduleRunPage, error) {
			return s.ScheduleRuns(q.ctx, q.id("schedule"), q.page)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/schedules/{schedule}/runs", "", http.StatusOK, func(q request, in struct {
			Version int64 `json:"version"`
		}, m domain.Mutation) (domain.ScheduleRun, error) {
			return s.RunSchedule(q.ctx, q.id("schedule"), in.Version, m)
		})),
		localAccountRoute(read("/api/v1/schedule-failures", pageFields+" state", func(q request) (domain.Page[domain.ScheduleFailure], error) {
			return s.ScheduleFailures(q.ctx, q.query.Get("state"), q.page)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/schedule-failures/{run}/archive", "", http.StatusOK, func(q request, _ struct{}, m domain.Mutation) (domain.ScheduleFailure, error) {
			return s.ArchiveScheduleFailure(q.ctx, q.id("run"), m)
		})),

		localAccountRoute(read("/api/v1/bots/{bot}/check-ins", "", func(q request) (domain.BotCheckins, error) {
			return s.BotCheckins(q.ctx, q.id("bot"))
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/bots/{bot}/check-ins/dismiss", "", http.StatusOK, func(q request, in domain.BotCheckinKey, m domain.Mutation) (domain.BotCheckinKey, error) {
			return s.DismissBotCheckin(q.ctx, q.id("bot"), in, m)
		})),
		localAccountRoute(read("/api/v1/conversations", "", func(q request) (domain.Conversations, error) {
			return s.Conversations(q.ctx)
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/conversations/pin", "", http.StatusOK, func(q request, in domain.ConversationPin, m domain.Mutation) (domain.ConversationPin, error) {
			return s.SetConversationPin(q.ctx, in, m)
		})),
		localAccountRoute(change(http.MethodPost, "/api/v1/bots/{bot}/primary-chat", "", http.StatusOK, func(q request, _ struct{}, m domain.Mutation) (domain.DirectChat, error) {
			return s.OpenPrimaryChat(q.ctx, q.id("bot"), m)
		})),
		localAccountRoute(read("/api/v1/me/bot-messaging", "", func(q request) (domain.BotMessaging, error) {
			return s.BotMessaging(q.ctx)
		})),
		localAccountRoute(change(http.MethodPut, "/api/v1/me/bot-messaging", "", http.StatusOK, func(q request, in domain.BotMessagingInput, m domain.Mutation) (domain.BotMessaging, error) {
			if !localPromptRequest(q.r) {
				return domain.BotMessaging{}, domain.Forbidden
			}
			return s.SetBotMessaging(q.ctx, in, m)
		})),
		localAccountRoute(change(http.MethodPost, directChatPath+"/handoffs/{handoff}", "", http.StatusOK, func(q request, in domain.HandoffDecision, m domain.Mutation) (domain.HandoffReceipt, error) {
			if !localPromptRequest(q.r) {
				return domain.HandoffReceipt{}, domain.Forbidden
			}
			return s.DecideHandoff(q.ctx, q.id("chat"), q.id("handoff"), in, m)
		})),
		botRelayPreviewRoute(s),
		botRelayDecisionRoute(s),
		botRelayReceiptRoute(s),
		botRelayFileRoute(s),
		localAccountRoute(read(directChatsPath, pageFields, func(q request) (domain.Page[domain.DirectChat], error) {
			return s.DirectChats(q.ctx, q.page)
		})),
		localAccountRoute(change(http.MethodPost, directChatsPath, "", http.StatusCreated, func(q request, in domain.DirectChatInput, m domain.Mutation) (domain.DirectChat, error) {
			return s.CreateDirectChat(q.ctx, in, m)
		})),
		localAccountRoute(change(http.MethodPost, directChatsPath+"/branches", "", http.StatusCreated, func(q request, in domain.BranchInput, m domain.Mutation) (domain.DirectChat, error) {
			return s.CreateBranch(q.ctx, in, m)
		})),
		localAccountRoute(read(directChatPath+"/decisions", pageFields, func(q request) (domain.Page[domain.Decision], error) {
			return s.DirectDecisions(q.ctx, q.id("chat"), q.page)
		})),
		localAccountRoute(change(http.MethodPost, directChatPath+"/memory/preview", "", http.StatusOK, func(q request, in domain.DirectMemoryInput, _ domain.Mutation) (domain.DirectMemoryPreview, error) {
			if !localPromptRequest(q.r) {
				return domain.DirectMemoryPreview{}, domain.Forbidden
			}
			return s.PreviewDirectMemory(q.ctx, q.id("chat"), in)
		})),
		localAccountRoute(change(http.MethodPost, directChatPath+"/memory/actions", "", http.StatusOK, func(q request, in domain.DirectMemoryConfirmation, m domain.Mutation) (domain.DirectMemoryReceipt, error) {
			if !localPromptRequest(q.r) {
				return domain.DirectMemoryReceipt{}, domain.Forbidden
			}
			return s.ApplyDirectMemory(q.ctx, q.id("chat"), in, m)
		})),
		localAccountRoute(read(directChatPath+"/messages", pageFields+" after_sequence message_id", func(q request) (domain.Page[domain.Message], error) {
			return s.DirectHistory(q.ctx, q.id("chat"), q.history)
		})),
		localAccountRoute(change(http.MethodPost, directChatPath+"/messages", "", http.StatusCreated, func(q request, in domain.DirectMessageInput, m domain.Mutation) (domain.MessageResult, error) {
			in.LocalInput = localPromptRequest(q.r)
			return s.SendDirectMessage(q.ctx, q.id("chat"), in, m)
		})),
		localAccountRoute(read(directChatPath+"/bot-lookups/{message}", "", func(q request) (domain.DirectLookup, error) {
			if forwardedOrAuthorized(q.r) {
				return domain.DirectLookup{}, domain.Forbidden
			}
			return s.DirectLookup(q.ctx, q.id("chat"), q.id("message"))
		})),
		localAccountRoute(read(directChatPath+"/routines/{message}", "", func(q request) (domain.DirectRoutine, error) {
			return s.DirectRoutine(q.ctx, q.id("chat"), q.id("message"))
		})),
		localAccountRoute(change(http.MethodPost, directChatPath+"/routines/{message}", "", http.StatusOK, func(q request, in domain.DirectRoutineDecision, m domain.Mutation) (domain.DirectRoutine, error) {
			if !localPromptRequest(q.r) {
				return domain.DirectRoutine{}, domain.Forbidden
			}
			return s.DecideDirectRoutine(q.ctx, q.id("chat"), q.id("message"), in, m)
		})),
		localAccountRoute(read(directChatPath+"/team-plans/{message}", "", func(q request) (domain.DirectTeamPlan, error) {
			return s.DirectTeamPlan(q.ctx, q.id("chat"), q.id("message"))
		})),
		localAccountRoute(change(http.MethodPost, directChatPath+"/team-plans/{message}", "", http.StatusOK, func(q request, in domain.DirectTeamDecision, m domain.Mutation) (domain.DirectTeamPlan, error) {
			if !localPromptRequest(q.r) {
				return domain.DirectTeamPlan{}, domain.Forbidden
			}
			return s.DecideDirectTeam(q.ctx, q.id("chat"), q.id("message"), in, m)
		})),
		localAccountRoute(change(http.MethodPost, directChatPath+"/read", "", http.StatusOK, func(q request, in domain.DirectReadInput, m domain.Mutation) (domain.DirectChat, error) {
			return s.ReadDirectChat(q.ctx, q.id("chat"), in, m)
		})),
		localAccountRoute(receiptWithInput(s, http.MethodPost, directChatPath+"/read", receiptTarget[domain.DirectReadInput]("read_direct_chat", "chat"), func(q request, in domain.DirectReadInput, c domain.DirectChat) (map[string]domain.ID, error) {
			if c.ID != q.id("chat") || c.ThroughMessageID == "" || in.ThroughMessageID == "" {
				return nil, domain.PreconditionFailed
			}
			return map[string]domain.ID{"id": c.ID, "through_message_id": in.ThroughMessageID}, nil
		})),
		localAccountRoute(change(http.MethodPost, directChatPath+"/reconcile", "", http.StatusOK, func(q request, in domain.DirectReconcileInput, m domain.Mutation) (domain.DirectReconcileResult, error) {
			return s.ReconcileDirectChat(q.ctx, q.id("chat"), in, m)
		})),
		localAccountRoute(read(directChatPath+"/activity", "", func(q request) (domain.DirectActivity, error) {
			return s.DirectActivity(q.ctx, q.id("chat"))
		})),
		localAccountRoute(attachmentUploadRoute(s, directChatPath)),
		localAccountRoute(read(directChatPath+"/attachments/{attachment}/content", "", func(q request) (domain.AttachmentContent, error) {
			return s.DirectAttachmentContent(q.ctx, q.id("chat"), q.id("attachment"))
		})),
		attachmentUploadRoute(s, channelPath),
		read(channelPath+"/attachments/{attachment}/content", "", func(q request) (domain.AttachmentContent, error) {
			return s.AttachmentContent(q.ctx, q.scope, q.id("attachment"))
		}),
		localAccountRoute(change(http.MethodPost, worktreePublicationPath, "", http.StatusOK, func(q request, body domain.PublicationInput, m domain.Mutation) (domain.PublicationView, error) {
			if q.r.Header.Get("Origin") == "" {
				return domain.PublicationView{}, domain.Problem{Code: domain.Forbidden, Message: "请在本机工作区界面操作工作树发布"}
			}
			return s.PublishWorktree(q.ctx, q.id("project"), q.id("attempt"), body, m)
		})),
		localAccountRoute(change(http.MethodPost, worktreeSyncPath, "", http.StatusOK, func(q request, body domain.WorktreeSyncInput, mutation domain.Mutation) (domain.WorktreeSyncResult, error) {
			return s.SyncWorktree(q.ctx, q.id("project"), q.id("attempt"), body, mutation)
		})),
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
		localAccountRoute(change(http.MethodPost, projectPath+"/project-experiences/{experience}/retire", "", http.StatusOK, func(q request, body domain.RetireExperienceInput, mutation domain.Mutation) (domain.ProjectExperience, error) {
			return s.RetireExperience(q.ctx, q.id("project"), q.id("experience"), body, mutation)
		})),
		change(http.MethodPost, projectPath+"/project-experiences/{experience}/share", "", http.StatusCreated, func(q request, body domain.ShareExperienceInput, mutation domain.Mutation) (domain.MessageResult, error) {
			return s.ShareExperience(q.ctx, q.id("project"), q.id("experience"), body, mutation)
		}),
	}
}
