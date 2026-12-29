import { useCallback, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState, useSyncExternalStore } from "react";
import type { ComponentType, ReactNode } from "react";
import { api, channelPath, pendingWrites, projectPath, readLocal, removeLocal, request, streamKey, subscribeJournal, writeLocal } from "./api/client";
import type { Write } from "./api/client";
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
import { Input } from "./ui/Input";
import { moveButtonFocus } from "./ui/Tabs";
import { useIconTips } from "./ui/useIconTips";
import { QuotaMonitor } from "./features/accounts/QuotaMonitor";
import { ChangeVisibility } from "./features/changes/ChangeVisibility";
import { AppShell, journalHint } from "./shell/AppShell";
import { useChannelSpace } from "./shell/ChannelTools";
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
import { MemberEditor, Members, Profiles } from "./features/members/People";
import { SettingsExit } from "./shell/settingsExit";
import { Bots, type BotTarget } from "./features/members/Bots";
import { Schedules } from "./features/schedules/Schedules";
import { AgentDirectory } from "./features/members/ModelFields";
import OperationsPanel from "./features/operations";
import type { PanelContext } from "./features/operations/shared";
import { hasTaskContent, useTaskDrafts } from "./features/operations/task-draft";
import { createSkillDrafts } from "./features/operations/skill-draft";
import { createExperienceDrafts } from "./features/operations/experience-draft";
import { Journal } from "./features/workspace/Journal";
import { RemoteAccess } from "./features/workspace/RemoteAccess";
import { messageParams, objectId, pushView, readView, viewIndex, viewLink, viewParams } from "./viewLink";
import type { InboxTab } from "./features/inbox/inboxData";
import { QuickChannel } from "./features/workspace/QuickChannel";
import { ProjectTree } from "./features/workspace/ProjectTree";
import { BranchOrigin, DirectHeader, directTitles, type DirectList } from "./features/workspace/DirectChats";

const globalOperations = { usage: "工作区用量", runs: "Agent 运行日志", skills: "技能库", providers: "服务商", accounts: "账号与额度", reconcile: "核对执行结果" } as const;
const channelOperations = { tasks: "任务", sessions: "会话", changes: "项目变更", experiences: "项目经验", skills: "项目技能", terminal: "终端" } as const;
const contextPanels = { members: "成员", member: "成员历史", history: "搜索历史", decisions: "本频道待决" } as const;
const channelPanels = { ...contextPanels, ...channelOperations };
const sidebarPanels = ["tasks", "members", "sessions", "terminal", "changes", "experiences", "skills"] as const;
type SidebarPanel = typeof sidebarPanels[number];
type OperationsSection = keyof typeof globalOperations | keyof typeof channelOperations;
type OperationsProps = PanelContext & { navigation?: ReactNode; section: OperationsSection; onClose?: () => void; closeLabel?: string };
type ActivePanel = keyof typeof channelPanels;
type GlobalPage = "schedules" | "profiles" | "journal" | "remote" | keyof typeof globalOperations;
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
  return { kind: params.has("doc") ? "documents" : "edit", id };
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
const compactSearchLayout = "(width < 56rem)";

function layoutCapacity(threePanes: boolean) {
  if (window.matchMedia?.(singleLayout).matches) return "single";
  return window.matchMedia?.(threePanes ? threePaneLayout : splitLayout).matches ? "split" : "full";
}

function compactSearchCapacity() {
  return Boolean(window.matchMedia?.(compactSearchLayout).matches);
}

function subscribeLayout(onChange: () => void) {
  const media = [singleLayout, splitLayout, threePaneLayout].map(query => window.matchMedia?.(query));
  for (const query of media) query?.addEventListener("change", onChange);
  return () => {
    for (const query of media) query?.removeEventListener("change", onChange);
  };
}

function subscribeCompactSearch(onChange: () => void) {
  const media = window.matchMedia?.(compactSearchLayout);
  media?.addEventListener("change", onChange);
  return () => { media?.removeEventListener("change", onChange); };
}

const operationEvents: Record<OperationsSection, readonly EventType[]> = {
  tasks: ["task", "turn", "decision", "delivery", "member", "provider", "policy"],
  changes: ["turn", "task", "member"], terminal: ["terminal", "provider"],
  sessions: ["session", "turn"], experiences: ["experience", "message", "task"],
  usage: ["turn", "session", "project", "channel", "direct_chat", "member", "task"],
  runs: ["turn", "delivery", "session", "task", "project", "channel"], providers: ["provider"], accounts: ["provider", "member"],
  skills: ["skill"], reconcile: ["turn", "task"],
};

