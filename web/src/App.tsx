import { useEffect, useMemo, useReducer, useRef, useState, useSyncExternalStore } from "react";
import type { ComponentType } from "react";
import { api, channelPath, pendingWrites, projectPath, readLocal, request, writeLocal } from "./api/client";
import type { Write } from "./api/client";
import { eventKey, useEvents } from "./api/events";
import { useCatalog, useQuery } from "./api/queries";
import type { AgentProfile, Channel, Decision, EventType, Member, MessageResult, Project, ProviderStatus, Scope, ScopeDeleteReceipt, Task, Workspace } from "./api/types";
import { Icon } from "./Icon";
import { AppShell } from "./shell/AppShell";
import { Chat } from "./features/chat/Chat";
import { clearSentDraft } from "./features/chat/draft";
import { useChatUploads } from "./features/chat/uploads";
import { HistorySearch } from "./features/chat/HistorySearch";
import { DecisionCard, Inbox, useDecisionReminders } from "./features/inbox/Inbox";
import { Members, Profiles } from "./features/members/People";
import OperationsPanel from "./features/operations";
import type { PanelContext } from "./features/operations/shared";
import { Journal } from "./features/workspace/Journal";
import { ProjectTree } from "./features/workspace/ProjectTree";

const globalOperations = { runs: "Agent 运行日志", skills: "技能库", providers: "运行器", reconcile: "执行对账" } as const;
const channelOperations = { tasks: "任务", artifacts: "成果", policy: "策略", grants: "目录授权", sessions: "会话", terminal: "终端", experiences: "项目经验", skills: "项目技能" } as const;
const contextPanels = { members: "成员", history: "搜索历史", decisions: "频道待决" } as const;
const channelPanels = { ...contextPanels, ...channelOperations };
const channelToolGroups = [
  { label: "协作", tools: ["artifacts", "experiences", "skills"] },
  { label: "频道运维", tools: ["policy", "grants", "sessions", "terminal"] },
] as const satisfies ReadonlyArray<{ label: string; tools: ReadonlyArray<keyof typeof channelOperations> }>;
type OperationsSection = keyof typeof globalOperations | keyof typeof channelOperations;
type OperationsProps = PanelContext & { section: OperationsSection; onClose?: () => void; closeLabel?: string };
type Panel = keyof typeof channelPanels;
type GlobalPage = "inbox" | "profiles" | "journal" | keyof typeof globalOperations;
type Selection = { projectId?: string; channels: Record<string, string> };
type Target = { path: string; id: string; ticket: number };
const selectionKey = "aw:v1:selection";
const emptyMembers: Member[] = [];

const mobileLayout = "(max-width: 56rem)";
const isMobile = () => window.matchMedia?.(mobileLayout).matches ?? false;
function subscribeLayout(onChange: () => void) {
  const media = window.matchMedia?.(mobileLayout);
  media?.addEventListener("change", onChange);
  return () => media?.removeEventListener("change", onChange);
}

const operationEvents: Record<OperationsSection, readonly EventType[]> = {
  policy: ["policy", "decision", "agent_profile", "grant"], grants: ["grant"],
  tasks: ["task", "turn", "decision", "artifact", "member", "provider", "policy", "grant"],
  artifacts: ["artifact", "grant"], sessions: ["session", "turn"], experiences: ["experience", "message", "task", "artifact"],
  runs: ["turn", "delivery", "workspace_operation", "session"], providers: ["provider"], terminal: ["terminal", "provider"],
  skills: ["skill"], reconcile: ["turn", "workspace_operation", "task"],
};

