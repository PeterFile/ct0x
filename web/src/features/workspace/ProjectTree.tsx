import { sectionTitle, t } from "../../i18n/workspace";
import { byLocale } from "../../i18n";
import { useOpenArtifacts } from "../artifacts/ArtifactNavigation";
import "./project-tree.css";
import { createPortal } from "react-dom";
import { useLayoutEffect, useSyncExternalStore, useImperativeHandle, type ReactNode, type Ref, useEffect, useId, useMemo, useReducer, useRef, useState } from "react";
import type { FormEvent } from "react";
import { api, channelPath, checkRemoteWrite, errorText, pendingWrites, projectPath, readLocal, request, subscribeJournal, unconfirmedWrites } from "../../api/client";
import type { Channel, ChannelInput, BotConversation, ConversationIndex, Decision, DirectChat, Project, ProjectInput, Scope } from "../../api/types";
import { ScopeSettings, type Settings } from "./ScopeSettings";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Icon } from "../../Icon";
import { ContextMenu } from "../../ui/ContextMenu";
import { DialogSurface, useDialogEntry } from "../../ui/Dialog";
import { Input } from "../../ui/Input";
import { formatShortTime } from "../../ui/format";
import { draftChanged, draftPresenceChanged, draftStorageKey, emptyDraft, hasChatDraft } from "../chat/draft";
import type { InboxSummary } from "../inbox/inboxData";
import { DirectoryField } from "../directories/DirectoryField";
import { BotPortrait, type BotTarget } from "../members/Bots";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { ConversationGroup, ConversationSearch, conversationRows, type ConversationRow } from "./Conversations";
import type { DirectList } from "./DirectChats";


type Props = {
  manageChannel?: Ref<(channel: Channel) => void>;
  workspace?: string;
  onCollapse?: () => void;
  decisions?: Decision[];
  inbox?: InboxSummary;
  hasTaskDraft?: (path: string) => boolean;
  quickCreate?: ReactNode;
  onBotTarget?: (target: BotTarget) => void;
  botVisit?: number;
  leaveBot?: (action: () => void) => void;
  notifications?: ReactNode;
  direct?: DirectList;
  onOpenMembers?: () => void;
  projects?: Project[];
  conversations?: ConversationIndex;
  conversationError?: string;
  removedScopes?: ReadonlySet<string>;
  projectId?: string;
  channelId?: string;
  currentSubarea?: { title: string; onSelect: () => void };
  error?: boolean;
  alerts?: ReactNode;
  onProject: (id: string) => void;
  onChannel: (projectId: string, channelId: string) => void;
  onMutation: (type: "project" | "channel" | "bot") => void;
  onDeleted: (scope: Scope) => void;
};

type ChannelMenu = {
  channel: Channel;
  path: string;
  parentArchived: boolean;
  x: number;
  y: number;
  trigger: HTMLElement | null;
};

const projectColors = ["#3b4478", "#27584a", "#6e4c2e", "#2b526e", "#523a73", "#6e364c"];

export type ProjectMark = { text: string; color: string; shape: number };

export function projectMarks(projects: Project[]) {
  const counts = new Map<string, number>();
  const ordered = [...projects].sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
  const options = ordered.map(({ id, name }) => {
    const words = name.trim().split(/\s+/u);
    const [first, ...rest] = Array.from(words.join(""));
    if (words.length > 1) rest.unshift(Array.from(words[1])[0]);
    const pairs = new Set(rest.length ? rest.map(letter => first + letter) : [first]);
    for (const pair of pairs) counts.set(pair, (counts.get(pair) ?? 0) + 1);
    return { id, pairs: [...pairs] };
  });
  const used = new Set<string>();
  const marks = new Map<string, ProjectMark>();
  for (const [index, { id, pairs }] of options.entries()) {
    const mark = pairs.find(pair => counts.get(pair) === 1) ?? pairs.find(pair => !used.has(pair)) ?? String(used.size + 1);
    used.add(mark);
    marks.set(id, { text: mark, color: projectColors[index % projectColors.length], shape: 0 });
  }
  return marks;
}

function channelLocation(channel: Channel) {
  return channelPath({ project_id: channel.project_id, channel_id: channel.id });
}

const weekday = byLocale(locale => new Intl.DateTimeFormat(locale, { weekday: "short" }));

function botMessageTime(iso?: string) {
  if (!iso) return null;
  const date = new Date(iso);
  if (!Number.isFinite(date.getTime())) return null;
  const days = Math.round((new Date().setHours(0, 0, 0, 0) - date.setHours(0, 0, 0, 0)) / 86400000);
  const label = days === 0 ? formatShortTime(iso) : days === 1 ? t("昨天") :
    days > 1 && days < 7 ? weekday().format(date) : `${date.getMonth() + 1}/${date.getDate()}`;
  return <time dateTime={iso}>{label}</time>;
}