export function App({ Operations = OperationsPanel }: { Operations?: ComponentType<OperationsProps> } = {}) {
  useIconTips();
  const [initial] = useState(() => readView());
  useLayoutEffect(() => {
    if (!initial.inbox || history.state?.awDepth) return;
    const params = panelParams(initial.panel, initial.scope?.project, initial.scope?.channel, initial.direct);
    history.replaceState(history.state, "", viewLink(params));
    params.set("inbox", initial.inbox);
    pushView(params, 1);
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
  const botTrigger = useRef<Element | null>(null);
  const botLink = useRef<{ params: URLSearchParams; index: number } | undefined>(undefined);
  const [catalogVisit, revisitCatalog] = useReducer((current: number) => current + 1, 0);
  const [memberActions, setMemberActions] = useState<HTMLDivElement | null>(null);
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
  const [focusedRun, setFocusedRun] = useState<PanelContext["focusedRun"]>();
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
  const historyInput = useRef<HTMLInputElement>(null);
  const [historySessions] = useState(() => new Map<string, HistorySession>());
  const [searchInput, setSearchInput] = useState("");
  const [searchFocused, setSearchFocused] = useState(false);
  const [searchRequest, setSearchRequest] = useState<{ path: string; term: string; ticket: number }>();
  const searchComposing = useRef(false);
  const searchDebounce = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const searchContext = useRef<{ path: string; panel?: ActivePanel; page?: GlobalPage; inlineSearch: boolean }>({ path: "", inlineSearch: false });
  const [local, invalidate] = useReducer((current: Record<string, number>, type: EventType | "reset" | "workspace") => ({ ...current, [type]: (current[type] ?? 0) + 1 }), {});
  const [journalRevision, updateJournal] = useReducer((current: number) => current + 1, 0);
  const capacity = useSyncExternalStore(subscribeLayout, () => layoutCapacity(Boolean(panel && subareaView === "split" && selection.subareaId)));
  const compactSearch = useSyncExternalStore(subscribeCompactSearch, compactSearchCapacity);
  const { measure, space } = useChannelSpace();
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

  const inlineSearch = !mobile && !compactSearch && space !== "narrow";
  const tasks = useCatalog<Task>(path ? path + "/tasks" : "", revision("task", scope) + revision("turn", scope) + revision("decision", scope));
  const taskById = useMemo(() => new Map(tasks.data?.map(task => [task.id, task])), [tasks.data]);
  const runTargets = useRunTargets(!scopeArchived && !page ? scope : undefined,
    revision("turn", scope) + revision("task", scope) + Number(status === "live"), status === "offline");
  const activeTask = subareaId ? taskById.get(subareaId) : undefined;
  const sidebarPage = panel === "decisions" ? "tasks" : panel;
  const scopedPage = path && sidebarPage && sidebarPage in channelOperations ? sidebarPage as keyof typeof channelOperations : undefined;
  const contextPanel = panel && panel in contextPanels ? panel as keyof typeof contextPanels : undefined;
  const workspace = useQuery<Workspace>(`${api}/workspace`, (local.reset ?? 0) + (local.workspace ?? 0));
  const members = useCatalog<Member>(path ? `${path}/members?include_left=true` : "", revision("member", scope));
  const memberPanel = panel === "members";
  const [editingAgent, setEditingAgent] = useState<{ path: string; id: string }>();
  const [scheduleEntry, setScheduleEntry] = useState<string | InspectionGrant>();
  const editMember = !scopeArchived && editingAgent?.path === path
    ? members.data?.find(item => item.id === editingAgent.id && item.status === "active") : undefined;
  const loadMembers = memberPanel || !!editMember;
  const activeMember = panel === "member" && focusedMember?.path === path
    ? members.data?.find(item => item.id === focusedMember.member.id) ?? focusedMember.member : undefined;
  const profiles = useCatalog<AgentProfile>(page === "profiles" || memberPanel ? `${api}/agent-profiles` : "", revision("agent_profile"));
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
  const writes = useMemo(pendingWrites, [journalRevision]);
  const waiting = useMemo(() => new Set(unresolved?.filter(item => pendingDecisionAnswer(item, writes)).map(item => item.id)), [unresolved, writes]);
  const actionable = useMemo(() => unresolved?.filter(item => !waiting.has(item.id) &&
    (!item.expires_at || Date.parse(item.expires_at) > Date.now())), [unresolved, waiting, decisionRevision]);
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
  const reminder = useDecisionReminders(unresolved, waiting, !!inbox, contextPanel === "decisions" ? path : undefined);
  const queued = writes.length;

  function revision(type: EventType, eventScope?: Partial<Scope> & { entity_id?: string }) {
    return (local.reset ?? 0) + (local[type] ?? 0) + eventRevision(changes, type, eventScope);
  }

  useLayoutEffect(() => {
    if (!projectId || !channelId || (selection.projectId === projectId && channelId === rememberedChannel)) return;
    const next = { projectId, channels: { ...selection.channels, [projectId]: channelId } };
    setSelection(next);
    writeLocal(selectionKey, next);
  }, [projectId, channelId, rememberedChannel, selection]);

  function cancelSearch() {
    if (searchDebounce.current !== undefined) {
      clearTimeout(searchDebounce.current);
      searchDebounce.current = undefined;
    }
  }

  useLayoutEffect(() => {
    searchContext.current = { path, panel, page, inlineSearch };
  }, [path, panel, page, inlineSearch]);

  useLayoutEffect(() => {
    cancelSearch();
    searchComposing.current = false;
    setSearchInput(historySessions.get(path)?.input ?? "");
    setSearchFocused(false);
  }, [path, inlineSearch, historySessions]);

  useEffect(() => {
    cancelSearch();
  }, [page, panel]);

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

  useEffect(() => cancelSearch, []);

  useEffect(() => subscribeJournal(updateJournal), []);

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
    setDrawerOpen(false);
    if (nextPane === "list" && !mobile) setSidebarCollapsed(false);
    writeLocal(selectionKey, next);
    setSelection(next);
    setBot(undefined);
    setPage(undefined);
    setPanel(undefined);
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
    markRemoved(deleted.channel_id ? channelPath(deleted) : projectPath(deleted.project_id));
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
    const tab = focused || unresolved?.length || !summary.unread ? "pending" : "unread";
    const params = panelParams(linkedPanel, projectId, channelId, directId);
    params.set("inbox", tab);
    pushView(params, 1);
    setInbox({ tab, focused, prior: document.activeElement });
  }

  function changeInboxTab(tab: InboxTab) {
    if (!inbox || tab === inbox.tab) return;
    const params = panelParams(linkedPanel, projectId, channelId, directId);
    params.set("inbox", tab);
    pushView(params, (history.state?.awDepth ?? 0) + 1);
    setInbox({ ...inbox, tab });
  }

  function closeInbox() {
    if (history.state?.awDepth) history.go(-history.state.awDepth);
    else {
      const params = viewParams();
      params.delete("inbox");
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

  const linkedPanel = panel === "member" ? "members" : panel;
  function workspaceParams() {
    if (bot) {
      if (botLink.current) return botLink.current.params;
      const params = new URLSearchParams({ page: "bots", bot: "id" in bot ? bot.id : bot.kind });
      if (directId) params.set("direct", directId);
      if (bot.kind === "documents") params.set("doc", bot.memory ? "memory" : "user");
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

  useLayoutEffect(() => {
    const index = viewIndex();
    function back() {
      if (afterHistoryStep.current) {
        const jump = afterHistoryStep.current;
        afterHistoryStep.current = undefined;
        jump();
        return;
      }
      const view = readView();
      const tab = view.inbox;
      if (tab) {
        setInbox(current => ({ prior: current?.prior ?? document.activeElement, tab }));
        return;
      }
      if (inbox) {
        setInbox(undefined);
        return;
      }
      if (origins.length && !page && !bot) {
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
        cancelSearch();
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
    window.addEventListener("popstate", back);
    return () => window.removeEventListener("popstate", back);
  });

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

  function runSearch(targetPath: string, term: string) {
    const current = searchContext.current;
    if (!targetPath || !current.inlineSearch || current.page || current.path !== targetPath) return;
    setSearchFocused(false);
    const sessionPage = historySessions.get(targetPath)?.page;
    if (current.panel === "history" && sessionPage?.search === term && !sessionPage.cursors.length) return;
    setFocusedMember(undefined);
    setPanel("history");
    setPane("chat");
    setSearchRequest({ path: targetPath, term, ticket: ++ticket.current });
  }

  function scheduleSearch(targetPath: string, next: string) {
    cancelSearch();
    const term = next.trim();
    if (!term) {
      if (next) historySessions.set(targetPath, { input: next });
      else historySessions.delete(targetPath);
      setSearchRequest(current => current?.path === targetPath ? undefined : current);
      setPanel(current => current === "history" ? undefined : current);
      if (document.activeElement === historyInput.current) setSearchFocused(true);
      return;
    }
    searchDebounce.current = setTimeout(() => {
      searchDebounce.current = undefined;
      runSearch(targetPath, term);
    }, 200);
  }

  function submitSearch(value = searchInput) {
    if (!path) return;
    cancelSearch();
    historySessions.set(path, { ...historySessions.get(path), input: value });
    setSearchFocused(false);
    setFocusedMember(undefined);
    setPanel("history");
    setPane("chat");
    setSearchRequest({ path, term: value.trim(), ticket: ++ticket.current });
  }

  function clearSearch() {
    cancelSearch();
    if (path) historySessions.delete(path);
    setSearchInput("");
    setSearchRequest(undefined);
    setSearchFocused(false);
    if (panel === "history") closeContext();
    historyInput.current?.focus({ preventScroll: true });
  }

  function closeSearch() {
    cancelSearch();
    closeContext();
    if (inlineSearch) historyInput.current?.focus({ preventScroll: true });
    setSearchFocused(false);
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

  const globalItems: { id: GlobalPage; label: string; reminder?: string }[] = [
    ...(Operations ? Object.entries(globalOperations).map(([id, label]) => ({ id: id as keyof typeof globalOperations, label })) : []),
    { id: "remote", label: "远程访问" },
    { id: "schedules", label: "定时工作" },
    { id: "profiles", label: "预设模板" },
    ...(queued || page === "journal" ? [{ id: "journal" as const, label: "写入待确认", reminder: queued ? String(queued) : undefined }] : []),
  ];

  const workspaceSection = page && page in globalOperations ? page as keyof typeof globalOperations : undefined;
  const operationScope = scopedPage === "changes" ? { project_id: projectId } : scope;
  const sessionRevision = scopedPage === "sessions" ? projectRevision + channelRevision + Number(status === "live") : 0;
  const total = scopeArchived || decisions.error ? 0 : channelItems.length;
  const pending = total ? channelDecisions.length : 0;
  const pendingLabel = total ? `${pending} 项可答` : undefined;
  const unconfirmed = total - pending;
  const decisionSummary = decisions.error ? "待答问题读取失败" :
    unconfirmed ? `共 ${total} 项 可答 ${pending} 待确认 ${unconfirmed}` : pendingLabel;
  const [countVisible, setCountVisible] = useState(false);
  const observeCount = useCallback((element: HTMLSpanElement | null) => {
    if (!element || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) => {
      setCountVisible(entry.isIntersecting && entry.intersectionRatio >= 0.99 && entry.boundingClientRect.width > 0);
    }, { threshold: [0, 0.99] });
    observer.observe(element);
    return () => { observer.disconnect(); setCountVisible(false); };
  }, []);
  const sidebarOpen = sidebarPage !== undefined && (sidebarPanels as readonly string[]).includes(sidebarPage);
  function showSidebar(next: SidebarPanel) {
    setDrawerOpen(false);
    setFocusedTask(undefined);
    setFocusedDecision(undefined);
    if (next !== "changes") setFocusedChange(undefined);
    setPanel(next);
    setPane("chat");
  }
  const sidebarNavigation = useRef<HTMLElement>(null);
  const restoreNavigation = useRef(false);
  useLayoutEffect(() => {
    if (!restoreNavigation.current) return;
    restoreNavigation.current = false;
    sidebarNavigation.current?.querySelector<HTMLButtonElement>('[aria-pressed="true"]')?.focus({ preventScroll: true });
  }, [sidebarPage]);
  const navigation = sidebarOpen && <nav ref={sidebarNavigation} className="channel-tabs" aria-label="频道侧栏" onKeyDown={moveButtonFocus}>
    {sidebarPanels.map(key => {
      const label = key === "members" ? "频道管理" : channelPanels[key];
      const scopeLabel = mobile && sidebarPage === key && channel ? `#${channel.name} ` : "";
      return <Button type="button" key={key} variant="icon" aria-label={label}
        data-tip={sidebarPage === key ? undefined : key === "tasks" ? "任务" : key === "members" ? "成员" : key === "sessions" ? "会话" : key === "terminal" ? "终端" : key === "changes" ? "变更" : key === "experiences" ? "经验" : "技能"} aria-pressed={sidebarPage === key}
        aria-description={key === "tasks" ? pendingLabel : undefined} onClick={event => {
          if (sidebarPage !== key) {
            restoreNavigation.current = document.activeElement === event.currentTarget;
            showSidebar(key);
          }
        }}>
        <Icon name={key} size={16} />
        {sidebarPage === key && <span className="channel-tab-label">{scopeLabel}{label}</span>}
        {key === "tasks" && pending > 0 && (sidebarPage !== "tasks" || !countVisible || !!unconfirmed) &&
          <span className="channel-tab-count" aria-hidden="true">可答 {pending}</span>}
      </Button>;
    })}
  </nav>;
  const decisionGroup = scopeArchived ? null : decisions.error ? <p role="alert">待答问题读取失败：{decisions.error}</p> : channelItems.length ? <>
    <div className="channel-todos">
      <Button type="button" variant="ghost" size="xs" className="channel-todos-toggle" aria-label="待答问题"
        aria-description={decisionSummary} aria-expanded={panel === "decisions"} onClick={() => {
          setFocusedDecision(undefined);
          setPanel(panel === "decisions" ? "tasks" : "decisions");
        }}>
        <Icon name="down" size={14} />
        <span className="channel-todos-title">待答问题</span>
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
  const workspacePanel = workspaceSection ? <Operations section={workspaceSection} members={emptyMembers}
    focusedRun={workspaceSection === "runs" ? focusedRun : undefined}
    usageConnecting={workspaceSection === "usage" && initial.page === "usage" && status === "connecting" && typeof EventSource !== "undefined"}
    attemptSubject={workspaceSection === "reconcile" ? attempt => {
      const local = attempt.project_id === projectId && attempt.channel_id === channelId;
      return {
        project: availableProjects?.find(item => item.id === attempt.project_id)?.name,
        task: local && attempt.task_id ? taskById.get(attempt.task_id)?.title : undefined,
        actor: local ? members.data?.find(item => item.id === attempt.actor_id)?.name : undefined,
      };
    } : undefined}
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
    taskDraftTarget={primarySubareaId ? activeTask?.title ?? "当前子区" : channel?.name}
    decisionSummary={decisionSummary} readOnly={scopeArchived}
    onDiscussTask={path && scopedPage === "tasks" && !scopeArchived ? task => {
      setTaskReference({ path, task, ticket: ++ticket.current });
      setPanel(undefined);
      setPane("chat");
    } : undefined}
    onDecisionChange={refreshDecisions}
    revision={operationEvents[scopedPage].reduce((total, type) => total + revision(type, type === "agent_profile" || type === "provider" || type === "skill" ? undefined : operationScope), sessionRevision)}
    request={request} closeLabel={mobile ? "返回聊天" : "关闭详情"}
    onClose={closeContext}
    onMessageJump={onMessageJump} /> : null;

  const answerNotice = answerIssue && <AlertBanner size="sm" variant="danger" className="ws-answer-issue"
    title={<span className="ws-answer-message">{answerIssue}</span>}
    dismissible dismissLabel="关闭答复提示" onOpenChange={() => setAnswerIssue("")} />;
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
  const trimmedSearch = searchInput.trim();
  const savedSearch = path ? historySessions.get(path)?.page : undefined;
  const contextId = path ? sidebarPage : undefined;
  const layoutSignal = `${layout}:${sidebarCollapsed}:${contextId ?? ""}:${showSplitSubarea ? "subarea" : ""}`;
  const directNavigation: DirectList = {
    chats, current: directId, error: directList.error, botRevision: revision("bot"), refresh: refreshDirect,
    projects: !projects.error && projects.revision === projectRevision ? availableProjects : undefined,
    projectRevision, providerRevision, refreshProjects: () => invalidate("project"),
    open: openDirect, manageBots: () => openBot({ kind: "new" }),
  };
  const renderChat = (areaId: string | undefined, primary: boolean, composerOnly = false) => {
    const areaLocation = streamKey(path, areaId);
    const areaDecisions = composerOnly ? decisionsFor(areaId) : primary ? primaryDecisionsByMessage : splitDecisionsByMessage;
    const visible = !inbox && !page && !bot && (!mobile || (pane === "chat" && !panel));
    if (direct) return <Chat key={`${location}:${restoredChat}`} path={location} direct={direct} directCheck={directCheck} onDirectChange={refreshDirect}
      branchList={directNavigation}
      positions={composerPositions} members={emptyMembers} visible={visible} layoutSignal={layoutSignal}
      messageRevision={directMessageRevision} resetRevision={changes.reset} activityFresh={status === "live"}
      decisionsByMessage={directQuestions.pending} answersByMessage={directQuestions.history} onAnswer={refreshDecisions}
      questionError={directHistory.error || directList.error || decisions.error}
      questionChecking={!directReady || !decisionsReady || directHistory.revision !== directQuestionRevision}
      onRefreshQuestions={refreshQuestions}
      jump={jump?.path === location ? jump : undefined}
      uploads={chatUploads.uploads.filter(entry => entry.path === location)} onUpload={files => chatUploads.add(location, files)}
      onRetryUpload={entry => void chatUploads.retry(entry)} onRemoveUpload={chatUploads.remove}
      onOpenTask={openTask} onDecision={reopenDecision} onSent={refreshDirect} />;
    return <Chat key={`${areaLocation}:${restoredChat}`} path={path} subareaId={areaId} onLocate={locateMessage}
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
      channelName={areaId ? taskById.get(areaId)?.title : channel?.name} readOnly={scopeArchived} members={members.data ?? emptyMembers}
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
  const journalItem = globalItems.find(item => item.id === "journal");
  const treeAlerts = (workspace.error || treeFailed) && <div className="tree-alerts">
    {([["workspace", "工作区名称", workspace.error], ["project", "项目", projects.error], ["channel", "频道", channels.error]] as const)
      .map(([type, label, error]) => error && <AlertBanner key={type} size="sm" variant="danger"
        title={`${label}读取失败：${error}`} action={{ label: `重新读取${label}`, onClick: () => invalidate(type) }} />)}
  </div>;
  const missingSource = source && !directId && !path && (treeFailed || projects.revision === projectRevision && !project ||
    channels.revision === channelRevision && !channel);
  const previous = origins.at(-1);
  const inboxBack = previous && <Button type="button" variant="link" className="notification-button inbox-back" onClick={() => history.back()}>
    <Icon name="back" size={16} />{previous.selection.directId ? "返回原私聊" : previous.path ? "返回原频道" : "返回项目列表"}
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
      <InboxTrigger count={actionable?.length ?? 0} summary={summary} open={!!inbox} onOpen={() => leaveBot(() => openInbox())}
        unreadError={unread.error} decisionError={decisions.error} />
    </div>
    {journalItem?.reminder && <button type="button" className="notification-button ws-journal-button" aria-label={journalItem.label}
      aria-description={`${journalHint}，${journalItem.reminder} 项`}
      data-route="journal" aria-controls="workspace-page" onClick={() => { setFocusedRun(undefined); setPage("journal"); }}>
      <Icon name="journal" size={15} />
      <span className="inbox-trigger-label">{journalItem.label}</span>
      <span className="notification-count" role="status" aria-live="off" aria-label={`${journalItem.label}：${journalItem.reminder}`}>{journalItem.reminder}</span>
    </button>}
  </>;
  const expandSidebar = !treeVisible && <Button ref={sidebarToggle} variant="icon" className="sidebar-toggle" aria-label="展开侧栏" data-tip="展开"
    aria-expanded={false} aria-controls="project-list" onClick={toggleSidebar}><Icon name="panelLeftOpen" size={16} /></Button>;
  const shell = <AppShell settingsExit={exit} pane={pane} navigation={globalItems} layout={layout} pageId={page} contextId={contextId}
    projectsVisible={treeVisible} onDismissDrawer={toggleSidebar}
    alerts={treeAlerts}
    chatLabel={directId ? "私聊" : undefined}
    onUseChat={!mobile && location && pane === "list" ? () => setPane("chat") : undefined}
    onCloseSubarea={() => openSubarea(undefined)}
    status={status}
    contextLabel={scopedPage ? channelOperations[scopedPage] : undefined}
    onNavigate={id => { setFocusedRun(undefined); setPage(id as GlobalPage); }} onChat={returnToWorkspace}
    projects={<ProjectTree onCollapse={toggleSidebar} manageChannel={manageChannel} inbox={summary} decisions={actionable} hasTaskDraft={path => hasTaskContent(taskDrafts.items.get(path + "/subareas"))}
      direct={directNavigation} quickCreate={quickCreate}
      botVisit={botVisit} onBotTarget={openBot} leaveBot={leaveBot}
      notifications={notifications} onOpenMembers={path ? () => showSidebar("members") : undefined} workspace={workspace.data?.name} projects={availableProjects}
      conversations={conversations.data} conversationError={conversations.error} removedScopes={removedScopes}
      currentSubarea={subareaId ? {
        title: activeTask?.title ?? summary.byPath.get(location)?.subarea_name ?? "子区",
        onSelect: () => openSubarea(subareaId),
      } : undefined}
      projectId={projectId} channelId={channelId} error={treeFailed} alerts={treeVisible && treeAlerts}
      onProject={id => navigate(id)} onChannel={(project, channel) => navigate(project, channel)} onMutation={invalidate} onDeleted={scopeDeleted} />}
    botHome={bot && <SettingsExit.Provider value={botExit}>
      {expandSidebar}
      <Bots key={botVisit} target={bot} close={closeBot} onManageTemplates={() => setPage("profiles")} providers={providers.data ?? []}
        revision={revision("bot")} templateRevision={revision("agent_profile")}
        onMutation={() => { invalidate("bot"); invalidate("member"); }} />
    </SettingsExit.Provider>}
    page={page === "schedules" ? <Schedules entry={scheduleEntry} onEntryHandled={() => setScheduleEntry(undefined)}
      openSuggestions={trigger => setSuggestions({ trigger })}
      onAccepted={acceptSuggestion} onLocate={locateSuggestion}
      botRevision={revision("bot")} projects={directNavigation.projects} projectError={projects.error}
      chats={directReady ? chats : undefined} chatError={directList.error}
      refresh={() => { refreshDirect(); invalidate("project"); }}
      openSource={target => leaveBot(() => {
        if (target.direct_chat_id) refreshDirect();
        else { invalidate("channel"); invalidate("task"); }
        selectChat(sourceSelection(selection, target), "chat", sourceTarget(target, ++ticket.current));
      })}
      openMemory={item => openBot({ kind: "documents", id: item.id, memory: true })} /> :
      page === "profiles" ? <Profiles key={catalogVisit} profiles={profiles.data} providers={providers.data ?? []} error={profiles.error}
        updating={profiles.revision !== revision("agent_profile")} onMutation={() => invalidate("agent_profile")} /> :
      page === "remote" ? <RemoteAccess /> :
      page === "journal" ? <Journal onRefresh={updateJournal} onRetry={onRecovered}
        projects={!projects.error && projects.revision === projectRevision ? availableProjects : undefined}
        channels={availableChannels} directChats={directReady ? chats : undefined}
        decisions={decisionsReady ? decisions.data : undefined} tasks={tasks.data} members={members.data}
        onRefreshQuestions={() => { invalidate("project"); refreshQuestions(); }} questionRevision={decisionRevision + directRevision}
        inbox={unread.error ? undefined : unread.data} /> : workspacePanel}
    notice={<>
      {!page && !treeVisible && inboxBack && <div className="ws-inbox-return">{inboxBack}</div>}
      {inbox ? <Inbox items={unresolved} count={actionable?.length ?? 0} waiting={waiting} error={decisions.error} revision={decisionRevision}
      receiptRevision={receiptRevision} messageRevision={inboxRevision} summary={summary} projects={availableProjects} loading={!unread.data} messageError={unread.error}
      focused={inbox.focused} activeTab={inbox.tab} onTab={changeInboxTab} onClose={closeInbox}
      onRead={() => { invalidate("inbox"); if (summary.direct.length) refreshDirect(); }} onJump={jumpFromInbox}
      onDirect={(id, message) => jumpFromInbox({ directId: id }, message)} directError={directList.error}
      directChecking={!directReady || !decisionsReady} onRefresh={refreshQuestions}
      onOrigin={item => jumpFromInbox(item, item.answer_message_id ?? item.source_message_id, item.status === "open" ? item : undefined)}
      onAnswer={refreshDecisions} feedback={answerNotice} /> : answerNotice || (reminder.items.length > 0 ? <section className="ws-decision-notice" aria-label="待决提醒">
      <div role="status">
        <Button type="button" variant="link" onMouseDown={event => event.preventDefault()}
          onClick={() => leaveBot(() => openInbox(reminder.items[0]))}>查看 {reminder.items.length} 项新待决</Button>
      </div>
      <Button type="button" variant="icon" aria-label="关闭待决提醒" aria-description="只收起本批提醒，事项仍可在收件箱处理"
        onMouseDown={event => event.preventDefault()} onClick={reminder.dismiss}><Icon name="close" size={15} /></Button>
    </section> : null)}
    </>}
    header={<header className="im-chat-header" ref={measure}>
      {!bot && expandSidebar}
      {directId ? <DirectHeader chat={direct} /> : <div className="im-chat-summary">
        {channel ? <h2 className="channel-name"><span>{channel.name}</span></h2> : <h2>{project?.name ?? "项目"}</h2>}
        {scopeArchived && <Badge size="sm">已归档</Badge>}
      </div>}
      {showFullSubareaBar && <SubareaBar key={location} channelName={channel?.name} context={subareas} task={activeTask} onDetails={openTask} />}
      {path && <nav className="channel-nav" aria-label="频道工具">
        {inlineSearch && <div className="channel-search-wrap" onKeyDown={event => {
          if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || searchComposing.current) return;
          event.preventDefault();
          event.stopPropagation();
          cancelSearch();
          if (panel === "history") closeSearch();
          else if (event.target !== historyInput.current) historyInput.current?.focus({ preventScroll: true });
          else historyInput.current?.blur();
          setSearchFocused(false);
        }} onBlur={event => {
          if (!event.currentTarget.contains(event.relatedTarget)) {
            setSearchFocused(false);
            if (panel !== "history") cancelSearch();
          }
        }}>
          <form role="search" className="channel-search-form" data-active={panel === "history" || searchFocused || undefined} onSubmit={event => {
            event.preventDefault();
            if (searchComposing.current) return;
            submitSearch(searchInput);
          }}>
            <Input ref={historyInput} name="q" type="search" size="sm" className="channel-search-input" aria-label="搜索历史"
              placeholder="搜索" value={searchInput} aria-description="搜索本频道和子区，空词按 Enter 查看最近消息"
              onFocus={() => setSearchFocused(true)}
              onClick={() => setSearchFocused(true)}
              onCompositionStart={() => {
                searchComposing.current = true;
                cancelSearch();
              }}
              onCompositionEnd={event => {
                searchComposing.current = false;
                const next = event.currentTarget.value;
                setSearchInput(next);
                historySessions.set(path, { ...historySessions.get(path), input: next });
                scheduleSearch(path, next);
              }}
              onChange={event => {
                const next = event.currentTarget.value;
                setSearchInput(next);
                historySessions.set(path, { ...historySessions.get(path), input: next });
                cancelSearch();
                if (!searchComposing.current) scheduleSearch(path, next);
              }}
              trailing={searchInput || panel === "history" ?
                <Button key="clear" type="button" variant="icon" className="channel-search-action" aria-label="清除搜索" onClick={clearSearch}><Icon name="close" size={14} /></Button> :
                <Button key="submit" type="submit" variant="icon" className="channel-search-action" aria-label="查看最近消息"><Icon name="search" size={14} /></Button>} />
          </form>
          {searchFocused && panel !== "history" && <div className="channel-search-popover" role="region" aria-label="搜索建议">
            {trimmedSearch ? <button type="button" aria-label={`立即搜索 ${trimmedSearch}`} aria-description="本频道，含子区"
              onMouseDown={event => event.preventDefault()} onClick={() => submitSearch(searchInput)}>
              <Icon name="search" size={14} /><span>立即搜索</span><kbd>Enter</kbd>
            </button> :
              <button type="button" onMouseDown={event => event.preventDefault()} onClick={() => { setSearchInput(""); submitSearch(""); }}>
                <Icon name="journal" size={14} /><span>本频道和子区的最近消息</span><kbd>Enter</kbd>
              </button>
            }
            {savedSearch && <button type="button" aria-label={`返回上次结果，${savedSearch.search || "最近消息"}`}
              onMouseDown={event => event.preventDefault()} onClick={() => {
              cancelSearch();
              setSearchFocused(false);
              setPanel("history");
              setPane("chat");
            }}>
              <Icon name="back" size={14} /><span>返回上次结果</span>
              <small>{savedSearch.search && savedSearch.search === trimmedSearch ? "接着浏览" : savedSearch.search || "最近消息"}</small>
            </button>}
            <p className="channel-search-hint">输入自动模糊匹配　Esc 退出</p>
          </div>}
        </div>}
        <Button type="button" aria-controls="channel-context" aria-label="搜索历史" data-tip="搜索"
          variant="icon" className="channel-search-trigger" aria-expanded={panel === "history"}
          onClick={() => {
            if (panel === "history") historyInput.current?.focus({ preventScroll: true });
            else { setPanel("history"); setPane("chat"); }
          }}><Icon name="search" size={16} /></Button>
        <Button type="button" ref={deadLetterButton} variant="icon" aria-label="死信中心" data-tip="死信" aria-haspopup="dialog"
          onClick={event => setDeadLetters({ path, trigger: event.currentTarget })}><Icon name="deadLetters" size={16} /></Button>
        <Subareas key={path} context={subareas} onBrowse={() => { setSubareaChannel(path); invalidate("task"); }} />
        <Button type="button" variant="icon" hidden={sidebarOpen} className="channel-sidebar-toggle" aria-label="频道侧栏" data-tip="侧栏"
          aria-expanded={sidebarOpen} aria-controls="channel-context" aria-description={pendingLabel}
          onClick={() => showSidebar("tasks")}>
          <Icon name="panelRight" size={16} />
          {pending > 0 && <span className="channel-tab-count" aria-hidden="true">可答 {pending}</span>}
        </Button>
      </nav>}
    </header>}
    chat={<>
      {direct?.branch && <BranchOrigin chat={direct} chats={chats} blocked={!!directCheck || !!page || !!inbox} onReturn={returnToSource} />}
      {missingSource ? <div className="channel-empty">
        <EmptyState compact align="center" variant="error" title="暂时无法打开原消息所在的频道。"
          primaryAction={{ label: "重新定位", onClick: () => invalidate("reset") }} />
      </div> : path || direct ? renderChat(primarySubareaId, true) : directId ? <div className="channel-empty">
        {source && directReady ?
          <EmptyState compact align="center" variant="error" title="原消息所在的私聊已不可用。"
            primaryAction={{ label: "重新定位", onClick: refreshDirect }} /> :
          directList.error ?
            <EmptyState compact align="center" variant="error" title={`私聊读取失败，${directList.error}`}
              primaryAction={{ label: "重新读取", onClick: refreshDirect }} /> :
            <p role="status">{directList.revision !== directRevision ? "正在读取私聊…" : "此私聊已不可用，请选择其他会话。"}</p>}
      </div> : !treeFailed &&
        <div className="channel-empty">
          {(project ? channels.data : projects.data) ?
            <EmptyState compact align="center" title={project ? "此项目暂无频道" : "暂无项目"} /> :
            <p role="status">{project ? "正在读取频道…" : "正在读取项目…"}</p>}
        </div>}
    </>}
    subarea={showSplitSubarea && path && subareaId ? <aside id="subarea-split" className="im-subarea-split"
      aria-label={activeTask ? `子区 ${activeTask.title}` : "当前子区"} tabIndex={-1}>
      <SubareaSplitHeader key={location} task={activeTask} context={subareas} onDetails={openTask} onClose={() => openSubarea(undefined)} />
      {renderChat(subareaId, false)}
    </aside> : undefined}
    context={contextPanel === "history" && path ? <HistorySearch key={`${path}:history`} embedded={inlineSearch} path={path} members={members.data} channelName={channel?.name}
      decisions={decisions.error || scopeArchived ? undefined : channelItems}
      revision={revision("message", scope)} sessions={historySessions} tasks={taskById}
      inputRef={inlineSearch ? undefined : historyInput}
      request={inlineSearch && searchRequest?.path === path ? searchRequest : undefined}
      onClose={closeSearch} onJump={channelJump} onLocate={locateMessage} /> :
      scopedPage === "tasks" ? <div className="task-panel">
        {operationPanel}
        {detailArea && !(showSplitSubarea && detailArea === subareaId) && <div className="task-footer" ref={setDetailFooter} role="group" aria-label="子区讨论">
          {detailArea !== primarySubareaId && renderChat(detailArea, false, true)}
        </div>}
      </div> : scopedPage ? operationPanel : contextPanel && contextPanel !== "history" && path && (contextPanel !== "member" || activeMember) ? <>
      <header className="im-context-header">
        {memberPanel ? navigation : contextPanel === "member" && activeMember ? <MemberWorkTitle member={activeMember} /> : <>
          <Icon name={contextPanel === "member" ? "journal" : contextPanel} />
          <h2>{contextPanels[contextPanel]}</h2>
        </>}
        {memberPanel && <div className="member-actions" ref={setMemberActions}>
          {channel && <Button variant="icon" type="button" data-tip="设置" aria-label="频道设置"
            onClick={() => manageChannel.current?.(channel)}><Icon name="settings" size={17} /></Button>}
        </div>}
        <Button type="button" variant="icon" aria-label={mobile ? "返回聊天" : "关闭详情"}
          aria-description={activeMember && "关闭成员工作记录"} onClick={closeContext}><Icon name="close" /></Button>
      </header>
      <div className="im-context-body" key={contextPanel === "member" && activeMember ? `${path}:member:${activeMember.id}` : `${path}:${panel}`}>
        {memberPanel ? <Members path={path} actions={memberActions} channelName={channel?.name} botRevision={revision("bot")}
            members={members.data ?? emptyMembers} error={members.error} loading={!members.data && !members.error}
            onRetry={() => invalidate("member")} profiles={profiles.data ?? []}
            catalog={{ loading: profiles.revision !== revision("agent_profile"), error: profiles.error, retry: () => invalidate("agent_profile") }}
            providers={providers.data ?? []} onMention={mentionMember} onMutation={() => { invalidate("member"); invalidate("decision"); }} /> :
          panel === "member" && activeMember ? <MemberWorkPanel member={activeMember} onClose={closeContext} /> :
          null}
      </div>
    </> : undefined}
  />;
  return <AgentDirectory value={{
    loading: !("revision" in providers) || providers.revision !== providerRevision,
    error: providers.error, retry: () => invalidate("provider"),
  }}><ChangeProjects value={availableProjects}><MemberIdentities members={members.data ?? emptyMembers} direct={direct}>
    <MemberActivity runs={activity} fresh={activityFresh} offline={status === "offline"}
      decisions={decisions.error ? [] : channelDecisions}>
      <MemberWork value={{ revision: operationEvents.tasks.reduce((total, type) => total + revision(type, scope), 0), readOnly: scopeArchived,
        administratorId: channel?.default_chat_member_id,
        recipientTarget: primarySubareaId ? activeTask?.title || "当前子区" : channel?.name || "当前频道",
        questionSource: decision => decision.subarea_id ? taskById.get(decision.subarea_id)?.title || "子区" : channel?.name || "频道",
        decisionError: decisions.error, onMention: mentionMember, onQuestion: reopenDecision, onTask: openTask,
        onEdit: id => setEditingAgent({ path, id }),
        onDocuments: item => openBot({ kind: "documents", id: item.id }),
        onHistory: member => {
          setFocusedMember({ path, member });
          setPanel("member");
          setPane("chat");
        },
        onRuns: member => {
          setFocusedRun({ member: member.id, name: member.name || "成员", target: "timeline" });
          setPage("runs");
        },
        onRun: (member, id, target) => {
          setFocusedRun({ member: member.id, name: member.name || "成员", id, target });
          setPage("runs");
        } }}>
        <AnswerWorkspace locate={locateQuestion}>
          <ChangeVisibility>
            <QuotaMonitor revision={revision("provider")}>{shell}</QuotaMonitor>
          </ChangeVisibility>
        </AnswerWorkspace>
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