export function App({ Operations = OperationsPanel }: { Operations?: ComponentType<OperationsProps> } = {}) {
  const [selection, setSelection] = useState(() => readLocal<Selection>(selectionKey, { channels: {} }));
  const [page, setPage] = useState<GlobalPage>();
  const [panel, setPanel] = useState<Panel>();
  const [pane, setPane] = useState<"list" | "chat">(selection.projectId ? "chat" : "list");
  const [jump, setJump] = useState<Target>();
  const [mention, setMention] = useState<Target>();
  const [taskReference, setTaskReference] = useState<{ path: string; ticket: number; task: Pick<Task, "id" | "title"> }>();
  const [focusedTask, setFocusedTask] = useState<string>();
  const [attachment, setAttachment] = useState<{ path: string; ticket: number; markdown: string }>();
  const chatUploads = useChatUploads();
  const [focusedDecision, setFocusedDecision] = useState<string>();
  const [inboxFocus, setInboxFocus] = useState<string>();
  const [policyPreview, setPolicyPreview] = useState<string>();
  const [removedScopes, markRemoved] = useReducer((current: ReadonlySet<string>, path: string) => new Set(current).add(path), new Set<string>());
  const ticket = useRef(0);
  const moreTools = useRef<HTMLDetailsElement>(null);
  const [local, invalidate] = useReducer((current: Record<string, number>, type: EventType | "reset") => ({ ...current, [type]: (current[type] ?? 0) + 1 }), {});
  const [, updateJournal] = useReducer((current: number) => current + 1, 0);
  const mobile = useSyncExternalStore(subscribeLayout, isMobile);
  const { changes, status, activity, activityFresh } = useEvents(selection.projectId && selection.channels[selection.projectId]
    ? { project_id: selection.projectId, channel_id: selection.channels[selection.projectId] } : undefined);
  const projectRevision = revision("project");
  const projects = useCatalog<Project>(`${api}/projects`, projectRevision);
  const availableProjects = useMemo(() => projects.data?.filter(item => !removedScopes.has(projectPath(item.id))), [projects.data, removedScopes]);
  const project = availableProjects?.find(item => item.id === selection.projectId)
    ?? (projects.revision === projectRevision ? availableProjects?.find(item => !item.archived_at) ?? availableProjects?.[0] : undefined);
  const projectId = project?.id ?? (projects.revision === projectRevision && availableProjects ? undefined : selection.projectId);
  const rememberedChannel = projectId ? selection.channels[projectId] : undefined;
  const channelRevision = revision("channel", { project_id: projectId });
  const channels = useCatalog<Channel>(projectId ? `${projectPath(projectId)}/channels` : "", channelRevision);
  const availableChannels = useMemo(() => channels.data?.filter(item => !removedScopes.has(channelPath({
    project_id: item.project_id, channel_id: item.id,
  }))), [channels.data, removedScopes]);
  const channel = availableChannels?.find(item => item.id === rememberedChannel)
    ?? (channels.revision === channelRevision ? availableChannels?.find(item => item.id === project?.default_channel_id && !item.archived_at)
      ?? availableChannels?.find(item => !item.archived_at) ?? availableChannels?.[0] : undefined);
  const scopeArchived = Boolean(project?.archived_at || channel?.archived_at);
  const channelId = channel?.id;
  const scope: Scope | undefined = projectId ? { project_id: projectId, channel_id: channelId } : undefined;
  const path = scope?.channel_id ? channelPath(scope) : "";
  const scopedPage = !page && path && panel && panel in channelOperations ? panel as keyof typeof channelOperations : undefined;
  const contextPanel = !page && panel && panel in contextPanels ? panel as keyof typeof contextPanels : undefined;
  const workspace = useQuery<Workspace>(`${api}/workspace`, 0);
  const members = useCatalog<Member>(path ? `${path}/members` : "", revision("member", scope));
  const profiles = useCatalog<AgentProfile>(page === "profiles" || panel === "members" ? `${api}/agent-profiles` : "", revision("agent_profile"));
  const providers = useQuery<ProviderStatus[]>(page === "profiles" || panel === "members" ? `${api}/providers` : "", revision("provider"));
  const decisionRevision = revision("decision");
  const decisions = useCatalog<Decision>(`${api}/me/pending-decisions`, decisionRevision);
  const unresolved = useMemo(() => decisions.data?.filter(decision => decision.status === "open"), [decisions.data]);
  const channelDecisions = useMemo(() =>
    unresolved?.filter(decision => decision.project_id === projectId && decision.channel_id === channelId) ?? [], [unresolved, projectId, channelId]);
  const decisionsByMessage = useMemo(() => {
    const byMessage = new Map<string, Decision>();
    for (const decision of channelDecisions) {
      if (!byMessage.has(decision.source_message_id)) {
        byMessage.set(decision.source_message_id, decision);
      }
    }
    return byMessage;
  }, [channelDecisions]);
  const reminder = useDecisionReminders(unresolved, page === "inbox");
  const queued = pendingWrites().length;

  function revision(type: EventType, eventScope?: Partial<Scope>) {
    return (local.reset ?? 0) + (local[type] ?? 0) + changes.reset + (changes.events.get(eventKey(type, eventScope))?.revision ?? 0);
  }

  useEffect(() => {
    if (!projectId || !channelId || (selection.projectId === projectId && channelId === rememberedChannel)) return;
    const next = { projectId, channels: { ...selection.channels, [projectId]: channelId } };
    setSelection(next);
    writeLocal(selectionKey, next);
  }, [projectId, channelId, rememberedChannel, selection]);

  useEffect(() => {
    window.addEventListener("aw:writes", updateJournal);
    window.addEventListener("storage", updateJournal);
    return () => {
      window.removeEventListener("aw:writes", updateJournal);
      window.removeEventListener("storage", updateJournal);
    };
  }, []);

  function navigate(project_id?: string, channel_id?: string, origin?: string, channelsByProject = selection.channels) {
    const next = { projectId: project_id, channels: project_id && channel_id ? { ...channelsByProject, [project_id]: channel_id } : channelsByProject };
    writeLocal(selectionKey, next);
    setSelection(next);
    setPage(undefined);
    setPanel(undefined);
    setFocusedTask(undefined);
    setTaskReference(undefined);
    setFocusedDecision(undefined);
    setPolicyPreview(undefined);
    setMention(undefined);
    setJump(project_id && channel_id && origin ? { path: channelPath({ project_id, channel_id }), id: origin, ticket: ++ticket.current } : undefined);
    setPane(channel_id ? "chat" : "list");
  }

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

  function showWorkspace(next: typeof pane) {
    setPane(next);
    setPage(undefined);
    setPanel(undefined);
    setJump(undefined);
    setMention(undefined);
  }

  function reopenDecision(decision: Decision) {
    if (!decision.channel_id) return;
    if (decision.status === "answered") {
      navigate(decision.project_id, decision.channel_id, decision.answer_message_id ?? decision.source_message_id);
      return;
    }
    navigate(decision.project_id, decision.channel_id, decision.source_message_id);
    setFocusedDecision(decision.id);
    setPanel("decisions");
  }

  function openAuthorization(decision: Decision) {
    setPolicyPreview(decision.id);
    setPanel("policy");
    setPane("chat");
  }

  function refreshDecisions() {
    invalidate("decision");
    invalidate("message");
  }

  function channelJump(id: string) {
    setPanel(undefined);
    setJump({ path, id, ticket: ++ticket.current });
  }

  function sendResult(result: MessageResult) {
    invalidate("message");
    if (result.decision) invalidate("decision");
  }

  function onRecovered(write: Write, result: unknown) {
    if (write.path.endsWith("/messages") && result) clearSentDraft(write.path, write.body);
    if (write.method === "DELETE" && /^\/api\/v1\/projects\/[^/]+(?:\/channels\/[^/]+)?$/.test(write.path) && result) {
      scopeDeleted((result as ScopeDeleteReceipt).scope);
      return;
    }
    invalidate("reset");
  }

  function channelTool(key: Panel, inMenu = false) {
    const count = key === "decisions" ? channelDecisions.length : 0;
    return <button key={key} type="button" aria-controls="channel-context" aria-label={channelPanels[key]} title={channelPanels[key]}
      className={inMenu ? "channel-tool" : key === "history" ? "channel-search" : "icon-button"}
      aria-expanded={panel === key} onClick={() => {
        if (moreTools.current) moreTools.current.open = false;
        setPolicyPreview(undefined);
        if (key === "tasks") setFocusedTask(undefined);
        setPanel(panel === key && !inMenu ? undefined : key);
        setPane("chat");
      }}>
      <Icon name={key === "history" ? "search" : key} size={inMenu ? 18 : 20} />
      {inMenu && channelPanels[key]}
      {key === "history" && <span>搜索 #{channel?.name}</span>}
      {count > 0 && <span className="notification-count">{count}</span>}
    </button>;
  }

  const globalItems: { id: GlobalPage; label: string; reminder?: string }[] = [
    { id: "inbox", label: "待我决定", reminder: unresolved?.length ? String(unresolved.length) : undefined },
    ...(Operations ? Object.entries(globalOperations).map(([id, label]) => ({ id: id as keyof typeof globalOperations, label })) : []),
    { id: "profiles", label: "预设模板" },
    { id: "journal", label: "待确认", reminder: queued ? String(queued) : undefined },
  ];

  const operations = Operations && (page && page in globalOperations ? page as OperationsSection : scopedPage);
  const operationPanel = Operations && operations ? <Operations key={`${operations}:${page ? "" : path}`} section={operations}
    scope={page ? undefined : scope}
    terminalLocation={operations === "terminal" ? [project?.name, channel?.name].filter(Boolean).join(" / ") : undefined}
    members={page ? emptyMembers : members.data ?? emptyMembers}
    focusedTask={operations === "tasks" ? focusedTask : undefined}
    onDiscussTask={path && operations === "tasks" && !scopeArchived ? task => {
      setTaskReference({ path, task, ticket: ++ticket.current });
      setPanel(undefined);
      setPane("chat");
    } : undefined}
    focusedDecision={operations === "policy" ? policyPreview : undefined}
    previewDecision={operations === "policy" && policyPreview ? channelDecisions.find(item => item.id === policyPreview) : undefined}
    onDecisionChange={refreshDecisions}
    revision={operationEvents[operations].reduce((total, type) => total + revision(type, page || type === "agent_profile" || type === "provider" ? undefined : scope), 0)}
    request={request} closeLabel={scopedPage ? "关闭详情" : undefined}
    onClose={() => { setPage(undefined); setPanel(undefined); }}
    onAttachToChat={path && !page && !scopeArchived ? markdown => {
      setAttachment({ path, ticket: ++ticket.current, markdown });
      setPanel(undefined);
      setPane("chat");
    } : undefined}
    onMessageJump={origin => navigate(origin.project_id, origin.channel_id, origin.message_id)} /> : null;

  return <AppShell pane={pane} navigation={globalItems} narrow={mobile} pageId={page} contextId={path ? panel : undefined}
    title={project?.name ?? workspace.data?.name ?? "工作区"} status={status}
    contextLabel={scopedPage ? channelOperations[scopedPage] : undefined}
    onNavigate={id => { setInboxFocus(undefined); setPage(id as GlobalPage); setPanel(undefined); }} onList={() => showWorkspace("list")} onChat={() => showWorkspace("chat")}
    projects={<ProjectTree onWorkspace={() => { setInboxFocus(undefined); setPage("inbox"); }}
      onMembers={path ? () => { setPanel("members"); setPane("chat"); } : undefined} workspace={workspace.data?.name} projects={availableProjects} channels={availableChannels}
      projectId={projectId} channelId={channelId} error={projects.error || channels.error || workspace.error}
      onProject={id => navigate(id)} onChannel={(project, channel) => navigate(project, channel)} onMutation={invalidate} onDeleted={scopeDeleted} />}
    page={page === "inbox" ? <Inbox items={unresolved} error={decisions.error} revision={decisionRevision}
      focused={inboxFocus} onOrigin={reopenDecision} onAnswer={refreshDecisions} /> :
      page === "profiles" ? <Profiles profiles={profiles.data} providers={providers.data ?? []} error={profiles.error} onMutation={() => invalidate("agent_profile")} /> :
      page === "journal" ? <Journal onRetry={onRecovered} /> : page ? operationPanel : null}
    notice={page !== "inbox" && reminder.items.length > 0 ? <section className="ws-decision-notice" aria-label="待决提醒">
      <p role="status">有 {reminder.items.length} 项新的待决事项</p>
      <div className="button-row">
        <button type="button" onClick={() => { setInboxFocus(reminder.items[0].id); setPage("inbox"); }}>查看新待决</button>
        <button type="button" className="icon-button" aria-label="关闭待决提醒" title="关闭待决提醒" onClick={reminder.dismiss}><Icon name="close" size={15} /></button>
      </div>
    </section> : null}
    chat={<>
      <header className="im-chat-header">
        {mobile && <button type="button" className="icon-button" aria-label="项目" onClick={() => showWorkspace("list")}><Icon name="back" /></button>}
        <div className="im-chat-summary">
          <Icon name="hash" size={22} />
          <h2 title={channel?.name}>{channel?.name ?? (projectId ? "项目频道" : "聊天")}</h2>
          {channel?.description && <p title={channel.description}>{channel.description}</p>}
        </div>
        {path && <nav className="channel-nav" aria-label="频道工具">
          {Operations && channelTool("tasks")}
          {channelTool("decisions")}
          {channelTool("members")}
          {channelTool("history")}
          {Operations && <details className="channel-more" ref={moreTools} onBlur={event => {
            if (!event.currentTarget.contains(event.relatedTarget)) event.currentTarget.open = false;
          }} onKeyDown={event => {
            if (event.key !== "Escape" || !event.currentTarget.open) return;
            event.stopPropagation();
            event.currentTarget.open = false;
            event.currentTarget.querySelector("summary")?.focus();
          }}>
            <summary title="更多" aria-label="更多"><Icon name="more" />更多</summary>
            <div className="channel-tool-groups">
              {channelToolGroups.map(group => <section key={group.label} aria-label={group.label}>
                <h3>{group.label}</h3>
                <div>{group.tools.map(tool => channelTool(tool, true))}</div>
              </section>)}
            </div>
          </details>}
        </nav>}
      </header>
      {status === "offline" && <div className="connection-warning" role="status">连接中断，正在重连</div>}
      {path ? <Chat key={path} path={path} channelName={channel?.name} readOnly={scopeArchived} members={members.data ?? emptyMembers}
        messageRevision={revision("message", scope) + revision("delivery", scope) + revision("turn", scope)}
        visible={!page && (!mobile || (pane === "chat" && !panel))} jump={jump?.path === path ? jump : undefined}
        mention={mention?.path === path ? mention : undefined} attachment={attachment?.path === path ? attachment : undefined}
        taskReference={taskReference?.path === path ? taskReference : undefined}
        onTaskReferenced={ticket => setTaskReference(current => current?.ticket === ticket ? undefined : current)}
        onOpenTask={id => { setFocusedTask(id); setPanel("tasks"); }}
        onAttached={ticket => setAttachment(current => current?.ticket === ticket ? undefined : current)}
        uploads={chatUploads.uploads.filter(entry => entry.path === path)} onUpload={files => chatUploads.add(path, files)}
        onRetryUpload={entry => void chatUploads.retry(entry)} onRemoveUpload={chatUploads.remove}
        activity={activity} activityFresh={activityFresh}
        decisionsByMessage={decisionsByMessage} onDecision={decision => {
          if (Operations && decision.kind === "authorization" && decision.question.action === "authorize_work") openAuthorization(decision);
          else reopenDecision(decision);
        }} onSent={sendResult} /> :
        <div className="channel-empty">
          <Icon name={project ? "hash" : "folder"} size={38} />
          <h2>{project?.name ?? workspace.data?.name ?? "协作工作台"}</h2>
          <p>{projects.error || channels.error || (project ? channels.data ? "创建频道，开始项目讨论。" : "正在加载频道…" :
            projects.data ? "在左侧新建项目或打开已有文件夹。" : "正在加载工作台…")}</p>
        </div>}
    </>}
    context={scopedPage ? operationPanel : contextPanel && path ? <>
      <header className="im-context-header">
        <Icon name={contextPanel === "history" ? "search" : contextPanel} />
        <h2>{contextPanels[contextPanel]}</h2>
        <button className="icon-button" aria-label="关闭详情" title="关闭详情" onClick={() => setPanel(undefined)}><Icon name="close" /></button>
      </header>
      <div className="im-context-body" key={`${path}:${panel}`}>
        {panel === "members" ? <Members path={path} members={members.data ?? emptyMembers} error={members.error} profiles={profiles.data ?? []}
          providers={providers.data ?? []} onMention={id => {
            setMention({ path, id, ticket: ++ticket.current }); setPanel(undefined);
          }} onMutation={() => { invalidate("member"); invalidate("decision"); }} /> :
          panel === "history" ? <HistorySearch path={path} members={members.data} channelName={channel?.name} revision={revision("message", scope)} onJump={channelJump} /> :
          panel === "decisions" ? <div className="ws-stack">
            {decisions.error && <p role="alert">{decisions.error}</p>}
            {decisions.data && !channelDecisions.length && <p className="muted">本频道暂无待决事项</p>}
            {channelDecisions.map(decision => <DecisionCard key={`${decision.id}:${decision.version}`} decision={decision} members={members.data} focused={focusedDecision === decision.id} onAnswer={refreshDecisions} />)}
          </div> : null}
      </div>
    </> : undefined}
  />;
}