function BotRow({ bot, time, unread, current, disabled, onOpen, onBotTarget, onPrimary }: {
  bot: BotConversation; time?: string; unread: number; current?: string; disabled: boolean;
  onOpen: (bot: BotConversation) => void; onBotTarget?: Props["onBotTarget"]; onPrimary?: (bot: BotConversation) => void;
}) {
  const [menu, setMenu] = useState<{ x: number; y: number; anchor: HTMLButtonElement }>();
  const selected = !!bot.primary_chat_id && bot.primary_chat_id === current;
  const details = bot.primary_unavailable ? [t("主会话暂不可用")] : [unread && t("{0} 条未读", unread), bot.last_message];
  function toggle(anchor: HTMLButtonElement) {
    const rect = anchor.getBoundingClientRect();
    setMenu(menu ? undefined : { anchor, x: rect.left, y: rect.bottom });
  }
  return <div className="tree-scope-row tree-bot-row" data-selected={selected} data-menu-open={!!menu}>
    <Button variant="link" className="tree-bot" aria-label={bot.name}
      aria-current={selected ? "page" : undefined}
      aria-description={[bot.primary && t("主 Bot"), ...details].filter(Boolean).join(t("，")) || undefined}
      data-unread={unread > 0 || undefined} disabled={disabled} onClick={() => {
        setMenu(undefined);
        onOpen(bot);
      }}
      onContextMenu={event => {
        if (!onBotTarget || disabled) return;
        event.preventDefault();
        setMenu({ anchor: event.currentTarget, x: event.clientX, y: event.clientY });
      }}
      onKeyDown={event => {
        if (!onBotTarget || event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10")) return;
        event.preventDefault();
        toggle(event.currentTarget);
      }}>
      <span className="tree-bot-avatar"><BotPortrait bot={bot} size={56} /></span>
      <span className="tree-bot-copy">
        <span>{bot.primary && <Icon name="star" className="tree-primary-star" size={13} />}{bot.name}</span>
        {botMessageTime(time)}
        {bot.last_message && <small>{bot.last_message}</small>}
      </span>
    </Button>
    {onBotTarget && <Button variant="icon" className="channel-settings" aria-label={t("管理 {0}", bot.name)} data-tip={t("管理")}
      aria-haspopup="menu" aria-expanded={!!menu} disabled={disabled} onClick={event => toggle(event.currentTarget)}>
      <Icon name="more" size={16} />
    </Button>}
    {menu && onBotTarget && <ContextMenu {...menu} label={t("管理 {0}", bot.name)} groups={[[
      { id: "edit", icon: "edit", label: t("编辑 Bot"), onSelect: () => onBotTarget({ kind: "edit", id: bot.id }) },
      { id: "documents", icon: "file", label: t("Bot 文档"), onSelect: () => onBotTarget({ kind: "documents", id: bot.id }) },
      { id: "log", icon: "journal", label: t("工作日志"), onSelect: () => onBotTarget({ kind: "log", id: bot.id }) },
      { id: "primary", icon: "star", label: bot.primary ? t("主 Bot") : t("设为主 Bot"),
        disabled: bot.primary || !onPrimary, onSelect: () => onPrimary?.(bot) },
    ]]} onClose={reason => {
      setMenu(undefined);
      if (reason !== "dismiss") menu.anchor.focus({ preventScroll: true });
    }} />}
  </div>;
}

const projectsPath = api + "/projects";

function PendingProject({ onCreated }: { onCreated: () => void }) {
  const key = useSyncExternalStore(subscribeJournal, () => unconfirmedWrites().find(write => write.method === "POST" && write.path === projectsPath)?.key);
  const [checking, setChecking] = useState(false);
  const [failure, setFailure] = useState("");
  if (!key) return null;

  async function check() {
    const original = unconfirmedWrites().find(write => write.key === key && write.method === "POST" && write.path === projectsPath);
    if (checking || !original) return;
    setChecking(true);
    setFailure("");
    try {
      if (await checkRemoteWrite(original, new AbortController().signal)) onCreated();
      else setFailure(t("原请求已变化，请重新核对本浏览器的暂存记录。"));
    } catch {
      setFailure(t("无法确认原操作，请检查连接和访问权限。"));
    } finally {
      setChecking(false);
    }
  }

  return <AlertBanner className="tree-notice" size="sm" variant="warning" title={t("正在确认创建结果。可在收件箱查看原操作。")}
    action={{ label: t("查看结果"), disabled: checking, onClick: () => void check() }}>{failure}</AlertBanner>;
}

export function ProjectTree({ manageChannel, workspace, onCollapse, decisions, inbox, hasTaskDraft, quickCreate, notifications, direct, onOpenMembers, projects, conversations, conversationError, removedScopes, projectId, channelId, currentSubarea, error,
  botVisit, onBotTarget, leaveBot = action => action(),
  onProject, onChannel, onMutation, onDeleted, alerts }: Props) {
  const openArtifacts = useOpenArtifacts();
  const counts = useMemo(() => {
    const result = new Map<string, number>();
    for (const item of decisions ?? []) {
      if (!item.channel_id) continue;
      const key = channelPath({ project_id: item.project_id, channel_id: item.channel_id });
      result.set(key, (result.get(key) ?? 0) + 1);
    }
    return result;
  }, [decisions]);
  const [draftRevision, refreshDrafts] = useReducer(n => n + 1, 0);
  useEffect(() => {
    const onStorage = (event: StorageEvent) => {
      if (!event.key || event.key.startsWith(draftStorageKey(""))) refreshDrafts();
    };
    window.addEventListener("storage", onStorage);
    window.addEventListener(draftPresenceChanged, refreshDrafts);
    window.addEventListener(draftChanged, refreshDrafts);
    return () => {
      window.removeEventListener("storage", onStorage);
      window.removeEventListener(draftPresenceChanged, refreshDrafts);
      window.removeEventListener(draftChanged, refreshDrafts);
    };
  }, []);
  const { active, grouped } = useMemo(() => conversationRows(conversations, projects, direct?.chats, removedScopes),
    [conversations, projects, direct?.chats, removedScopes]);
  const chatDrafts = useMemo(() => new Set(active.filter(row => hasChatDraft(readLocal(draftStorageKey(row.path), emptyDraft)))
    .map(row => row.path)), [active, draftRevision]);
  const [view, setView] = useState<"chats" | "bots" | "projects" | "all">(botVisit ? "bots" : "chats");
  useLayoutEffect(() => {
    if (botVisit) setView("bots");
  }, [botVisit]);
  const [recentLimit, setRecentLimit] = useState(5);
  const [collapsed, setCollapsed] = useState({ pinned: false, recent: false });
  const [projectOpen, setProjectOpen] = useState<Record<string, boolean>>({});
  const [archiveOpen, setArchiveOpen] = useState<Record<string, boolean>>({});
  const [archivedProjectsOpen, setArchivedProjectsOpen] = useState(false);
  const emptyProjects = !error && projects?.every(p => p.unassigned);
  const nav = useRef<HTMLElement>(null);
  const activeView = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef<string | null>(null);
  const [savingPin, setSavingPin] = useState(false);
  const [openingBot, setOpeningBot] = useState(false);
  const [savingPrimary, setSavingPrimary] = useState(false);
  const bots = conversations?.bots ?? [];
  const botRows = useMemo(() => {
    if (view !== "bots" || !conversations) return [];
    const times = new Map<string, string>();
    for (const item of conversations.items) {
      if (item.direct_chat_id && item.last_message_at) times.set(item.direct_chat_id, item.last_message_at);
    }
    const unread = new Map(direct?.chats?.map(chat => [chat.id, chat.unread]));
    return conversations.bots.map(bot => ({
      bot,
      time: bot.primary_chat_id && times.get(bot.primary_chat_id),
      unread: bot.primary_chat_id ? unread.get(bot.primary_chat_id) ?? 0 : 0,
    }));
  }, [view, conversations, direct?.chats]);
  const loading = !conversations || !projects || !!direct && !direct.chats;
  const failed = conversationError || direct?.error || (error ? t("部分项目或频道暂时无法读取") : undefined);
  const modal = useRef<HTMLDialogElement>(null);
  const current = projects?.find(item => item.id === projectId);
  const [creation, setCreation, formKey] = useDialogEntry<{ form: "folder" | "project" | "channel"; channelProject?: Project; origin?: string }>();
  const { form, channelProject, origin } = creation ?? {};
  const [createTrigger, setCreateTrigger] = useState<HTMLElement>();
  const [settings, setSettings, settingsKey] = useDialogEntry<Settings>();
  const [rootPath, setRootPath] = useState("");
  const nameField = useRef<HTMLInputElement>(null);
  const [invalidName, setInvalidName] = useState(false);
  const nameErrorId = useId();
  const [discard, setDiscard] = useState(false);
  const [failure, setFailure] = useState("");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [channelMenu, setChannelMenu] = useState<ChannelMenu | null>(null);
  const [menuError, setMenuError] = useState("");

  useEffect(() => {
    setChannelMenu(null);
    setMenuError("");
  }, [projectId]);

  const currentGroup = current?.unassigned ? "" : projectId;
  const currentArchived = grouped.get(currentGroup ?? "")?.some(row => row.channel?.id === channelId && row.channel?.archived_at);
  useEffect(() => {
    if (currentGroup != null) {
      setProjectOpen(previous => ({ ...previous, [currentGroup]: true }));
      if (currentArchived) setArchiveOpen(previous => ({ ...previous, [currentGroup]: true }));
    }
    if (current?.archived_at) setArchivedProjectsOpen(true);
  }, [currentGroup, channelId, currentArchived, current?.archived_at]);

  useLayoutEffect(() => {
    const selector = restoreFocus.current;
    if (!selector) return;
    restoreFocus.current = null;
    const node = nav.current?.querySelector<HTMLElement>(selector) ?? activeView.current;
    node?.focus();
  }, [view, recentLimit]);

  useEffect(() => {
    if (!discard && modal.current?.open) nameField.current?.focus();
  }, [formKey, discard]);

  function closeModal() {
    if (busy) return;
    if (discard) return setDiscard(false);
    if (form && nameField.current?.form) {
      const values = new FormData(nameField.current.form);
      if (values.get("name") || values.get("description") || rootPath) return setDiscard(true);
    }
    setCreateTrigger(undefined);
  }

  function requireName() {
    setInvalidName(true);
    setFailure("");
    nameField.current?.focus();
  }

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!modal.current?.open || busy || !form || discard) return;
    const data = new FormData(event.currentTarget);
    const name = String(data.get("name") ?? "").trim();
    const description = String(data.get("description") ?? "").trim() || undefined;
    if (!name) return requireName();
    setFailure("");
    setBusy(true);
    try {
      if (form === "channel") {
        if (origin !== projectId || !channelProject || !projects?.some(item => item.id === channelProject.id && !item.archived_at && !item.unassigned)) {
          return setFailure(t("原项目已变更或不可用，请关闭后重新选择项目。"));
        }
        const body: ChannelInput = { name, description };
        const channel = await request<Channel>(`${projectPath(channelProject.id)}/channels`, { method: "POST", body });
        onMutation("channel");
        onChannel(channelProject.id, channel.id);
      } else {
        const root_path = form === "folder" ? rootPath : undefined;
        if (form === "folder" && !root_path) return setFailure(t("请选择本机目录。"));
        const body: ProjectInput = { name, description, root_path, create_default_channel: true };
        if (pendingWrites().some(write => write.method === "POST" && write.path === projectsPath && (write.body as ProjectInput)?.name === name)) {
          return setFailure(t("存在同名项目的待确认请求。请先在收件箱查看结果。"));
        }
        const project = await request<Project>(projectsPath, { method: "POST", body });
        onMutation("project");
        if (project.default_channel_id) onChannel(project.id, project.default_channel_id);
        else onProject(project.id);
      }
      setCreateTrigger(undefined);
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  function clearMenu() {
    setNotice("");
    setMenuError("");
    setChannelMenu(null);
  }

  function show(next: NonNullable<typeof form>, trigger: HTMLElement, project?: Project) {
    clearMenu();
    setInvalidName(false);
    setDiscard(false);
    setFailure("");
    setRootPath("");
    setSettings(undefined);
    setCreation({ form: next, channelProject: project, origin: projectId });
    setCreateTrigger(trigger);
  }

  useImperativeHandle(manageChannel, () => channel => {
    if (!busy) manage({ type: "channel", target: channel, path: channelLocation(channel), parentArchived: !!current?.archived_at });
  });

  function manage(next: Settings) {
    clearMenu();
    setCreateTrigger(undefined);
    setSettings(next);
  }

  async function archiveChannel(menu: ChannelMenu) {
    if (busy || menu.parentArchived) return;
    const archived = !menu.channel.archived_at;
    setBusy(true);
    setMenuError("");
    try {
      await request<Channel>(menu.path, { method: "PATCH", body: { archived } });
      onMutation("channel");
    } catch (error) {
      setMenuError(t("{0}频道「{1}」失败：{2}", archived ? t("归档") : t("恢复"), menu.channel.name, errorText(error)));
    } finally {
      setBusy(false);
    }
  }

  function openRow(row: ConversationRow) {
    if (row.channel) onChannel(row.channel.project_id, row.channel.id);
    else direct?.open(row.chat.id);
  }

  function openBot(bot: BotConversation) {
    if (!direct || openingBot) return;
    if (bot.primary_unavailable) return setMenuError(t("主会话所属项目暂不可用，请先检查项目状态。"));
    setMenuError("");
    leaveBot(async () => {
      if (bot.primary_chat_id) return direct.open(bot.primary_chat_id);
      setOpeningBot(true);
      try {
        const chat = await request<DirectChat>(`${api}/bots/${encodeURIComponent(bot.id)}/primary-chat`, { method: "POST", body: {} });
        direct.refresh();
        direct.open(chat.id);
      } catch (error) {
        setMenuError(t("打开主会话失败：{0}", errorText(error)));
      } finally {
        setOpeningBot(false);
      }
    });
  }

  async function setPrimary(bot: BotConversation) {
    if (savingPrimary || bot.primary) return;
    setSavingPrimary(true);
    setMenuError("");
    try {
      await request(`${api}/bots/${encodeURIComponent(bot.id)}/primary`, { method: "PUT", body: {} });
      onMutation("bot");
    } catch (error) {
      setMenuError(t("设置主 Bot 失败：{0}", errorText(error)));
    } finally {
      setSavingPrimary(false);
    }
  }

  async function togglePin(row: ConversationRow) {
    if (savingPin) return;
    setSavingPin(true);
    setMenuError("");
    const target = row.channel ? { project_id: row.channel.project_id, channel_id: row.channel.id } : { direct_chat_id: row.chat.id };
    try {
      await request(api + "/conversations/pin", { method: "PUT", body: { ...target, pinned: !row.pinned } });
      if (row.channel) onMutation("channel");
      else direct?.refresh();
    } catch (error) {
      setMenuError(t("更改置顶状态失败：{0}", errorText(error)));
    } finally {
      setSavingPin(false);
    }
  }

  function renderRow(row: ConversationRow) {
    const { channel, project, chat, path, pinned } = row;
    const name = channel ? channel.name : chat.title;
    const count = counts.get(path) ?? 0;
    const unread = chat ? chat.unread : inbox?.channelUnread.get(path) ?? 0;
    const chatDraft = chatDrafts.has(path);
    const taskDraft = !!channel && hasTaskDraft?.(path);
    const archived = !!(project?.archived_at || channel?.archived_at);
    const readOnly = chat?.read_only || chat?.handoff;
    const description = [chat?.bot_name, channel?.bot_group ? t("Bot 群聊") : chat?.project_name || (view !== "projects" && project?.name), readOnly && t("只读"),
      archived && t("已归档"), unread && t("{0} 条未读", unread), count && t("{0} 项待决", count), chatDraft && t("聊天草稿"), taskDraft && t("任务草稿")].filter(Boolean).join(t("，"));
    const selected = channel ? projectId === channel.project_id && channelId === channel.id : direct?.current === chat.id;
    const child = channel && selected ? currentSubarea : undefined;
    function openMenu(trigger: HTMLElement | null, x: number, y: number) {
      if (!channel) return;
      setMenuError("");
      setChannelMenu({ channel, path, parentArchived: !!project?.archived_at, x, y, trigger });
    }
    return <div className="tree-entry" key={path}>
      <div className="tree-scope-row" data-selected={selected && !child}
        data-pending={count > 0} data-unread={unread > 0 || undefined} data-menu-open={channelMenu?.path === path || undefined}
        onContextMenu={channel && (event => {
          event.preventDefault();
          openMenu(event.currentTarget.querySelector<HTMLElement>(".tree-channel"), event.clientX, event.clientY);
        })}>
        <button type="button" className="tree-channel" aria-current={selected && !child ? "page" : undefined}
          aria-label={chat ? `${chat.branch ? t("分支") : t("私聊")} ${name}` : name} aria-description={description || undefined}
          data-branch={!!chat?.branch || undefined}
          onKeyDown={event => {
            if (!channel || event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10")) return;
            event.preventDefault();
            const rect = event.currentTarget.getBoundingClientRect();
            openMenu(event.currentTarget, rect.left + 16, rect.bottom);
          }}
          onClick={() => openRow(row)}>
          {channel?.bot_group && <Icon name="members" size={15} />}
          <span className="tree-title">{name}</span>
          {archived && <Icon name="archive" size={13} />}
          {chat?.branch && <small>{t("分支")}</small>}
          {readOnly && <small>{t("只读")}</small>}
          {(chatDraft || taskDraft) && <small className="channel-draft">{t("草稿")}</small>}
          {unread > 0 && <small className="inbox-unread">{t("未读 {0}", unread)}</small>}
          {count > 0 && <small className="notification-count">{t("待答 {0}", count)}</small>}
        </button>
        {!archived && <Button variant="icon" className="channel-settings" disabled={savingPin}
          aria-label={`${pinned ? t("取消置顶") : t("置顶")} ${name}`} data-tip={pinned ? t("取消") : t("置顶")}
          onClick={() => void togglePin(row)}><Icon name={pinned ? "pinOff" : "pin"} size={14} /></Button>}
        {channel && <Button type="button" variant="icon" className="channel-settings" disabled={busy} aria-label={t("管理频道 {0}", name)} data-tip={t("设置")}
          onClick={event => manage({ type: "channel", target: channel, path, parentArchived: !!project.archived_at, trigger: event.currentTarget })}>
          <Icon name="settings" size={15} />
        </Button>}
      </div>
      {child && <button type="button" className="tree-subarea" aria-current="page" onClick={child.onSelect}
        aria-label={t("子区 {0}", child.title)}><span>{child.title}</span></button>}
    </div>;
  }

  function renderProject(project?: Project) {
    const id = project?.id ?? "";
    const label = project?.name ?? t("未归属项目");
    const selected = currentGroup === id;
    const expanded = projectOpen[id] ?? selected;
    const unread = inbox?.projects.get(id);
    const rows = grouped.get(id) ?? [];
    const channels = rows.filter(row => !row.channel?.archived_at);
    const archived = rows.filter(row => row.channel?.archived_at);
    const firstChannel = project && expanded && !project.archived_at && !failed && !!conversations && !rows.length;
    const showCount = !expanded || !conversations || !!failed || inbox?.channels.some(source =>
      source.project_id === id && !!source.unread && !channels.some(row => row.channel?.id === source.channel_id));
    return <ConversationGroup key={id} label={label} icon={project?.archived_at ? "archive" : "folder"} expanded={expanded} current={selected}
      count={unread} showCount={showCount} onToggle={() => setProjectOpen(previous => ({ ...previous, [id]: !expanded }))}
      actions={project && <>
        {!project.archived_at && openArtifacts && <Button variant="icon" aria-label={t("查看「{0}」的产物", label)} data-tip={t("产物")}
          aria-haspopup="dialog" onClick={event => openArtifacts({ project_id: id }, event.currentTarget)}>
          <Icon name="file" size={15} />
        </Button>}
        {!project.archived_at && !firstChannel && <Button type="button" variant="icon" aria-label={t("在「{0}」中新建频道", label)} data-tip={t("新频道")}
          onClick={event => show("channel", event.currentTarget, project)}><Icon name="plus" size={15} /></Button>}
        <Button type="button" variant="icon" disabled={busy} aria-label={t("管理项目 {0}", label)} data-tip={t("设置")}
          onClick={event => manage({ type: "project", target: project, path: projectPath(id), trigger: event.currentTarget })}>
          <Icon name="settings" size={15} />
        </Button>
      </>}>
      {channels.length > 0 && <div className="tree-guide">{channels.map(renderRow)}</div>}
      {firstChannel && <Button type="button" variant="secondary" className="empty-create" onClick={event => show("channel", event.currentTarget, project)}>{t("创建第一个频道")}</Button>}
      {archived.length > 0 && <Disclosure variant="plain" className="tree-archive" open={!!archiveOpen[id]}
        onOpenChange={open => setArchiveOpen(previous => ({ ...previous, [id]: open }))} chevron={false}
        label={<>{t("已归档频道")}<Icon name="down" size={13} /></>}>
        <div className="tree-guide">{archived.map(renderRow)}</div>
      </Disclosure>}
    </ConversationGroup>;
  }

  const activeProjects = projects?.filter(project => !project.archived_at && !project.unassigned) ?? [];
  const archivedProjects = projects?.filter(project => project.archived_at && !project.unassigned) ?? [];
  const pinned = active.filter(item => item.pinned);
  const recent = active.filter(item => !item.pinned);
  const drill = view === "projects" || view === "all";

  function openDrill(target: "projects" | "all") {
    restoreFocus.current = ".tree-back";
    setView(target);
  }

  function renderGroup(kind: "pinned" | "recent", rows: ConversationRow[]) {
    const more = kind === "recent" && recent.length > recentLimit;
    const entries = kind === "recent" ? rows.slice(0, recentLimit) : rows;
    return <ConversationGroup label={kind === "recent" ? t("最近会话") : sectionTitle("置顶")} icon={kind === "recent" ? "journal" : "pin"}
      expanded={!collapsed[kind]} onToggle={() => setCollapsed(previous => ({ ...previous, [kind]: !previous[kind] }))}>
      {entries.length ? <div className="tree-guide">{entries.map(renderRow)}</div> : !loading && !failed &&
        <EmptyState compact announce={false} className="tree-empty" title={t("暂无最近会话")} />}
      {more && <Button variant="link" className="tree-more" onClick={() => {
        if (recentLimit === 10) return openDrill("all");
        restoreFocus.current = ".tree-group:last-of-type .tree-entry:nth-child(6) .tree-channel";
        setRecentLimit(10);
      }}><Icon name={recentLimit === 5 ? "down" : "sessions"} size={14} />{recentLimit === 5 ? t("展开") : t("查看全部会话")}</Button>}
    </ConversationGroup>;
  }

  const modalTitle = form ? (form === "channel" ? t("在「{0}」中新建频道", channelProject?.name ?? t("当前项目")) : form === "folder" ? t("从文件夹新建项目") : t("新建空白项目"))
    : "";
  return <>
    <div className="sidebar-frame">
      <div className="sidebar-header">
        <span className="workspace-logo" aria-hidden="true">ct0x</span>
        <h1 tabIndex={0}>{workspace ?? t("协作工作台")}</h1>
        {onCollapse && <Button variant="icon" className="sidebar-toggle" aria-controls="project-list" aria-label={t("折叠侧栏")} data-tip={t("折叠")} onClick={onCollapse}>
          <Icon name="panelLeftClose" size={16} />
        </Button>}
      </div>
      <nav className="ws-notifications" aria-label={t("工作区通知")}>
        {view === "bots" && onBotTarget ? <div className="quick-channel-row">
          <Button variant="link" className="notification-button" disabled={openingBot} onClick={() => onBotTarget({ kind: "new" })}>
            <Icon name="plus" size={15} />{t("新建 Bot")}
          </Button>
          <Button variant="icon" aria-label={t("从模板创建")} data-tip={t("模板")} disabled={openingBot}
            onClick={() => onBotTarget({ kind: "copy" })}><Icon name="down" size={14} /></Button>
        </div> : quickCreate}
        <ConversationSearch projects={projects} rows={active} bots={bots} error={failed} loading={loading}
          onProject={id => leaveBot(() => {
            if (view !== "projects") openDrill("projects");
            setProjectOpen(previous => ({ ...previous, [id]: true }));
            onProject(id);
          })} onOpen={row => leaveBot(() => openRow(row))} onBot={openBot} />
        {notifications}
      </nav>
      <nav ref={nav} tabIndex={-1} aria-label={t("项目与频道")} className="project-tree channel-list">
        {alerts}
        <PendingProject onCreated={() => onMutation("project")} />
        {notice && <AlertBanner className="tree-notice" size="sm" title={notice} icon={false}
          dismissible dismissLabel={t("关闭删除结果")} onOpenChange={() => setNotice("")} />}
        {menuError && <AlertBanner className="tree-notice" size="sm" variant="danger" title={menuError} icon={false}
          dismissible dismissLabel={t("关闭错误提示")} onOpenChange={() => setMenuError("")} />}
        {conversationError && <AlertBanner size="sm" variant="danger" title={t("会话读取失败，{0}", conversationError)}
          action={{ label: t("重新读取会话"), onClick: () => { nav.current?.focus(); onMutation("channel"); } }} />}
        {direct?.error && <AlertBanner size="sm" variant="danger" title={t("私聊读取失败，{0}", direct.error)}
          action={{ label: t("重新读取私聊"), onClick: () => { nav.current?.focus(); direct.refresh(); } }} />}
        {drill && <div className="tree-toolbar">
          <Button variant="link" aria-label={t("返回会话")} className="tree-back" onClick={() => {
            restoreFocus.current = view === "projects" ? ".tree-projects-link" : ".tree-more";
            setView("chats");
          }}><Icon name="back" size={16} />{view === "projects" ? sectionTitle("项目") : t("全部会话")}</Button>
          {view === "projects" && !emptyProjects && <div className="sidebar-header-actions">
            <Button type="button" variant="icon" aria-label={t("新建项目")} data-tip={t("新项目")} onClick={event => show("project", event.currentTarget)}><Icon name="plus" size={16} /></Button>
            <Button type="button" variant="icon" aria-label={t("打开已有文件夹")} data-tip={t("文件夹")} onClick={event => show("folder", event.currentTarget)}><Icon name="folder" size={16} /></Button>
          </div>}
        </div>}
        {loading && !failed && <p role="status">{t("正在读取会话…")}</p>}
        {view === "projects" ? <>
          {activeProjects.map(project => renderProject(project))}
          {grouped.has("") && renderProject()}
          {archivedProjects.length > 0 && <Disclosure variant="plain" className="archived-projects" open={archivedProjectsOpen}
            onOpenChange={setArchivedProjectsOpen} chevron={false}
            label={<><Icon name="down" size={13} />{t("已归档项目")}</>}>
            {archivedProjects.map(project => renderProject(project))}
          </Disclosure>}
          {emptyProjects && <EmptyState className="empty-projects" size="sm" headingAs="h2" announce={false}
            title={t("创建第一个项目")}
            primaryAction={{ label: t("创建空白项目"), onClick: event => show("project", event.currentTarget) }}
            secondaryAction={{ label: t("从文件夹创建"), onClick: event => show("folder", event.currentTarget) }} />}
        </> : view === "all" ? <>
          {active.map(renderRow)}
          {!failed && !loading && !active.length && <EmptyState compact announce={false} className="tree-empty" title={t("暂无会话")} />}
        </> : <>
          <SegmentedControl<"chats" | "bots"> label={t("会话导航")} className="tree-views" activeRef={activeView}
            value={view} onChange={next => {
              if (next === "chats" && view === "bots") leaveBot(() => setView(next));
              else setView(next);
            }} items={[{ value: "chats", label: t("会话") }, { value: "bots", label: "Bot" }]} />
          {!loading && !failed && !bots.length && onBotTarget && <Button variant="link" className="tree-first-bot"
            aria-label={t("创建第一个 Bot")} aria-description={t("它会成为工作区的主 Bot")} onClick={() => onBotTarget({ kind: "new" })}>
            <Icon name="star" size={15} className="tree-primary-star" />
            <span>{t("创建第一个 Bot")}<small>{t("它会成为工作区的主 Bot")}</small></span>
          </Button>}
          {view === "chats" ? <>
            {pinned.length > 0 && renderGroup("pinned", pinned)}
            {renderGroup("recent", recent)}
            <Button variant="link" className="tree-projects-link" onClick={() => openDrill("projects")}>
              <Icon name="folder" size={16} />{sectionTitle("项目")}<Icon name="chevronRight" size={14} />
            </Button>
          </> : <>
            {botRows.map(row => <BotRow key={row.bot.id} {...row} current={direct?.current} disabled={openingBot}
              onOpen={openBot} onBotTarget={onBotTarget} onPrimary={savingPrimary ? undefined : setPrimary} />)}
            {!loading && !failed && !bots.length && !onBotTarget && <EmptyState compact announce={false} className="tree-empty" title={t("暂无 Bot")} />}
          </>}
        </>}
      </nav>
    </div>
    {channelMenu && <ContextMenu
      key={channelMenu.channel.id}
      x={channelMenu.x}
      y={channelMenu.y}
      label={t("频道 {0} 操作", channelMenu.channel.name)}
      heading={channelMenu.channel.name}
      groups={[
        [{
          id: "settings",
          label: t("频道设置"),
          icon: "settings",
          disabled: busy,
          onSelect: () => manage({
            type: "channel",
            target: channelMenu.channel,
            path: channelMenu.path,
            trigger: channelMenu.trigger,
            parentArchived: channelMenu.parentArchived,
          }),
        }, ...(channelMenu.parentArchived ? [] : [{
          id: "archive",
          label: channelMenu.channel.archived_at ? t("恢复频道") : t("归档频道"),
          icon: "archive" as const,
          disabled: busy,
          onSelect: () => {
            void archiveChannel(channelMenu);
          },
        }])],
        [{
          id: "delete",
          label: t("删除频道"),
          icon: "trash",
          danger: true,
          disabled: busy,
          onSelect: () => {
            manage({
              type: "channel",
              target: channelMenu.channel,
              path: channelMenu.path,
              trigger: channelMenu.trigger,
              parentArchived: channelMenu.parentArchived,
              confirm: true,
            });
          },
        }],
      ]}
      onClose={reason => {
        const trigger = channelMenu.trigger;
        setChannelMenu(null);
        if (reason === "escape") trigger?.focus({ preventScroll: true });
      }}
    />}
    {createPortal(<DialogSurface className="ui-dialog tree-modal" ref={modal} aria-labelledby="tree-title" busy={busy}
      open={!!createTrigger} trigger={createTrigger} onDismiss={closeModal} onClose={createTrigger ? () => setCreateTrigger(undefined) : undefined}
      onExitComplete={() => setCreation(undefined)}>
      {form && <form className="tree-modal-form" key={formKey} onSubmit={create}>
        <header className="ui-dialog-header">
          <h2 id="tree-title">{modalTitle}</h2>
          {!discard && <Button type="button" variant="icon" className="tree-create-close" disabled={busy} aria-label={t("关闭弹窗")} onClick={closeModal}>
            <Icon name="close" size={16} /><span>{t("取消")}</span>
          </Button>}
        </header>
        <div className="ui-dialog-body ws-form" inert={discard}>
          <Input name="name" ref={nameField} required autoFocus disabled={busy}
            label={<span className="ws-field-label">{form === "channel" ? t("频道名称") : t("项目名称")}<span className="ws-required" aria-hidden="true">*</span></span>}
            validation={invalidName ? "error" : "none"} aria-describedby={invalidName ? nameErrorId : undefined}
            onInvalid={event => { event.preventDefault(); requireName(); }}
            onChange={() => setInvalidName(false)}
            placeholder={form === "channel" ? t("例如：架构评审") : t("例如：核心平台")} />
          {invalidName && <p className="tree-field-error" role="alert" id={nameErrorId}>{t("请输入名称。")}</p>}
          {form === "folder" && <DirectoryField label={t("本机目录路径")} path={rootPath} disabled={busy} onSelect={setRootPath} />}
          <Input label={<span className="ws-field-label">{t("简介（可选）")}</span>} name="description" disabled={busy} />
          {failure && <p role="alert">{failure}</p>}
        </div>
        <footer className="ui-dialog-footer">
          {discard ? <div className="tree-discard">
            <p role="alert">{t("关闭会放弃本次填写的内容。")}</p>
            <Button type="button" variant="secondary" autoFocus onClick={() => setDiscard(false)}>{t("继续填写")}</Button>
            <Button type="button" variant="destructive" onClick={() => setCreateTrigger(undefined)}>{t("放弃填写")}</Button>
          </div> : <Button type="submit" variant="primary" disabled={busy || (form === "folder" && !rootPath)}>{busy ? t("正在创建…") : t("创建")}</Button>}
        </footer>
      </form>}
    </DialogSurface>, document.body)}
    {settings && createPortal(<ScopeSettings key={settingsKey} settings={settings}
      parentArchived={settings.type === "channel" && (!!projects?.find(project => project.id === settings.target.project_id)?.archived_at || !!settings.parentArchived)}
      onOpenMembers={settings.type === "channel" && settings.target.project_id === projectId && settings.target.id === channelId ? onOpenMembers : undefined}
      onClose={() => setSettings(undefined)} onMutation={onMutation} onDeleted={scope => {
        setNotice(t("{0}已永久删除。", settings.target.name));
        onDeleted(scope);
      }} />, document.body)}
  </>;
}
