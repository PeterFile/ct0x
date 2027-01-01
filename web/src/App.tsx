import { useCallback, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState, useSyncExternalStore } from "react";
import type { ComponentProps, ComponentType, ReactNode } from "react";
import { api, channelPath, projectPath, readLocal, removeLocal, request, restoreDirectReadReceipts, streamKey, subscribeJournal, unconfirmedWrites, writeLocal } from "./api/client";
import type { Write } from "./api/client";
import { isClient } from "./api/clientState";
import type { BranchSource } from "./api/types";
import type { InspectionGrant } from "./api/suggestions";
import { directChatsPath, directPath } from "./api/directChats";
import { inQuestionChat } from "./api/answers";
import { eventRevision, useEvents } from "./api/events";
import { useCatalog, useQuery } from "./api/queries";
import type { AgentProfile, AnswerInput, Channel, ConversationIndex, Decision, DirectChat, EventType, ExperienceInput, FileChange, InboxChannel, Member, Message, MessageResult, Project, ProjectExperience, ProviderStatus, RunChanges, Scope, ScopeDeleteReceipt, SkillInput, Task, Workspace } from "./api/types";
import { MemberIdentities } from "./Avatar";
import { MemberActivity } from "./features/members/MemberActivity";
import { MemberWork, MemberWorkPanel, MemberWorkTitle } from "./features/members/MemberWork";
import { Icon } from "./Icon";
import { AlertBanner } from "./ui/Alert";
import { Badge } from "./ui/Badge";
import { Button } from "./ui/Button";
import { EmptyState } from "./ui/EmptyState";
import { ChannelProfile, type SidebarPanel } from "./shell/ChannelProfile";
import { ChannelAvatarMotion } from "./shell/ChannelAvatarMotion";
import { useIconTips } from "./ui/useIconTips";
import { QuotaMonitor } from "./features/accounts/QuotaMonitor";
import { ArtifactNavigation } from "./features/artifacts/ArtifactNavigation";
import { ChangeVisibility } from "./features/changes/ChangeVisibility";
import { useLocale } from "./i18n";
import { t } from "./i18n/shell";
import { settingsNavigation, type SettingsPage } from "./shell/settings";
import { GeneralSettings } from "./shell/GeneralSettings";
import { AppShell } from "./shell/AppShell";
import { useChannelSearch } from "./shell/ChannelTools";
import { clearSentSubarea, SubareaBar, SubareaEntry, Subareas, SubareaSplitHeader, type SubareaContext, type SubareaView } from "./features/chat/Subareas";
import { Chat, type ComposerPosition } from "./features/chat/Chat";
import { DeadLetters } from "./features/chat/DeadLetters";
import { useExperienceShares, type ExperiencePage } from "./features/chat/ExperienceNotice";
import { ChangeProjects } from "./features/changes/ChangeProjects";
import { answerDraftKey, clearSentAnswer } from "./features/chat/answers";
import { clearSentDraft } from "./features/chat/draft";
import { useRunTargets } from "./features/chat/RunDestination";
import { ExecutorSwitch } from "./features/chat/ExecutorSwitch";
import { useChatUploads } from "./features/chat/uploads";
import { HistorySearch, type HistorySession } from "./features/chat/HistorySearch";
import { captureReadingPosition, sourcePath, type MessageJump } from "./features/chat/history";
import { inboxReadBody, inlineDecisionKind, summarizeInbox } from "./features/inbox/inboxData";
import { ChannelReceipts, DecisionCard, Inbox, InboxTrigger, pendingDecisionAnswer, useDecisionReminders } from "./features/inbox/Inbox";
import { useQuestionReceipts } from "./features/inbox/QuestionCard";
import { Suggestions, type InspectionDestination } from "./features/suggestions/Suggestions";
import { AnswerWorkspace } from "./features/inbox/AnswerWorkspace";
import { ChannelMembers } from "./features/members/ChannelMembers";
import { MemberEditor, Members, ProfileDialog } from "./features/members/People";
import { SettingsExit } from "./shell/settingsExit";
import { Bots, type BotTarget } from "./features/members/Bots";
import { Schedules } from "./features/schedules/Schedules";
import { AgentDirectory } from "./features/members/ModelFields";
import OperationsPanel from "./features/operations";
import { WorkResult } from "./features/operations/WorkResult";
import type { PanelContext } from "./features/operations/shared";
import { hasTaskContent, useTaskDrafts } from "./features/operations/task-draft";
import { createSkillDrafts } from "./features/operations/skill-draft";
import { createExperienceDrafts } from "./features/operations/experience-draft";
import { useBotCheckins } from "./features/workspace/BotCheckins";
import { ExecutionInbox } from "./features/operations/ExecutionRecovery";
import { MemberHistoryLink } from "./features/members/MemberHistoryLink";
import { Journal, readInboxJournal } from "./features/workspace/Journal";
import { RemoteAccess } from "./features/workspace/RemoteAccess";
import { messageParams, normalizeView, objectId, pushView, readView, viewIndex, viewLink, viewParams } from "./viewLink";
import type { InboxTab } from "./features/inbox/inboxData";
import { QuickChannel } from "./features/workspace/QuickChannel";
import type { ChannelDraft } from "./features/workspace/ScopeSettings";
import { ProjectTree } from "./features/workspace/ProjectTree";
import { BotPanel } from "./features/workspace/BotPanel";
import { BranchOrigin, DirectHeader, directTitles, type DirectList } from "./features/workspace/DirectChats";

const globalOperations = { models: "providers", usage: "usage", skills: "skills" } as const;
const channelOperations = { tasks: "任务", sessions: "会话", changes: "项目变更", experiences: "项目经验", skills: "项目技能", terminal: "终端" } as const;
const contextPanels = { members: "频道成员", member: "成员历史", history: "搜索历史", decisions: "本频道待决" } as const;
const channelPanels = { ...contextPanels, ...channelOperations };
type OperationsSection = typeof globalOperations[keyof typeof globalOperations] | keyof typeof channelOperations;
type OperationsProps = PanelContext & { navigation?: ReactNode; section: OperationsSection; onClose?: () => void; closeLabel?: string };
type ActivePanel = keyof typeof channelPanels | "direct";
type GlobalPage = SettingsPage | "schedules" | "profiles";
type Selection = { projectId?: string; directId?: string; subareaId?: string; channels: Record<string, string> };
type Target = MessageJump & { path: string; subareaId?: string };
const selectionKey = "aw:v1:selection";
const subareaViewKey = "aw:v1:subarea-view";
const emptyMembers: Member[] = [];
const emptyDecisions: ReadonlyMap<string, Decision> = new Map();

function botTarget(params: URLSearchParams): BotTarget | undefined {
  const id = params.get("bot");
  if (!id) return;
  if (id === "new" || id === "copy") return { kind: id };
  return { kind: params.has("doc") ? "documents" : params.has("log") ? "log" : "edit", id };
}

function readSubareaView(): SubareaView {
  return readLocal<unknown>(subareaViewKey, "full") === "split" ? "split" : "full";
}

function panelParams(panel: string | undefined, project?: string, channel?: string, direct?: string) {
  const params = new URLSearchParams();
  if (direct) params.set("direct", direct);
  if (panel) {
    params.set("panel", panel);
    if (objectId(project) && objectId(channel)) {
      params.set("project", project!);
      params.set("channel", channel!);
    }
  }
  return params;
}

function sourceTarget(source: BranchSource, ticket: number, verified?: Message): Target {
  return { source, path: sourcePath(source), id: source.message_id, subareaId: source.subarea_id, ticket, verified };
}

function sourceSelection(current: Selection, source: BranchSource): Selection {
  return source.direct_chat_id !== undefined ? { ...current, directId: source.direct_chat_id, subareaId: undefined } : {
    projectId: source.project_id, channels: { ...current.channels, [source.project_id]: source.channel_id }, subareaId: source.subarea_id,
  };
}

function selectScope(current: Selection, { scope, source }: ReturnType<typeof readView>) {
  if (source) return sourceSelection(current, source);
  if (!scope || current.projectId === scope.project && current.channels[scope.project] === scope.channel) return current;
  return { projectId: scope.project, channels: { ...current.channels, [scope.project]: scope.channel } };
}

const singleLayout = "(width < 44rem)";
const splitLayout = "(width < 70rem)";
const threePaneLayout = "(width < 86rem)";

function layoutCapacity(threePanes: boolean) {
  if (window.matchMedia?.(singleLayout).matches) return "single";
  return window.matchMedia?.(threePanes ? threePaneLayout : splitLayout).matches ? "split" : "full";
}

function subscribeLayout(onChange: () => void) {
  const media = [singleLayout, splitLayout, threePaneLayout].map(query => window.matchMedia?.(query));
  for (const query of media) query?.addEventListener("change", onChange);
  return () => {
    for (const query of media) query?.removeEventListener("change", onChange);
  };
}

const operationEvents: Record<OperationsSection, readonly EventType[]> = {
  tasks: ["task", "turn", "decision", "delivery", "member", "provider", "policy"],
  changes: ["turn", "task", "member"], terminal: ["terminal", "provider"],
  sessions: ["session", "turn"], experiences: ["experience", "message", "task"],
  usage: ["turn", "session", "project", "channel", "direct_chat", "member", "task"],
  providers: ["provider", "member"],
  skills: ["skill"],
};

export function App({ Operations = OperationsPanel }: { Operations?: ComponentType<OperationsProps> } = {}) {
  useLocale();
  useIconTips();
  const [initial] = useState(() => readView());
  useLayoutEffect(() => {
    normalizeView();
    if (history.state?.awIndex == null) history.replaceState({ ...history.state, awIndex: 0 }, "");
  }, [initial]);
  const [selection, setSelection] = useState<Selection>(() => selectScope({
    ...readLocal<Selection>(selectionKey, { channels: {} }), directId: initial.direct,
  }, initial));
  const directId = selection.directId;
  const exit = useRef<((leave: () => void) => void) | null>(null);
  const restored = useRef(false);
  const afterHistoryStep = useRef<(() => void) | undefined>(undefined);
  const [subareaView, setSubareaViewState] = useState<SubareaView>(readSubareaView);
  const setSubareaView = useCallback((next: SubareaView) => {
    writeLocal(subareaViewKey, next);
    setSubareaViewState(next);
  }, []);
  const [page, setPage] = useState<GlobalPage | undefined>(initial.page === "bots" ? undefined : initial.page);
  const [bot, setBot] = useState(() => initial.page === "bots" ? botTarget(viewParams()) : undefined);
  const [botVisit, visitBot] = useReducer((value: number) => value + 1, Number(initial.page === "bots"));
  const botExit = useRef<((leave: () => void) => void) | null>(null);
  const workspaceEditorExit = useRef<((leave: () => void) => void) | null>(null);
  const botTrigger = useRef<Element | null>(null);
  const botLink = useRef<{ params: URLSearchParams; index: number } | undefined>(undefined);
  const [catalogVisit, revisitCatalog] = useReducer((current: number) => current + 1, 0);
  const [membersPath, setMembersPath] = useState<string>();
  const manageChannel = useRef<(channel: Channel) => void>(null);
  const [panel, setPanel] = useState<ActivePanel | undefined>(initial.panel);
  const [experienceEntry, setExperienceEntry] = useState<(ExperiencePage & { path: string; ticket: number })>();
  const [requestedPane, setPane] = useState<"list" | "chat" | undefined>(initial.page === "bots" ? bot ? "chat" : "list" : directId || selection.projectId || initial.panel ? undefined : "list");
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const sidebarToggle = useRef<HTMLButtonElement>(null);
  const focusSidebar = useRef(false);
  const [jump, setJump] = useState<Target | undefined>(() => initial.source && sourceTarget(initial.source, 1));
  const [suggestions, setSuggestions] = useState<{ trigger: HTMLButtonElement }>();
  const [deadLetters, setDeadLetters] = useState<{ path: string; trigger: HTMLButtonElement; messageId?: string }>();
  const deadLetterButton = useRef<HTMLButtonElement>(null);
  const noticeOrigin = useRef<{ path: string; task: string; message: string } | null>(null);
  const [mention, setMention] = useState<Target>();
  const [taskReference, setTaskReference] = useState<{ path: string; ticket: number; task: Pick<Task, "id" | "title"> }>();
  const [detailArea, setDetailArea] = useState<string>();
  const [detailFooter, setDetailFooter] = useState<HTMLDivElement | null>(null);
  const [focusedTask, setFocusedTask] = useState<{ id: string; ticket: number }>();
  const [focusedRun, setFocusedRun] = useState<ComponentProps<typeof WorkResult>["target"]>();
  const [focusedChange, setFocusedChange] = useState<{ path: string; run: RunChanges; file: FileChange; ticket: number }>();
  const [focusedMember, setFocusedMember] = useState<{ path: string; member: Member }>();
  const chatUploads = useChatUploads();
  const [composerPositions] = useState(() => new Map<string, ComposerPosition>());
  const taskDrafts = useTaskDrafts();
  const [skillDrafts] = useState(createSkillDrafts);
  const [experienceDrafts] = useState(createExperienceDrafts);
  const [focusedDecision, setFocusedDecision] = useState<Pick<Decision, "id" | "version">>();
  const [inbox, setInbox] = useState<{ tab: InboxTab; focused?: Pick<Decision, "id" | "version">; prior: Element | null } | undefined>(
    initial.inbox ? { tab: initial.inbox, prior: null } : undefined,
  );
  const [origins, setOrigins] = useState<{
    selection: Selection; pane: typeof pane; panel?: ActivePanel; page?: GlobalPage; path: string;
    focusedMember?: { path: string; member: Member };
    prior: Element | null; restorePosition: () => void;
  }[]>([]);
  const [restoredChat, setRestoredChat] = useState(0);
  const returnFocus = useRef<{ path: string; composer: boolean } | null>(null);
  const [answerIssue, setAnswerIssue] = useState("");
  const [answerChannel, setAnswerChannel] = useState("");
  const [subareaChannel, setSubareaChannel] = useState("");
  const [removedScopes, markRemoved] = useReducer((current: ReadonlySet<string>, path: string) => new Set(current).add(path), new Set<string>());
  const ticket = useRef(initial.source ? 1 : 0);
  const [channelDrafts] = useState(() => new Map<string, ChannelDraft>());
  const [historySessions] = useState(() => new Map<string, HistorySession>());
  const [local, invalidate] = useReducer((current: Record<string, number>, type: EventType | "reset" | "workspace") => ({ ...current, [type]: (current[type] ?? 0) + 1 }), {});
  const [journalRevision, updateJournal] = useReducer((current: number) => current + 1, 0);
  const capacity = useSyncExternalStore(subscribeLayout, () => layoutCapacity(Boolean(panel && subareaView === "split" && selection.subareaId)));
  const { changes, status, activity, activityFresh } = useEvents(!directId && selection.projectId && selection.channels[selection.projectId]
    ? { project_id: selection.projectId, channel_id: selection.channels[selection.projectId], subarea_id: selection.subareaId } : undefined);
  const projectRevision = revision("project");
  const bindingRevision = projectRevision + Number(status === "live");
  const directRevision = revision("direct_chat") + bindingRevision + revision("bot");
  const conversationRevision = directRevision + revision("channel") + revision("message");
  const conversations = useQuery<ConversationIndex>(api + "/conversations", conversationRevision);
  const directList = useCatalog<DirectChat>(directChatsPath, directRevision);
  const chats = useMemo(() => directList.data && directTitles(directList.data), [directList.data]);
  const direct = chats?.find(chat => chat.id === directId);
  const directReady = directList.revision === directRevision && !directList.error;
  const [verifiedBinding, setVerifiedBinding] = useState(bindingRevision);
  useLayoutEffect(() => {
    if (directReady) setVerifiedBinding(bindingRevision);
  }, [directReady, bindingRevision]);
  const directCheck = direct?.project_id && !direct.read_only && !directReady ?
    directList.error ? "unavailable" : verifiedBinding !== bindingRevision ? "checking" : undefined : undefined;
  const refreshDirect = useCallback(() => invalidate("direct_chat"), []);
  const projects = useCatalog<Project>(`${api}/projects`, projectRevision);
  const availableProjects = useMemo(() => projects.data?.filter(item => !removedScopes.has(projectPath(item.id))), [projects.data, removedScopes]);
  const project = directId ? undefined : availableProjects?.find(item => item.id === selection.projectId)
    ?? (!jump?.source && projects.revision === projectRevision ? availableProjects?.find(item => !item.archived_at) ?? availableProjects?.[0] : undefined);
  const projectId = directId ? undefined : project?.id ?? (projects.revision === projectRevision && availableProjects ? undefined : selection.projectId);
  const rememberedChannel = projectId ? selection.channels[projectId] : undefined;
  const channelRevision = revision("channel", { project_id: projectId });
  const channels = useCatalog<Channel>(projectId ? `${projectPath(projectId)}/channels` : "", channelRevision);
  const availableChannels = useMemo(() => channels.data?.filter(item => !removedScopes.has(channelPath({
    project_id: item.project_id, channel_id: item.id,
  }))), [channels.data, removedScopes]);
  const channel = availableChannels?.find(item => item.id === rememberedChannel && item.project_id === projectId)
    ?? (!jump?.source && channels.revision === channelRevision ? availableChannels?.find(item => item.id === project?.default_channel_id && !item.archived_at)
      ?? availableChannels?.find(item => !item.archived_at) ?? availableChannels?.[0] : undefined);
  const scopeArchived = Boolean(project?.archived_at || channel?.archived_at);
  const channelId = channel?.id;
  const scope: Scope | undefined = projectId ? { project_id: projectId, channel_id: channelId } : undefined;
  const path = scope?.channel_id ? channelPath(scope) : "";
  useLayoutEffect(() => {
    if (deadLetters && (deadLetters.path !== path || page || inbox)) setDeadLetters(undefined);
  }, [path, page, inbox, deadLetters]);
  const shares = useExperienceShares(scopeArchived ? "" : path);
  const experiencePage = experienceEntry?.path === path && !scopeArchived ? experienceEntry : undefined;
  useLayoutEffect(() => {
    if (panel !== "experiences" || !experiencePage) setExperienceEntry(undefined);
  }, [panel, experiencePage]);
  const subareaId = selection.projectId === projectId && channelId === rememberedChannel ? selection.subareaId : undefined;
  const location = directId ? directPath(directId) : streamKey(path, subareaId);
  const mobile = capacity === "single";
  const showSplitSubarea = Boolean(subareaView === "split" && !mobile && path && subareaId);
  const primarySubareaId = showSplitSubarea ? undefined : subareaId;
  const showFullSubareaBar = Boolean(path && primarySubareaId);
  const workspaceLayout = capacity === "split" && !panel && !showSplitSubarea ? "full" : capacity;
  const layout = bot && !mobile ? "full" : workspaceLayout;
  const treeFailed = Boolean(projects.error || channels.error);
  const needsProject = mobile && !jump?.source && !directId && !path && (treeFailed || availableProjects?.length === 0 || availableChannels?.length === 0);
  const pane = requestedPane ?? (needsProject ? "list" : "chat");
  const treeVisible = layout === "full" ? !sidebarCollapsed : mobile ? pane === "list" : drawerOpen;

  useLayoutEffect(() => {
    if (layout !== "split") setDrawerOpen(false);
  }, [layout]);

  useLayoutEffect(() => {
    if (!focusSidebar.current) return;
    focusSidebar.current = false;
    const target = treeVisible ? document.getElementById("project-list") : sidebarToggle.current;
    target?.focus({ preventScroll: true });
  }, [treeVisible]);

  function toggleSidebar() {
    focusSidebar.current = true;
    if (layout === "split") setDrawerOpen(!treeVisible);
    else if (mobile) setPane(treeVisible ? "chat" : "list");
    else {
      setSidebarCollapsed(treeVisible);
      if (treeVisible) setPane("chat");
    }
  }

  const channelVisible = !!path && !page && !bot && !inbox && !drawerOpen && (!mobile || pane === "chat");
  const membersOpen = membersPath === path && channelVisible && (!mobile || !panel);
  useLayoutEffect(() => {
    if (!membersOpen && membersPath) setMembersPath(undefined);
  }, [membersOpen, membersPath]);

  function openMembers() {
    setDrawerOpen(false);
    setPane("chat");
    if (sidebarOpen) return showSidebar("members");
    if (mobile) closeContext();
    setMembersPath(path);
  }

  const historyOpen = !!path && panel === "history";
  const { historyInput, openSearch, closeSearch } = useChannelSearch(
    channelVisible && !membersOpen && (!mobile || !panel || historyOpen),
    historyOpen,
    open => {
      setFocusedMember(undefined);
      setPanel(open ? "history" : undefined);
      setPane("chat");
    },
  );
  const tasks = useCatalog<Task>(path ? path + "/tasks" : "", revision("task", scope) + revision("turn", scope) + revision("decision", scope));
  const taskById = useMemo(() => new Map(tasks.data?.map(task => [task.id, task])), [tasks.data]);
  const runTargets = useRunTargets(!scopeArchived && !page ? scope : undefined,
    revision("turn", scope) + revision("task", scope) + Number(status === "live"), status === "offline");
  const activeTask = subareaId ? taskById.get(subareaId) : undefined;
  const sidebarPage = panel === "decisions" ? "tasks" : panel;
  const scopedPage = path && sidebarPage && sidebarPage in channelOperations ? sidebarPage as keyof typeof channelOperations : undefined;
  const contextPanel = panel && panel in contextPanels ? panel as keyof typeof contextPanels : undefined;
  const workspaceRevision = (local.reset ?? 0) + (local.workspace ?? 0);
  const workspace = useQuery<Workspace>(`${api}/workspace`, workspaceRevision);
  const browserSharing = !isClient && !workspace.error && !!workspace.data?.id && !workspace.data.team_host_id;
  const workspaceName = workspace.data?.team_host_id ? t("团队工作区") : workspace.data?.id === "workspace-default" && workspace.data.name === "默认工作空间"
    ? t("默认工作空间") : workspace.data?.name;
  const members = useCatalog<Member>(path ? `${path}/members?include_left=true` : "", revision("member", scope));
  const rosterPanel = panel === "members";
  const [editingAgent, setEditingAgent] = useState<{ path: string; id: string }>();
  const [scheduleEntry, setScheduleEntry] = useState<string | InspectionGrant>();
  const editMember = !scopeArchived && editingAgent?.path === path
    ? members.data?.find(item => item.id === editingAgent.id && item.status === "active") : undefined;
  const loadMembers = membersOpen || rosterPanel || !!editMember;
  const activeMember = panel === "member" && focusedMember?.path === path
    ? members.data?.find(item => item.id === focusedMember.member.id) ?? focusedMember.member : undefined;
  const profiles = useCatalog<AgentProfile>(page === "profiles" || membersOpen || rosterPanel ? `${api}/agent-profiles` : "", revision("agent_profile"));
  const providerRevision = revision("provider");
  const providers = useQuery<ProviderStatus[]>(page === "profiles" || bot || loadMembers ? `${api}/providers` : "", providerRevision);
  const decisionRevision = revision("decision") + bindingRevision + revision("channel");
  const receiptRevision = decisionRevision + revision("turn") + revision("delivery");
  const directMessageRevision = revision("direct_chat", { entity_id: directId });
  const directQuestionRevision = directMessageRevision + revision("decision") + bindingRevision + revision("bot");
  const directHistory = useCatalog<Decision>(direct ? directPath(direct.id) + "/decisions" : "", directQuestionRevision);
  const directQuestions = useMemo(() => {
    const pending = new Map<string, Decision>();
    const history = new Map<string, Decision>();
    for (const item of directHistory.data ?? []) {
      if (!inQuestionChat(item, direct)) continue;
      const target = item.status === "open" ? pending : history;
      target.set(item.source_message_id, item);
    }
    return { pending, history };
  }, [directHistory.data, direct]);
  const answerRevision = revision("decision", scope) + revision("turn", scope) + revision("delivery", scope) + Number(status === "live");
  const { answers, hasReceipts } = useQuestionReceipts(!scopeArchived && (path === answerChannel || path === subareaChannel || scopedPage === "tasks") ? scope : undefined, answerRevision);
  const answersByMessage = useMemo(() => new Map(answers?.map(item => [item.source_message_id, item])), [answers]);
  const inboxRevision = projectRevision + revision("channel") + revision("message") + revision("inbox");
  const unread = useQuery<InboxChannel[]>(`${api}/me/inbox`, inboxRevision);
  const summary = useMemo(() => summarizeInbox(unread.error ? undefined : unread.data, chats), [unread.data, unread.error, chats]);
  const markRead = useCallback((channel: InboxChannel) => {
    void request(`${api}/me/inbox/read`, { method: "POST", body: inboxReadBody([channel]) })
      .then(() => invalidate("inbox"), () => {});
  }, []);
  const decisions = useCatalog<Decision>(`${api}/me/pending-decisions`, decisionRevision);
  const decisionsReady = decisions.revision === decisionRevision && !decisions.error;
  const unresolved = useMemo(() => decisions.data?.filter(item => item.status === "open" &&
    (item.relay !== "direct_chat" || inQuestionChat(item, summary.directById.get(item.direct_chat_id)))), [decisions.data, summary.directById]);
  const journal = useMemo(readInboxJournal, [journalRevision]);
  const writes = useMemo(() => journal ?? [], [journal]);
  const unconfirmedCount = useMemo(() => journal && unconfirmedWrites(journal).length, [journal]);
  const pendingWrites = unconfirmedCount === undefined || unconfirmedCount > 0;
  const waiting = useMemo(() => new Set(unresolved?.filter(item => pendingDecisionAnswer(item, writes)).map(item => item.id)), [unresolved, writes]);
  const actionable = useMemo(() => unresolved?.filter(item => !waiting.has(item.id) &&
    (!item.expires_at || Date.parse(item.expires_at) > Date.now())), [unresolved, waiting, decisionRevision]);
  const pendingCount = decisions.error || unconfirmedCount === undefined ? undefined : (actionable?.length ?? 0) + unconfirmedCount;
  const channelItems = useMemo(() =>
    unresolved?.filter(decision => decision.relay !== "direct_chat" && decision.project_id === projectId && decision.channel_id === channelId) ?? [], [unresolved, projectId, channelId]);
  useEffect(() => {
    const now = Date.now();
    let next = Infinity;
    for (const item of unresolved ?? []) {
      if (!item.expires_at) continue;
      const deadline = Date.parse(item.expires_at);
      if (deadline > now) next = Math.min(next, deadline);
    }
    if (!Number.isFinite(next)) return;
    const timer = setTimeout(() => invalidate("decision"), Math.min(next - now, 2147483647));
    return () => clearTimeout(timer);
  }, [unresolved, decisionRevision]);
  const channelDecisions = useMemo(() => channelItems.filter(item => !waiting.has(item.id)), [channelItems, waiting]);
  const decisionsFor = useCallback((areaId?: string) => {
    const byMessage = new Map<string, Decision>();
    for (const decision of channelItems) {
      if (decision.subarea_id !== areaId || waiting.has(decision.id) && !inlineDecisionKind(decision)) continue;
      if (!byMessage.has(decision.source_message_id)) {
        byMessage.set(decision.source_message_id, decision);
      }
    }
    return byMessage;
  }, [channelItems, waiting]);
  const primaryDecisionsByMessage = useMemo(() => decisionsFor(primarySubareaId), [decisionsFor, primarySubareaId]);
  const splitDecisionsByMessage = useMemo(() => showSplitSubarea ? decisionsFor(subareaId) : emptyDecisions, [decisionsFor, showSplitSubarea, subareaId]);
  const checkins = useBotCheckins({
    primary: status === "live" && !conversations.error ? conversations.data?.bots.find(item => item.primary) : undefined,
    revision: decisionRevision + directRevision + revision("turn") + revision("member") + revision("policy") + revision("task") + revision("provider"),
    chat: directReady && conversations.revision === conversationRevision ? direct : undefined,
    decisions: decisionsReady && directReady ? actionable : undefined,
    writes,
    onProfile: id => openBot({ kind: "edit", id }),
    location: JSON.stringify([location, botVisit, page, panel, inbox?.tab]),
    beforeLocate: bot ? leaveBot : undefined,
    decisionError: decisions.error || directList.error,
    retryQuestions: refreshQuestions,
    onLocate: question => {
      if (question.relay === "direct_chat") {
        if (inbox) jumpFromInbox({ directId: question.direct_chat_id }, question.source_message_id);
        else openDirect(question.direct_chat_id, question.source_message_id);
      } else if (inbox) jumpFromInbox(question, question.source_message_id, question);
      else reopenDecision(question);
    },
  });
  const reminder = useDecisionReminders(unresolved, waiting, !!inbox, contextPanel === "decisions" ? path : undefined);

  function revision(type: EventType, eventScope?: Partial<Scope> & { entity_id?: string }) {
    return (local.reset ?? 0) + (local[type] ?? 0) + eventRevision(changes, type, eventScope);
  }

  const deferDefaultChannel = initial.page === "usage" && page === "usage" && !selection.projectId;
  useLayoutEffect(() => {
    if (deferDefaultChannel || !projectId || !channelId || (selection.projectId === projectId && channelId === rememberedChannel)) return;
    const next = { projectId, channels: { ...selection.channels, [projectId]: channelId } };
    setSelection(next);
    writeLocal(selectionKey, next);
  }, [deferDefaultChannel, projectId, channelId, rememberedChannel, selection]);

  useLayoutEffect(() => {
    if (bot || page) return;
    const trigger = botTrigger.current;
    botTrigger.current = null;
    if (trigger instanceof HTMLElement && trigger.isConnected && !trigger.closest("[hidden]")) {
      trigger.focus({ preventScroll: true });
    }
  }, [bot, page]);

  function checkBotExit(next: () => void) {
    if (!botExit.current) return next();
    setPage(undefined);
    if (mobile) setPane("chat");
    botExit.current(next);
  }

  function openBot(target: BotTarget) {
    const trigger = document.activeElement;
    function show() {
      botLink.current = undefined;
      botTrigger.current = trigger;
      setPage(undefined);
      setBot(target);
      visitBot();
      setDrawerOpen(false);
      setPane("chat");
    }
    checkBotExit(show);
  }

  function closeBot() {
    setBot(undefined);
    if (mobile) setPane("list");
    else if (workspaceLayout === "split") setDrawerOpen(true);
    else setSidebarCollapsed(false);
  }

  function leaveBot(next: () => void) {
    function leave() {
      if (bot) closeBot();
      next();
    }
    checkBotExit(leave);
  }

  useEffect(() => {
    if (suggestions && page !== "schedules") setSuggestions(undefined);
  }, [page, suggestions]);

  useEffect(() => {
    const unsubscribe = subscribeJournal(updateJournal);
    const controller = new AbortController();
    void restoreDirectReadReceipts(controller.signal);
    return () => {
      controller.abort();
      unsubscribe();
    };
  }, []);

  function navigate(project_id?: string, channel_id?: string, origin?: string, channelsByProject = selection.channels, targetSubareaId?: string) {
    const next = { projectId: project_id, subareaId: targetSubareaId, channels: project_id && channel_id ? { ...channelsByProject, [project_id]: channel_id } : channelsByProject };
    selectChat(next, channel_id ? "chat" : "list", project_id && channel_id && origin ? {
      path: channelPath({ project_id, channel_id }), subareaId: targetSubareaId, id: origin, ticket: ++ticket.current,
    } : undefined);
  }

  function openDirect(id: string, message?: string) {
    if (!directId && !inbox) history.replaceState({ ...history.state, awSelection: selection }, "");
    selectChat({ ...selection, directId: id, subareaId: undefined }, "chat", message ? {
      path: directPath(id), id: message, ticket: ++ticket.current,
    } : undefined);
  }

  function returnToSource(source: BranchSource, message: Message) {
    selectChat(sourceSelection(selection, source), "chat", sourceTarget(source, ++ticket.current, message));
  }

  function selectChat(next: Selection, nextPane: typeof pane, target?: Target) {
    setMembersPath(undefined);
    setDrawerOpen(false);
    if (nextPane === "list" && !mobile) setSidebarCollapsed(false);
    writeLocal(selectionKey, next);
    setSelection(next);
    setBot(undefined);
    setPage(undefined);
    setPanel(next.directId && !mobile && !target && panel === "direct" ? "direct" : undefined);
    setFocusedMember(undefined);
    setFocusedTask(undefined);
    setFocusedChange(undefined);
    setTaskReference(undefined);
    setFocusedDecision(undefined);
    setMention(undefined);
    setJump(target);
    setPane(nextPane);
  }

  useLayoutEffect(() => {
    const saved = noticeOrigin.current;
    if (saved && (saved.path !== path || saved.task !== subareaId)) noticeOrigin.current = null;
  }, [path, subareaId]);

  const openSubarea = useCallback((id?: string, origin?: string, notice?: string) => {
    setDrawerOpen(false);
    const saved = noticeOrigin.current;
    noticeOrigin.current = id && notice ? { path, task: id, message: notice } : null;
    const next = { ...selection, subareaId: id };
    writeLocal(selectionKey, next);
    setSelection(next);
    setPane("chat");
    if (mobile || subareaView !== "split" || origin) {
      setPanel(undefined);
      setFocusedMember(undefined);
      setFocusedTask(undefined);
    }
    setMention(undefined);
    setTaskReference(undefined);
    setJump(origin ? { path, subareaId: id, ticket: ++ticket.current, id: origin } :
      !id && saved?.path === path && saved.task === primarySubareaId ?
        { path, ticket: ++ticket.current, id: saved.message, focusNotice: true } : undefined);
  }, [mobile, path, primarySubareaId, selection, subareaView]);

  const locateMessage = useCallback((message: Message) => {
    if (message.project_id === projectId && message.channel_id === channelId) openSubarea(message.subarea_id, message.id);
  }, [projectId, channelId, openSubarea]);

  function scopeDeleted(deleted: Scope) {
    const removed = deleted.channel_id ? channelPath(deleted) : projectPath(deleted.project_id);
    markRemoved(removed);
    for (const path of channelDrafts.keys()) {
      if (path === removed || path.startsWith(removed + "/")) channelDrafts.delete(path);
    }
    invalidate("reset");
    const channelsByProject = { ...selection.channels };
    if (!deleted.channel_id || channelsByProject[deleted.project_id] === deleted.channel_id) delete channelsByProject[deleted.project_id];
    if (deleted.project_id === projectId && !deleted.channel_id) {
      const next = availableProjects?.find(item => item.id !== deleted.project_id && !item.archived_at)
        ?? availableProjects?.find(item => item.id !== deleted.project_id);
      navigate(next?.id, undefined, undefined, channelsByProject);
      return;
    }
    if (deleted.project_id === projectId && deleted.channel_id === channelId) {
      const next = availableChannels?.find(item => item.id !== deleted.channel_id && !item.archived_at)
        ?? availableChannels?.find(item => item.id !== deleted.channel_id);
      navigate(projectId, next?.id, undefined, channelsByProject);
      return;
    }
    const next = { ...selection, channels: channelsByProject };
    writeLocal(selectionKey, next);
    setSelection(next);
  }

  function returnToWorkspace() {
    if (page) {
      setPage(undefined);
      return;
    }
    setPane("chat");
    closeContext();
    setJump(undefined);
    setMention(undefined);
  }

  function openInbox(focused?: Pick<Decision, "id" | "version">) {
    const tab = focused || pendingWrites || unresolved?.length || !summary.unread ? "pending" : "unread";
    const params = panelParams(linkedPanel, projectId, channelId, directId);
    params.set("inbox", tab);
    pushView(params, 1);
    setInbox({ tab, focused, prior: document.activeElement });
  }

  function changeInboxTab(tab: InboxTab) {
    if (!inbox || tab === inbox.tab) return;
    const params = panelParams(linkedPanel, projectId, channelId, directId);
    params.set("inbox", tab);
    const work = viewParams().get("work");
    if (work) params.set("work", work);
    if (history.state?.awDepth) pushView(params, history.state.awDepth + 1);
    else history.replaceState(history.state, "", viewLink(params));
    setInbox({ ...inbox, tab });
  }

  function closeInbox() {
    if (history.state?.awDepth) history.go(-history.state.awDepth);
    else {
      const params = viewParams();
      params.delete("inbox");
      params.delete("work");
      history.replaceState({ awIndex: viewIndex() }, "", viewLink(params));
      setInbox(undefined);
    }
  }

  function jumpFromInbox(target: (Scope & { subarea_id?: string }) | { directId: string }, message: string, decision?: Pick<Decision, "id" | "version">) {
    if (!inbox || !("directId" in target) && !target.channel_id) return;
    const depth = history.state?.awDepth ?? 0;
    if (depth > 1) {
      afterHistoryStep.current = () => jumpFromInbox(target, message, decision);
      history.go(1 - depth);
      return;
    }
    if (!depth) {
      const params = viewParams();
      history.replaceState(history.state, "", viewLink(workspaceParams()));
      pushView(params, 1);
    }
    history.replaceState({ awIndex: viewIndex() }, "", viewLink(new URLSearchParams()));
    restored.current = true;
    setOrigins([...origins, { selection, pane, panel, page, path: directId ? location : path, focusedMember, prior: inbox.prior, restorePosition: captureReadingPosition(location) }]);
    setInbox(undefined);
    if ("directId" in target) return openDirect(target.directId, message);
    navigate(target.project_id, target.channel_id, message, selection.channels, target.subarea_id);
    if (decision) {
      setFocusedDecision(decision);
      setPanel("decisions");
    }
  }

  function returnFromInbox() {
    const origin = origins.at(-1);
    if (!origin) return;
    origin.restorePosition();
    setSelection(origin.selection);
    writeLocal(selectionKey, origin.selection);
    setPane(origin.pane);
    setPage(origin.page);
    setPanel(origin.panel === "member" && origin.focusedMember?.path !== origin.path ? undefined : origin.panel);
    setFocusedMember(origin.panel === "member" ? origin.focusedMember : undefined);
    setJump(undefined);
    returnFocus.current = { path: origin.path, composer: !!origin.prior?.matches(".composer-line textarea") };
    setRestoredChat(++ticket.current);
    setOrigins(origins.slice(0, -1));
  }

  const linkedPanel = panel === "member" ? "members" : panel === "direct" ? undefined : panel;
  function workspaceParams() {
    if (bot) {
      if (botLink.current) return botLink.current.params;
      const params = new URLSearchParams({ page: "bots", bot: "id" in bot ? bot.id : bot.kind });
      if (directId) params.set("direct", directId);
      if (bot.kind === "documents") params.set("doc", bot.memory ? "memory" : "user");
      if (bot.kind === "log") params.set("log", "1");
      return params;
    }
    return !linkedPanel && jump?.source ? messageParams(jump.source) : panelParams(linkedPanel, projectId, channelId, directId);
  }
  const source = !page && !linkedPanel ? jump?.source : undefined;
  const route = page ? "page=" + page : bot ? "bot=" + botVisit : linkedPanel ? "panel=" + linkedPanel :
    source ? messageParams(source).toString() : directId ? "direct=" + directId : "";
  const lastRoute = useRef(route);
  useLayoutEffect(() => {
    const changed = lastRoute.current !== route;
    lastRoute.current = route;
    if (inbox) return;
    if (page && bot && readView().page === "bots") botLink.current = { params: viewParams(), index: viewIndex() };
    const params = page ? panelParams(undefined, projectId, channelId, directId) : workspaceParams();
    if (page) params.set("page", page);
    if (restored.current) {
      restored.current = false;
      if (!page && !bot && !readView().inbox) history.replaceState(history.state, "", viewLink(params));
    } else if (changed) {
      pushView(params);
    } else if (linkedPanel && !page && !bot && channelId && readView().panel === linkedPanel) {
      const url = viewLink(params);
      if (url !== window.location.pathname + window.location.search + window.location.hash) history.replaceState(history.state, "", url);
    }
  }, [route, inbox, linkedPanel, page, projectId, channelId, directId, source, catalogVisit]);

  const onHistory = useRef<(() => void) | undefined>(undefined);
  const position = useRef({ index: viewIndex(), depth: history.state?.awDepth ?? 0 });
  useLayoutEffect(() => {
    if (history.state?.awIndex != null) position.current = { index: viewIndex(), depth: history.state.awDepth ?? 0 };
    const { index, depth } = position.current;
    function back() {
      if (history.state?.awIndex == null) {
        const awDepth = readView().inbox ? depth + 1 : 0;
        history.replaceState({ ...history.state, awIndex: index + 1, awDepth }, "");
      }
      if (afterHistoryStep.current) {
        const jump = afterHistoryStep.current;
        afterHistoryStep.current = undefined;
        jump();
        return;
      }
      if (workspaceEditorExit.current) {
        const delta = viewIndex() - index || -1;
        const leave = () => {
          afterHistoryStep.current = applyHistory;
          history.go(delta);
        };
        afterHistoryStep.current = () => workspaceEditorExit.current ? workspaceEditorExit.current(leave) : leave();
        history.go(-delta);
        return;
      }
      applyHistory();
    }
    function applyHistory() {
      normalizeView();
      const view = readView();
      const tab = view.inbox;
      if (tab) {
        setInbox(current => ({ prior: current?.prior ?? document.activeElement, tab }));
        return;
      }
      if (inbox) {
        setInbox(undefined);
        if (!page && !view.page && view.direct === directId && view.panel === linkedPanel && !view.source && !view.scope) return;
      }
      if (!inbox && origins.length && !page && !bot) {
        restored.current = true;
        returnFromInbox();
        return;
      }
      const params = viewParams();
      const sameCatalog = page === "profiles" && page === view.page && index !== viewIndex();
      const settings = view.page && view.page !== "bots" ? view.page : undefined;
      const returning = page && !settings && workspaceParams().toString() === params.toString();
      if (!bot && !sameCatalog && page === view.page && directId === view.direct &&
          (page || linkedPanel === view.panel && !view.scope && !view.source && !jump?.source)) return;
      const next = selectScope({ ...(history.state?.awSelection ?? selection), directId: view.direct }, view);
      function apply() {
        if (sameCatalog) revisitCatalog();
        restored.current = true;
        setPage(settings);
        setFocusedRun(undefined);
        if (returning || settings && view.direct === directId) return;
        const target = view.page === "bots" ? botTarget(params) : undefined;
        setBot(target);
        if (view.page === "bots") {
          botLink.current = { params, index: viewIndex() };
          visitBot();
          setPane(target ? "chat" : "list");
          if (view.direct === directId) return;
        }
        setSelection(next);
        writeLocal(selectionKey, next);
        setPanel(view.panel);
        setPane("chat");
        setFocusedMember(undefined);
        setFocusedTask(undefined);
        setFocusedDecision(undefined);
        setJump(view.source && sourceTarget(view.source, ++ticket.current));
        setMention(undefined);
        setTaskReference(undefined);
      }
      const targetIndex = viewIndex();
      const covered = page && !settings && !returning && bot && botLink.current?.index !== targetIndex ? botLink.current : undefined;
      function leave() {
        afterHistoryStep.current = apply;
        history.go(targetIndex - viewIndex() || -1);
      }
      function returnToEditor() {
        if (!covered) return leave();
        afterHistoryStep.current = () => {
          restored.current = true;
          setPage(undefined);
          checkBotExit(leave);
        };
        history.go(covered.index - viewIndex());
      }
      if (!page) {
        if (settings || !botExit.current) return apply();
        afterHistoryStep.current = () => checkBotExit(leave);
      } else if (exit.current) {
        afterHistoryStep.current = () => exit.current ? exit.current(returnToEditor) : returnToEditor();
      } else if (covered) return returnToEditor();
      else return apply();
      history.go(index - targetIndex || 1);
    }
    onHistory.current = back;
  });

  useLayoutEffect(() => {
    const navigate = () => onHistory.current?.();
    window.addEventListener("popstate", navigate);
    return () => window.removeEventListener("popstate", navigate);
  }, []);

  useEffect(() => {
    if (returnFocus.current?.path !== (directId ? location : path)) return;
    const composer = returnFocus.current.composer;
    returnFocus.current = null;
    const selector = composer ? ".composer-line textarea" : '[data-route="inbox"]';
    document.querySelector<HTMLElement>(selector)?.focus({ preventScroll: true });
  }, [path, directId, location, restoredChat]);

  function reopenDecision(decision: Decision) {
    if (!decision.channel_id) return;
    if (decision.status === "answered") {
      navigate(decision.project_id, decision.channel_id, decision.answer_message_id ?? decision.source_message_id, selection.channels, decision.subarea_id);
      return;
    }
    navigate(decision.project_id, decision.channel_id, decision.source_message_id, selection.channels, decision.subarea_id);
    setFocusedDecision({ id: decision.id, version: decision.version });
    setPanel("decisions");
  }

  function locateQuestion(decision: Decision) {
    if (!decision.channel_id) return;
    if (channelPath(decision) === path && !mobile && (decision.subarea_id === primarySubareaId ||
        showSplitSubarea && decision.subarea_id === subareaId)) {
      setJump({ path, subareaId: decision.subarea_id, id: decision.source_message_id, ticket: ++ticket.current });
    } else {
      navigate(decision.project_id, decision.channel_id, decision.source_message_id, selection.channels, decision.subarea_id);
    }
  }

  function openTask(id: string) {
    setMembersPath(undefined);
    if (panel !== "tasks" || detailArea !== id) setFocusedTask({ id, ticket: ++ticket.current });
    setFocusedMember(undefined);
    setPanel("tasks");
  }

  function openChangeFile(run: RunChanges, file: FileChange) {
    setFocusedChange({ path, run, file, ticket: ++ticket.current });
    setFocusedTask(undefined);
    setFocusedMember(undefined);
    setFocusedDecision(undefined);
    setPanel("changes");
    setPane("chat");
  }

  function mentionMember(id: string) {
    setMembersPath(undefined);
    setMention({ path, subareaId: primarySubareaId, id, ticket: ++ticket.current });
    setFocusedMember(undefined);
    setPanel(undefined);
  }

  function refreshDecisions(receipt?: Decision, issue = "") {
    setAnswerIssue(issue);
    invalidate("decision");
    if (receipt?.relay === "direct_chat" || issue) refreshDirect();
    if (receipt?.relay !== "direct_chat") invalidate("message");
  }

  function refreshQuestions() {
    invalidate("decision");
    refreshDirect();
  }

  function channelJump(id: string) {
    setPanel(undefined);
    setFocusedMember(undefined);
    setJump({ path, subareaId: primarySubareaId, id, ticket: ++ticket.current });
  }

  function closeContext() {
    setPanel(undefined);
    setFocusedMember(undefined);
  }

  function sendResult(result: MessageResult) {
    invalidate("message");
    if (result.decision) invalidate("decision");
  }

  function onRecovered(write: Write, result: unknown) {
    if (write.method === "POST" && write.path.endsWith("/project-experiences") && result) {
      experienceDrafts.clear((result as ProjectExperience).project_id, write.body as ExperienceInput);
    }
    if (write.method === "POST" && write.path === api + "/skills" && result) skillDrafts.clear(write.body as SkillInput);
    if (write.method === "POST" && /\/(delegations|handbacks)$/.test(write.path) && result) {
      taskDrafts.clearCollaboration(write.path, write.body);
    }
    if (write.method === "POST" && write.path.endsWith("/work-inputs") && result) taskDrafts.clearInput(write.path, write.body);
    if (write.path.endsWith("/answer") && result) {
      const receipt = result as Decision;
      if (receipt.relay === "direct_chat") {
        const key = answerDraftKey(receipt);
        removeLocal(key);
        window.dispatchEvent(new CustomEvent(key, { detail: receipt }));
      } else clearSentAnswer(write.path, write.body as AnswerInput);
    }
    if (write.path.endsWith("/messages") && result) clearSentDraft(write.path, write.body);
    if (write.method === "POST" && write.path.endsWith("/subareas") && result) {
      if (!taskDrafts.clear(write.path, write.body)) clearSentSubarea(write.path, write.body);
    }
    if (write.method === "DELETE" && /^\/api\/v1\/projects\/[^/]+(?:\/channels\/[^/]+)?$/.test(write.path) && result) {
      scopeDeleted((result as ScopeDeleteReceipt).scope);
      return;
    }
    invalidate("reset");
  }

  const globalItems = settingsNavigation();

  const workspaceSection = page && page in globalOperations ? globalOperations[page as keyof typeof globalOperations] : undefined;
  const operationScope = scopedPage === "changes" ? { project_id: projectId } : scope;
  const sessionRevision = scopedPage === "sessions" ? projectRevision + channelRevision + Number(status === "live") : 0;
  const total = scopeArchived || decisions.error ? 0 : channelItems.length;
  const pending = total ? channelDecisions.length : 0;
  const pendingLabel = total ? t("{0} 项可答", pending) : undefined;
  const unconfirmed = total - pending;
  const decisionSummary = decisions.error ? t("待答问题读取失败") :
    unconfirmed ? t("共 {0} 项 可答 {1} 待确认 {2}", total, pending, unconfirmed) : pendingLabel;
  const [countVisible, setCountVisible] = useState(false);
  const observeCount = useCallback((element: HTMLSpanElement | null) => {
    if (!element || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) => {
      setCountVisible(entry.isIntersecting && entry.intersectionRatio >= 0.99 && entry.boundingClientRect.width > 0);
    }, { threshold: [0, 0.99] });
    observer.observe(element);
    return () => { observer.disconnect(); setCountVisible(false); };
  }, []);
  const sidebarPanel = rosterPanel ? "members" : scopedPage;
  const sidebarOpen = !!sidebarPanel;
  const avatarAnchor = useRef<HTMLSpanElement>(null);
  const restoreNavigation = useRef<"tabs" | "library" | undefined>(undefined);
  function showSidebar(next: SidebarPanel, focus?: "tabs" | "library") {
    restoreNavigation.current = focus;
    setMembersPath(undefined);
    setDrawerOpen(false);
    setFocusedTask(undefined);
    setFocusedDecision(undefined);
    if (next !== "changes") setFocusedChange(undefined);
    setPanel(next);
    setPane("chat");
  }
  useLayoutEffect(() => {
    const target = restoreNavigation.current;
    if (!target) return;
    restoreNavigation.current = undefined;
    document.querySelector<HTMLButtonElement>(`#channel-context .channel-${target} > button[aria-pressed="true"]`)?.focus({ preventScroll: true });
  }, [sidebarPage]);
  const roster = {
    path, channel, botRevision: revision("bot"), members: members.data ?? emptyMembers, error: members.error,
    loading: !members.data && !members.error, onRetry: () => invalidate("member"), profiles: profiles.data ?? [],
    catalog: { loading: profiles.revision !== revision("agent_profile"), error: profiles.error, retry: () => invalidate("agent_profile") },
    providers: providers.data ?? [], onMention: mentionMember, onMutation: () => { invalidate("member"); invalidate("decision"); },
  };
  const navigation = sidebarPanel && channel && <ChannelProfile panel={sidebarPanel} people={roster.members} anchor={avatarAnchor}
    pending={sidebarPage !== "tasks" || !countVisible || unconfirmed ? pending : 0} pendingLabel={pendingLabel}
    drafts={channelDrafts} channel={channel} path={path} parentArchived={!!project?.archived_at} onSelect={showSidebar}
    memberRevision={revision("member", scope) + revision("policy", scope)}
    onManage={() => manageChannel.current?.(channel)} onMutation={() => invalidate("channel")} onOpenMembers={openMembers} />;
  const decisionGroup = scopeArchived ? null : decisions.error ? <p role="alert">{t("待答问题读取失败：{0}", decisions.error)}</p> : channelItems.length ? <>
    <div className="channel-todos">
      <Button type="button" variant="ghost" size="xs" className="channel-todos-toggle" aria-label={t("待答问题")}
        aria-description={decisionSummary} aria-expanded={panel === "decisions"} onClick={() => {
          setFocusedDecision(undefined);
          setPanel(panel === "decisions" ? "tasks" : "decisions");
        }}>
        <Icon name="down" size={14} />
        <span className="channel-todos-title">{t("待答问题")}</span>
        <span className="channel-todos-count" ref={observeCount}>{decisionSummary}</span>
      </Button>
    </div>
    {panel === "decisions" && <div className="channel-questions">
      {channelItems.map(decision => <DecisionCard key={`${decision.id}:${decision.version}`} decision={decision} members={members.data} collapsed
        areaName={decision.subarea_id ? taskById.get(decision.subarea_id)?.title ?? summary.byPath.get(streamKey(path, decision.subarea_id))?.subarea_name : undefined}
        task={decision.task_id ? taskById.get(decision.task_id) : undefined}
        focused={focusedDecision?.id === decision.id && focusedDecision.version === decision.version} onAnswer={refreshDecisions} />)}
    </div>}
  </> : null;
  function acceptSuggestion() {
    invalidate("task");
    invalidate("message");
  }

  function locateSuggestion({ project_id, channel_id, task_id, message_id }: InspectionDestination) {
    setSuggestions(undefined);
    leaveBot(() => {
      navigate(project_id, channel_id, message_id, selection.channels, message_id ? task_id : undefined);
      if (task_id && !message_id) {
        setFocusedTask({ id: task_id, ticket: ++ticket.current });
        setPanel("tasks");
      }
    });
  }

  const onMessageJump: PanelContext["onMessageJump"] = origin => "direct_chat_id" in origin ? openDirect(origin.direct_chat_id, origin.message_id) :
    navigate(origin.project_id, origin.channel_id, origin.message_id, selection.channels, origin.subarea_id);
  function showUsage(filter: { account: string } | { member: string; rank: "agent" }) {
    pushView(new URLSearchParams({ page: "usage", ...filter }));
    restored.current = true;
    setPage("usage");
  }

  const workspacePanel = workspaceSection ? <Operations section={workspaceSection} members={emptyMembers}
    onAccountUsage={account => showUsage({ account })}
    usageConnecting={workspaceSection === "usage" && initial.page === "usage" && status === "connecting" && typeof EventSource !== "undefined"}
    skillDrafts={skillDrafts} revision={operationEvents[workspaceSection].reduce((total, type) => total + revision(type), 0)}
    request={request} onMessageJump={origin => leaveBot(() => onMessageJump(origin))} /> : null;
  const entryTicket = scopedPage === "tasks" ? focusedTask?.ticket : scopedPage === "experiences" ? experiencePage?.ticket : "";
  const taskProject = directId ? undefined : project && { ...project, revision: projectRevision, defaultMemberID: channel?.default_chat_member_id };
  const operationPanel = scopedPage ? <Operations key={`${scopedPage}:${path}:${entryTicket}`} section={scopedPage}
    experiencePage={experiencePage} onShare={shares.record}
    navigation={navigation} decisionGroup={scopedPage === "tasks" ? decisionGroup : undefined}
    receiptGroup={scopedPage === "tasks" && scope?.channel_id && hasReceipts ? <ChannelReceipts key={path} scope={scope}
      members={members.data} revision={receiptRevision} onOrigin={reopenDecision} onOriginal={locateQuestion} onAnswer={refreshDecisions} /> : null}
    focusedDecision={panel === "decisions" ? focusedDecision?.id : undefined}
    scope={scope}
    projectName={project?.name}
    archivedScope={scopeArchived ? project?.archived_at ? "project" : "channel" : undefined}
    members={members.data ?? emptyMembers}
    onTaskVisible={scopedPage === "tasks" ? setDetailArea : undefined}
    focusedTask={scopedPage === "tasks" ? focusedTask?.id : undefined}
    focusedChange={scopedPage === "changes" && focusedChange?.path === path ? focusedChange : undefined}
    onClearFocusedChange={scopedPage === "changes" ? () => setFocusedChange(undefined) : undefined}
    taskDecisions={scopedPage === "tasks" && !scopeArchived ? [
      ...(decisions.error ? [] : channelItems), ...(answers ?? []),
    ] : undefined}
    sessionTasks={scopedPage === "sessions" ? taskById : undefined}
    changesAccessRevision={projectRevision + channelRevision}
    messageRevision={scopedPage === "tasks" ? revision("message", scope) : undefined}
    taskDrafts={taskDrafts} skillDrafts={skillDrafts} experienceDrafts={experienceDrafts}
    taskChannelName={channel?.name} taskProject={taskProject} loadingMembers={!members.data && !members.error}
    taskDraftTarget={primarySubareaId ? activeTask?.title ?? t("当前子区") : channel?.name}
    decisionSummary={decisionSummary} readOnly={scopeArchived}
    onDiscussTask={path && scopedPage === "tasks" && !scopeArchived ? task => {
      setTaskReference({ path, task, ticket: ++ticket.current });
      setPanel(undefined);
      setPane("chat");
    } : undefined}
    onDecisionChange={refreshDecisions}
    revision={operationEvents[scopedPage].reduce((total, type) => total + revision(type, type === "agent_profile" || type === "provider" || type === "skill" ? undefined : operationScope), sessionRevision)}
    request={request} closeLabel={mobile ? t("返回聊天") : t("关闭详情")}
    onClose={closeContext}
    onMessageJump={onMessageJump} /> : null;

  const answerNotice = answerIssue && <AlertBanner size="sm" variant="danger" className="ws-answer-issue"
    title={<span className="ws-answer-message">{answerIssue}</span>}
    dismissible dismissLabel={t("关闭答复提示")} onOpenChange={() => setAnswerIssue("")} />;
  const subareas: SubareaContext = {
    channelName: channel?.name, taskProject,
    path, tasks: tasks.data, error: tasks.error, current: subareaId, members: members.data ?? emptyMembers,
    readOnly: scopeArchived, unread: summary.byPath,
    questions: decisions.error || scopeArchived ? [] : channelItems, receipts: answers ?? [], waiting,
    questionError: scopeArchived ? undefined : decisions.error,
    view: subareaView, onViewChange: setSubareaView,
    executorSwitch: activeTask && !scopeArchived && !page && <ExecutorSwitch task={activeTask} targets={runTargets}
      activity={activity} providerRevision={providerRevision} unavailable={!!tasks.error || !!members.error ||
        !members.data?.some(member => member.id === activeTask.assignee_member_id && member.status === "active")} />,
    onAnswer: refreshDecisions, onOpen: openSubarea, onDetails: openTask, onRefresh: () => { invalidate("task"); invalidate("message"); },
  };
  const botPanel = direct && panel === "direct";
  const contextId = botPanel ? "direct" : path ? sidebarPage : undefined;
  const workRevision = conversationRevision + revision("turn") + revision("delivery") + revision("task");
  const scheduleTargets = {
    projects: !projects.error && projects.revision === projectRevision ? availableProjects : undefined,
    projectError: projects.error, chats: directReady ? chats : undefined, chatError: directList.error,
    refresh: () => { refreshDirect(); invalidate("project"); },
  };
  const layoutSignal = `${layout}:${sidebarCollapsed}:${contextId ?? ""}:${showSplitSubarea ? "subarea" : ""}`;
  const directNavigation: DirectList = {
    groupRevision: revision("channel"),
    openGroup: (project, channel) => {
      invalidate("project");
      invalidate("channel");
      navigate(project, channel);
    },
    chats, current: directId, error: directList.error, botRevision: revision("bot"), refresh: refreshDirect,
    projects: scheduleTargets.projects,
    projectRevision, providerRevision, refreshProjects: () => invalidate("project"),
    open: openDirect, manageBots: () => openBot({ kind: "new" }),
  };
  const renderChat = (areaId: string | undefined, primary: boolean, composerOnly = false) => {
    const areaLocation = streamKey(path, areaId);
    const areaDecisions = composerOnly ? decisionsFor(areaId) : primary ? primaryDecisionsByMessage : splitDecisionsByMessage;
    const visible = !inbox && !page && !bot && (!mobile || (pane === "chat" && !panel));
    const boundChat = direct && status === "live" && directReady && !isClient && !workspace.error &&
      workspace.revision === workspaceRevision && workspace.data?.id && !workspace.data.team_host_id &&
      conversations.revision === conversationRevision && !conversations.error && !conversations.data?.team_host_id ? direct.id : undefined;
    const botLinks = { bots: conversations.data?.bots, boundChat, onOpen: (id: string) => openBot({ kind: "edit", id }) };
    return direct ? <Chat botLinks={botLinks} key={`${location}:${restoredChat}`} path={location} direct={direct} directCheck={directCheck} onDirectChange={refreshDirect}
      branchList={directNavigation}
      positions={composerPositions} members={emptyMembers} visible={visible} layoutSignal={layoutSignal}
      messageRevision={directMessageRevision} browserSharing={browserSharing} resetRevision={changes.reset} activityFresh={status === "live"}
      decisionsByMessage={directQuestions.pending} answersByMessage={directQuestions.history} onAnswer={refreshDecisions}
      questionError={directHistory.error || directList.error || decisions.error}
      questionChecking={!directReady || !decisionsReady || directHistory.revision !== directQuestionRevision}
      onRefreshQuestions={refreshQuestions} checkin={checkins.card}
      relayAccess={!isClient && workspace.data && !workspace.error && !workspace.data.team_host_id &&
        conversations.data && !conversations.error && !conversations.data.team_host_id ? {
          workspace: workspace.data.id, bots: conversations.data.bots,
          revision: [workspace.revision, revision("bot"), revision("policy"), projectRevision, providerRevision, changes.reset].join(":"),
        } : undefined}
      jump={jump?.path === location ? jump : undefined}
      uploads={chatUploads.uploads.filter(entry => entry.path === location)} onUpload={files => chatUploads.add(location, files)}
      onRetryUpload={entry => void chatUploads.retry(entry)} onRemoveUpload={chatUploads.remove}
      onOpenTask={openTask} onDecision={reopenDecision} onSent={refreshDirect} /> :
      <Chat botLinks={botLinks} key={`${areaLocation}:${restoredChat}`} path={path} subareaId={areaId} onLocate={locateMessage}
      branchList={directNavigation}
      onDeadLetters={(trigger, messageId) => setDeadLetters({ path, trigger, messageId })}
      experienceShares={!areaId && !scopeArchived ? shares.items : undefined}
      onOpenExperience={({ id, keyword, before }) => {
        setExperienceEntry({ id, keyword, before, path, ticket: ++ticket.current });
        setPane("chat");
        setPanel("experiences");
      }}
      composerOnly={composerOnly} positions={composerPositions}
      composerHost={primary && areaId && detailArea === areaId && scopedPage === "tasks" ? detailFooter : null}
      renderSubarea={areaId ? undefined : id => {
        const task = taskById.get(id);
        return task && <SubareaEntry task={task} context={subareas} />;
      }}
      channelName={areaId ? taskById.get(areaId)?.title : channel?.name} botGroup={!areaId && channel?.bot_group} readOnly={scopeArchived} members={members.data ?? emptyMembers}
      changes={scope && !scopeArchived ? { ...scope, scopeRevision: projectRevision + channelRevision } : undefined}
      receiptRevision={revision("task", scope) + revision("decision", scope) + revision("turn", scope)}
      policyRevision={revision("policy", scope)}
      messageRevision={revision("message", scope) + revision("delivery", scope) + revision("turn", scope)} resetRevision={changes.reset}
      inbox={summary.byPath.get(areaLocation)} onRead={markRead}
      visible={composerOnly ? false : primary ? visible : !page && !bot && !inbox && showSplitSubarea}
      layoutSignal={layoutSignal}
      jump={!composerOnly && jump?.path === path && jump.subareaId === areaId ? jump : undefined}
      mention={!composerOnly && mention?.path === path && mention.subareaId === areaId ? mention : undefined}
      taskReference={primary && taskReference?.path === path ? taskReference : undefined}
      onTaskReferenced={primary ? ticket => setTaskReference(current => current?.ticket === ticket ? undefined : current) : undefined}
      onOpenTask={openTask} onOpenSubarea={openSubarea} onOpenChangeFile={openChangeFile} tasksById={taskById}
      uploads={chatUploads.uploads.filter(entry => entry.path === path && entry.subareaId === areaId)}
      onUpload={files => chatUploads.add(path, files, areaId)}
      onRetryUpload={entry => void chatUploads.retry(entry)} onRemoveUpload={chatUploads.remove}
      runTargets={runTargets} activity={areaId === subareaId ? activity : undefined}
      activityFresh={areaId === subareaId ? activityFresh : false}
      administratorId={channel?.default_chat_member_id}
      answersByMessage={answersByMessage} onAnswerHistory={setAnswerChannel} onSubareaHistory={setSubareaChannel}
      decisionsByMessage={decisions.data && !decisions.error ? areaDecisions : undefined}
      onAnswer={refreshDecisions} onDecision={reopenDecision} onSent={sendResult} />;
  };
  const treeAlerts = (workspace.error || treeFailed) && <div className="tree-alerts">
    {([["workspace", t("工作区名称"), workspace.error], ["project", t("项目"), projects.error], ["channel", t("频道"), channels.error]] as const)
      .map(([type, label, error]) => error && <AlertBanner key={type} size="sm" variant="danger"
        title={t("{0}读取失败：{1}", label, error)} action={{ label: t("重新读取{0}", label), onClick: () => invalidate(type) }} />)}
  </div>;
  const missingSource = source && !directId && !path && (treeFailed || projects.revision === projectRevision && !project ||
    channels.revision === channelRevision && !channel);
  const previous = origins.at(-1);
  const inboxBack = previous && <Button type="button" variant="link" className="notification-button inbox-back" onClick={() => history.back()}>
    <Icon name="back" size={16} />{previous.selection.directId ? t("返回原私聊") : previous.path ? t("返回原频道") : t("返回项目列表")}
  </Button>;
  const quickCreate = <QuickChannel projects={availableProjects} conversations={conversations.data} removedScopes={removedScopes}
    updating={projects.revision !== projectRevision || !("revision" in conversations) || conversations.revision !== conversationRevision}
    error={projects.error || conversations.error} onRefresh={() => invalidate("project")}
    onCreated={next => {
      invalidate("project");
      invalidate("channel");
      navigate(next.project_id, next.id);
    }} />;
  const notifications = <>
    {treeVisible && inboxBack}
    <div className="ws-inbox-row">
      <InboxTrigger count={pendingCount} summary={summary} open={!!inbox} onOpen={() => leaveBot(() => openInbox())}
        unreadError={unread.error} />
    </div>
    <Button variant="link" className="notification-button" data-route="schedules" aria-controls="workspace-page"
      onClick={() => { setFocusedRun(undefined); setPage("schedules"); }}>
      <Icon name="schedules" size={15} />{t("自动化")}
    </Button>
    {checkins.notice}
  </>;
  const expandSidebar = !treeVisible && <Button ref={sidebarToggle} variant="icon" className="sidebar-toggle" aria-label={t("展开侧栏")} data-tip={t("展开")}
    aria-expanded={false} aria-controls="project-list" onClick={toggleSidebar}><Icon name="panelLeftOpen" size={16} /></Button>;
  const [hasExecutions, setHasExecutions] = useState(false);
  const workLink = inbox && readView().work;
  const shell = <AppShell settingsExit={exit} pane={pane} navigation={globalItems} layout={layout} pageId={page === "profiles" ? undefined : page} contextId={contextId}
    projectsVisible={treeVisible} onDismissDrawer={toggleSidebar}
    alerts={treeAlerts}
    chatLabel={directId ? t("私聊") : undefined}
    onUseChat={!mobile && location && pane === "list" ? () => setPane("chat") : undefined}
    onCloseSubarea={() => openSubarea(undefined)}
    status={status}
    contextLabel={scopedPage ? t(channelOperations[scopedPage]) : undefined}
    onNavigate={id => { setFocusedRun(undefined); setPage(id as GlobalPage); }} onChat={returnToWorkspace}
    projects={<ProjectTree onCollapse={toggleSidebar} manageChannel={manageChannel} inbox={summary} decisions={actionable} hasTaskDraft={path => hasTaskContent(taskDrafts.items.get(path + "/subareas"))}
      direct={directNavigation} quickCreate={quickCreate}
      botVisit={botVisit} onBotTarget={openBot} leaveBot={leaveBot}
      notifications={notifications} onOpenMembers={path ? openMembers : undefined} workspace={workspaceName} projects={availableProjects}
      conversations={conversations.data} conversationError={conversations.error} removedScopes={removedScopes}
      currentSubarea={subareaId ? {
        title: activeTask?.title ?? summary.byPath.get(location)?.subarea_name ?? t("子区"),
        onSelect: () => openSubarea(subareaId),
      } : undefined}
      projectId={projectId} channelId={channelId} error={treeFailed} alerts={treeVisible && treeAlerts}
      onProject={id => navigate(id)} onChannel={(project, channel) => navigate(project, channel)} onMutation={invalidate} onDeleted={scopeDeleted} />}
    botHome={bot && <SettingsExit.Provider value={botExit}>
      {expandSidebar}
      <Bots key={botVisit} target={bot} close={closeBot} onTemplatesChanged={() => invalidate("agent_profile")} providers={providers.data ?? []}
        revision={revision("bot")} templateRevision={revision("agent_profile")}
        workRevision={workRevision}
        onMessageJump={origin => leaveBot(() => onMessageJump(origin))}
        onMutation={chatId => {
          invalidate("bot");
          invalidate("member");
          if (!chatId) return closeBot();
          botTrigger.current = null;
          openDirect(chatId);
        }} />
    </SettingsExit.Provider>}
    page={page === "schedules" ? <Schedules entry={scheduleEntry} onEntryHandled={() => setScheduleEntry(undefined)}
      openSuggestions={trigger => setSuggestions({ trigger })}
      onAccepted={acceptSuggestion} onLocate={locateSuggestion}
      botRevision={revision("bot")} {...scheduleTargets}
      openSource={target => leaveBot(() => {
        if (target.direct_chat_id) refreshDirect();
        else { invalidate("channel"); invalidate("task"); }
        selectChat(sourceSelection(selection, target), "chat", sourceTarget(target, ++ticket.current));
      })}
      openMemory={item => openBot({ kind: "documents", id: item.id, memory: true })} /> :
      page === "general" ? <GeneralSettings browserSharing={browserSharing} botRevision={revision("bot")} /> :
      page === "devices" ? <RemoteAccess teamWorkspace={workspace.data ? !!workspace.data.team_host_id : null} /> : workspacePanel}
    notice={<>
      {page === "profiles" && <SettingsExit.Provider value={exit}>
        <ProfileDialog key={catalogVisit} onClose={returnToWorkspace} profiles={profiles.data} providers={providers.data ?? []} error={profiles.error}
          updating={profiles.revision !== revision("agent_profile")} onMutation={() => invalidate("agent_profile")} />
      </SettingsExit.Provider>}
      {!page && !treeVisible && inboxBack && <div className="ws-inbox-return">{inboxBack}</div>}
      {inbox ? <Inbox pendingActionsActive={pendingWrites || !!workLink || hasExecutions} pendingActions={<>
        {workLink && <MemberHistoryLink member={workLink} onReturn={closeInbox} onOpen={member => {
          setInbox(undefined);
          navigate(member.project_id, member.channel_id);
          setFocusedMember({ path: channelPath(member), member });
          setPanel("member");
        }} />}
        <Journal projectsUnavailable={!!projects.error || projects.revision !== projectRevision} onRefresh={updateJournal} onRetry={onRecovered}
          projects={!projects.error && projects.revision === projectRevision ? availableProjects : undefined}
          channels={availableChannels} directChats={directReady ? chats : undefined}
          decisions={decisionsReady ? decisions.data : undefined} tasks={tasks.data} members={members.data}
          onRefreshQuestions={() => { invalidate("project"); refreshQuestions(); }} questionRevision={decisionRevision + directRevision}
          inbox={unread.error ? undefined : unread.data} />
        <ExecutionInbox revision={workRevision} onActive={setHasExecutions} onSettled={() => { invalidate("turn"); invalidate("task"); invalidate("message"); }}
          attemptSubject={attempt => {
            const local = attempt.project_id === projectId && attempt.channel_id === channelId;
            return {
              project: availableProjects?.find(item => item.id === attempt.project_id)?.name,
              task: local && !tasks.error && attempt.task_id ? taskById.get(attempt.task_id)?.title : undefined,
              actor: local && !members.error ? members.data?.find(item => item.id === attempt.actor_id)?.name : undefined,
            };
          }}
        />
      </>} items={unresolved} count={pendingCount} waiting={waiting} error={decisions.error} revision={decisionRevision}
      receiptRevision={receiptRevision} messageRevision={inboxRevision} summary={summary} projects={availableProjects} loading={!unread.data} messageError={unread.error}
      focused={inbox.focused} activeTab={inbox.tab} onTab={changeInboxTab} onClose={closeInbox}
      onRead={() => { invalidate("inbox"); if (summary.direct.length) refreshDirect(); }} onJump={jumpFromInbox}
      onDirect={(id, message) => jumpFromInbox({ directId: id }, message)} directError={directList.error}
      directChecking={!directReady || !decisionsReady} onRefresh={refreshQuestions}
      onOrigin={item => jumpFromInbox(item, item.answer_message_id ?? item.source_message_id, item.status === "open" ? item : undefined)}
      onAnswer={refreshDecisions} feedback={answerNotice} /> : answerNotice || (reminder.items.length > 0 ? <section className="ws-decision-notice" aria-label={t("待决提醒")}>
      <div role="status">
        <Button type="button" variant="link" onMouseDown={event => event.preventDefault()}
          onClick={() => leaveBot(() => openInbox(reminder.items[0]))}>{t("查看 {0} 项新待决", reminder.items.length)}</Button>
      </div>
      <Button type="button" variant="icon" aria-label={t("关闭待决提醒")} aria-description={t("只收起本批提醒，事项仍可在收件箱处理")}
        onMouseDown={event => event.preventDefault()} onClick={reminder.dismiss}><Icon name="close" size={15} /></Button>
    </section> : null)}
    </>}
    header={<header className="im-chat-header" data-direct={!!directId || undefined}>
      {!bot && expandSidebar}
      {directId ? <DirectHeader chat={direct} /> : <div className="im-chat-summary">
        {channel ? <h2 className="channel-name"><span>{channel.name}</span></h2> : <h2>{project?.name ?? t("项目")}</h2>}
        {scopeArchived && <Badge size="sm">{t("已归档")}</Badge>}
      </div>}
      {direct && <Button type="button" className="direct-panel-toggle" variant="icon" hidden={botPanel}
        aria-label={t("Bot 侧栏")} data-tip={t("侧栏")} aria-expanded={botPanel} aria-controls="channel-context"
        onClick={() => { setPanel("direct"); setPane("chat"); }}><Icon name="panelRight" size={17} /></Button>}
      {showFullSubareaBar && <SubareaBar key={location} channelName={channel?.name} context={subareas} task={activeTask} onDetails={openTask} />}
      {path && <nav className="channel-nav" aria-label={t("频道工具")}>
        {!sidebarOpen && <SettingsExit.Provider value={workspaceEditorExit}>
          <ChannelMembers key={`${path}:members`} {...roster} anchor={avatarAnchor} open={membersOpen}
            onOpenChange={open => setMembersPath(open ? path : undefined)} />
        </SettingsExit.Provider>}
        <Button type="button" aria-controls="channel-context" aria-label={t("搜索历史")} data-tip={t("搜索")} aria-keyshortcuts="Control+f Meta+f"
          variant="icon" className="channel-search-trigger" aria-expanded={historyOpen}
          onClick={event => openSearch(event.currentTarget)}><Icon name="search" size={16} /></Button>
        <Button type="button" ref={deadLetterButton} variant="icon" aria-label={t("死信中心")} data-tip={t("死信")} aria-haspopup="dialog"
          onClick={event => setDeadLetters({ path, trigger: event.currentTarget })}><Icon name="deadLetters" size={16} /></Button>
        <Subareas key={path} context={subareas} onBrowse={() => { setSubareaChannel(path); invalidate("task"); }} />
        <Button type="button" variant="icon" hidden={sidebarOpen} className="channel-sidebar-toggle" aria-label={t("频道侧栏")} data-tip={t("侧栏")}
          aria-expanded={sidebarOpen} aria-controls="channel-context" aria-description={pendingLabel}
          onClick={() => showSidebar("tasks")}>
          <Icon name="panelRight" size={16} />
          {pending > 0 && <span className="channel-tab-count" aria-hidden="true">{t("可答 {0}", pending)}</span>}
        </Button>
      </nav>}
    </header>}
    chat={<>
      {direct?.branch && <BranchOrigin chat={direct} chats={chats} blocked={!!directCheck || !!page || !!inbox} onReturn={returnToSource} />}
      {missingSource ? <div className="channel-empty">
        <EmptyState compact align="center" variant="error" title={t("暂时无法打开原消息所在的频道。")}
          primaryAction={{ label: t("重新定位"), onClick: () => invalidate("reset") }} />
      </div> : path || direct ? renderChat(primarySubareaId, true) : directId ? <div className="channel-empty">
        {source && directReady ?
          <EmptyState compact align="center" variant="error" title={t("原消息所在的私聊已不可用。")}
            primaryAction={{ label: t("重新定位"), onClick: refreshDirect }} /> :
          directList.error ?
            <EmptyState compact align="center" variant="error" title={t("私聊读取失败，{0}", directList.error)}
              primaryAction={{ label: t("重新读取"), onClick: refreshDirect }} /> :
            <p role="status">{directList.revision !== directRevision ? t("正在读取私聊…") : t("此私聊已不可用，请选择其他会话。")}</p>}
      </div> : !treeFailed &&
        <div className="channel-empty">
          {(project ? channels.data : projects.data) ?
            <EmptyState compact align="center" title={project ? t("此项目暂无频道") : t("暂无项目")} /> :
            <p role="status">{project ? t("正在读取频道…") : t("正在读取项目…")}</p>}
        </div>}
    </>}
    subarea={showSplitSubarea && path && subareaId ? <aside id="subarea-split" className="im-subarea-split"
      aria-label={activeTask ? t("子区 {0}", activeTask.title) : t("当前子区")} tabIndex={-1}>
      <SubareaSplitHeader key={location} task={activeTask} context={subareas} onDetails={openTask} onClose={() => openSubarea(undefined)} />
      {renderChat(subareaId, false)}
    </aside> : undefined}
    context={botPanel ? <SettingsExit.Provider value={workspaceEditorExit}><BotPanel key={`${direct.id}:${direct.bot_id}`} chat={direct} mobile={mobile} workspace={workspace.data}
      checking={!directReady} error={directList.error || workspace.error} botRevision={revision("bot")}
      workRevision={workRevision} skillRevision={revision("skill")} chatRevision={directMessageRevision}
      scopeRevision={projectRevision + revision("channel") + revision("member")} libraryVisible={!page && !bot && !inbox && !directCheck}
      onMessageJump={onMessageJump} onClose={closeContext}
      choices={{ ...scheduleTargets, refresh: () => { scheduleTargets.refresh(); invalidate("workspace"); } }}
      onMemory={() => openBot({ kind: "documents", id: direct.bot_id, memory: true })}
      onPlan={id => { setScheduleEntry(id); setPage("schedules"); }} /></SettingsExit.Provider> : historyOpen ? <HistorySearch key={path} path={path} members={members.data} channelName={channel?.name}
      decisions={decisions.error || scopeArchived ? undefined : channelItems}
      revision={revision("message", scope)} sessions={historySessions} tasks={taskById}
      inputRef={historyInput}
      onClose={closeSearch} onJump={channelJump} onLocate={locateMessage} /> :
      scopedPage === "tasks" ? <div className="task-panel">
        {operationPanel}
        {detailArea && !(showSplitSubarea && detailArea === subareaId) && <div className="task-footer" ref={setDetailFooter} role="group" aria-label={t("子区讨论")}>
          {detailArea !== primarySubareaId && renderChat(detailArea, false, true)}
        </div>}
      </div> : scopedPage ? operationPanel : contextPanel && contextPanel !== "history" && path && (contextPanel !== "member" || activeMember) ? <>
      <header className="im-context-header">
        {rosterPanel ? navigation : contextPanel === "member" && activeMember ? <MemberWorkTitle member={activeMember} /> : <>
          <Icon name={contextPanel === "member" ? "journal" : contextPanel} />
          <h2>{t(contextPanels[contextPanel])}</h2>
        </>}
        <Button type="button" variant="icon" aria-label={mobile ? t("返回聊天") : t("关闭详情")}
          aria-description={activeMember && t("关闭成员工作记录")} onClick={closeContext}><Icon name="close" /></Button>
      </header>
      <div className="im-context-body" key={contextPanel === "member" && activeMember ? `${path}:member:${activeMember.id}` : `${path}:${panel}`}>
        {rosterPanel ? <SettingsExit.Provider value={workspaceEditorExit}><Members {...roster} /></SettingsExit.Provider> :
          panel === "member" && activeMember ? <MemberWorkPanel member={activeMember} onClose={closeContext} /> :
          null}
      </div>
    </> : undefined}
  />;
  return <AgentDirectory value={{
    loading: !("revision" in providers) || providers.revision !== providerRevision,
    error: providers.error, retry: () => invalidate("provider"),
  }}><ChangeProjects value={availableProjects}><MemberIdentities members={members.data ?? emptyMembers} direct={direct} chats={direct ? chats : undefined}>
    <MemberActivity runs={activity} fresh={activityFresh} offline={status === "offline"}
      decisions={decisions.error ? [] : channelDecisions}>
      <MemberWork value={{ revision: operationEvents.tasks.reduce((total, type) => total + revision(type, scope), 0), readOnly: scopeArchived,
        administratorId: channel?.default_chat_member_id,
        recipientTarget: primarySubareaId ? activeTask?.title || t("当前子区") : channel?.name || t("当前频道"),
        questionSource: decision => decision.subarea_id ? taskById.get(decision.subarea_id)?.title || t("子区") : channel?.name || t("频道"),
        decisionError: decisions.error, onMention: mentionMember, onQuestion: reopenDecision, onTask: openTask,
        onEdit: id => setEditingAgent({ path, id }),
        onDocuments: item => openBot({ kind: "documents", id: item.id }),
        onHistory: member => {
          setMembersPath(undefined);
          setFocusedMember({ path, member });
          setPanel("member");
          setPane("chat");
        },
        onUsage: member => showUsage({ member: member.id, rank: "agent" }),
        onRun: (member, id, target, task_id) => setFocusedRun({
          member: member.id, name: member.name || t("成员"), id, target,
          project_id: member.project_id, channel_id: member.channel_id, task_id,
        }) }}>
        <AnswerWorkspace locate={locateQuestion}>
          <ArtifactNavigation revision={revision}
            onJump={(item, to) => leaveBot(() => {
              if (to === "run") {
                setFocusedRun({
                  member: item.member_id, name: item.member_name || t("成员"), id: item.run_id, target: "timeline",
                  project_id: item.project_id, channel_id: item.channel_id, task_id: item.task_id,
                });
                return;
              }
              const message = to === "message" ? item.reply_message_id : to === "request" ? item.trigger_message_id : undefined;
              navigate(item.project_id, item.channel_id, message, selection.channels, to === "request" ? item.trigger_subarea_id : item.subarea_id);
              if (to === "task" && item.task_id) {
                setFocusedTask({ id: item.task_id, ticket: ++ticket.current });
                setPanel("tasks");
              }
            })}>
            <ChangeVisibility>
              <QuotaMonitor revision={revision("provider")}>{shell}</QuotaMonitor>
              {focusedRun && <WorkResult key={focusedRun.id} revision={workRevision}
                target={{ ...focusedRun, readOnly: treeFailed || scopeArchived ||
                  focusedRun.project_id !== projectId || focusedRun.channel_id !== channelId }}
                onClose={() => setFocusedRun(undefined)} onMessageJump={origin => leaveBot(() => onMessageJump(origin))} />}
              {path && !page && !inbox && !bot && <ChannelAvatarMotion key={path} docked={sidebarOpen} anchor={avatarAnchor} />}
            </ChangeVisibility>
          </ArtifactNavigation>
        </AnswerWorkspace>
        {checkins.dialog}
        {suggestions && <Suggestions {...suggestions} projects={availableProjects}
          projectError={projects.error} projectId={projectId || direct?.project_id}
          revision={projectRevision + revision("channel") + revision("member") + revision("bot")}
          onRefresh={() => invalidate("project")} onClose={() => setSuggestions(undefined)}
          onSchedule={grant => {
            setSuggestions(undefined);
            setScheduleEntry(grant);
          }}
          onAccepted={acceptSuggestion} onLocate={locateSuggestion} />}
        {deadLetters?.path === path && !page && !inbox && <DeadLetters key={path} {...deadLetters}
          channelName={channel?.name} members={members.data ?? emptyMembers} readOnly={scopeArchived}
          revision={revision("message", scope) + revision("delivery", scope) + revision("turn", scope)}
          fallback={deadLetterButton} onLocate={locateMessage} onClose={() => setDeadLetters(undefined)}
          onPlan={id => { setScheduleEntry(id); setPage("schedules"); }}
          onChange={() => invalidate("message")} />}
        {editMember && <MemberEditor key={editMember.id} initial={editMember} path={path} profiles={[]} botRevision={revision("bot")}
          providers={providers.data ?? []} onClose={() => setEditingAgent(undefined)}
          onMutation={() => { invalidate("member"); invalidate("decision"); }} />}
      </MemberWork>
    </MemberActivity>
  </MemberIdentities></ChangeProjects></AgentDirectory>;
}
