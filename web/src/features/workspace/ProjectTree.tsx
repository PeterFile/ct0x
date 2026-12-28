import "./project-tree.css";
import { createPortal } from "react-dom";
import { Fragment, useImperativeHandle, type ReactNode, type Ref, useEffect, useId, useMemo, useReducer, useRef, useState } from "react";
import type { FormEvent } from "react";
import { api, channelPath, errorText, projectPath, readLocal, request } from "../../api/client";
import type { Channel, ChannelInput, Decision, Project, ProjectInput, Scope } from "../../api/types";
import { ScopeSettings, type Settings } from "./ScopeSettings";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Icon } from "../../Icon";
import { ContextMenu } from "../../ui/ContextMenu";
import { DialogSurface, useDialogEntry } from "../../ui/Dialog";
import { Input } from "../../ui/Input";
import { draftChanged, draftPresenceChanged, draftStorageKey, emptyDraft, hasChatDraft } from "../chat/draft";
import type { InboxSummary } from "../inbox/inboxData";
import { DirectoryField } from "../directories/DirectoryField";
import { directPath } from "../../api/directChats";
import { DirectChats, type DirectList } from "./DirectChats";

type Props = {
  manageChannel?: Ref<(channel: Channel) => void>;
  workspace?: string;
  onCollapse?: () => void;
  decisions?: Decision[];
  inbox?: InboxSummary;
  hasTaskDraft?: (path: string) => boolean;
  notifications?: ReactNode;
  direct?: DirectList;
  onOpenMembers?: () => void;
  projects?: Project[];
  channels?: Channel[];
  projectId?: string;
  channelId?: string;
  currentSubarea?: { title: string; onSelect: () => void };
  error?: boolean;
  alerts?: ReactNode;
  onProject: (id: string) => void;
  onChannel: (projectId: string, channelId: string) => void;
  onMutation: (type: "project" | "channel") => void;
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

export function ProjectTree({ manageChannel, workspace, onCollapse, decisions, inbox, hasTaskDraft, notifications, direct, onOpenMembers, projects, channels, projectId, channelId, currentSubarea, error,
  onProject, onChannel, onMutation, onDeleted, alerts }: Props) {
  const counts = useMemo(() => {
    const result = new Map<string, number>();
    for (const item of decisions ?? []) {
      if (item.project_id !== projectId || !item.channel_id) continue;
      result.set(item.channel_id, (result.get(item.channel_id) ?? 0) + 1);
    }
    return result;
  }, [decisions, projectId]);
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
  const chatDrafts = useMemo(() => {
    const paths = [...(channels ?? []).map(channelLocation), ...(direct?.chats ?? []).map(chat => directPath(chat.id))];
    return new Set(paths.filter(path => hasChatDraft(readLocal(draftStorageKey(path), emptyDraft))));
  }, [channels, direct?.chats, draftRevision]);
  const [folded, setFolded] = useState(false);
  const [archivedChannelsOpen, setArchivedChannelsOpen] = useState(false);
  const [archivedProjectsOpen, setArchivedProjectsOpen] = useState(false);
  const emptyProjects = !error && projects?.length === 0;
  const modal = useRef<HTMLDialogElement>(null);
  const current = projects?.find(item => item.id === projectId);
  const [creation, setCreation, formKey] = useDialogEntry<{ form: "folder" | "project" | "channel"; channelProject?: Project }>();
  const { form, channelProject } = creation ?? {};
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
    setArchivedChannelsOpen(false);
  }, [projectId]);

  useEffect(() => {
    if (channels?.some(channel => channel.archived_at && channel.id === channelId)) {
      setArchivedChannelsOpen(true);
    }
  }, [channels, channelId]);

  useEffect(() => {
    if (current?.archived_at) setArchivedProjectsOpen(true);
  }, [current?.archived_at]);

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
        if (!projectId || !current || current.archived_at || channelProject?.id !== projectId) {
          return setFailure("原项目已变更或不可用，请关闭后重新选择项目。");
        }
        const body: ChannelInput = { name, description };
        const channel = await request<Channel>(`${projectPath(projectId)}/channels`, { method: "POST", body });
        onMutation("channel");
        onChannel(projectId, channel.id);
      } else {
        const root_path = form === "folder" ? rootPath : undefined;
        if (form === "folder" && !root_path) return setFailure("请选择本机目录。");
        const body: ProjectInput = { name, description, root_path, create_default_channel: true };
        const project = await request<Project>(`${api}/projects`, { method: "POST", body });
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

  function show(next: NonNullable<typeof form>, trigger: HTMLElement) {
    clearMenu();
    setInvalidName(false);
    setDiscard(false);
    setFailure("");
    setRootPath("");
    setSettings(undefined);
    setCreation({ form: next, channelProject: next === "channel" ? current : undefined });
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
      setMenuError(`${archived ? "归档" : "恢复"}频道「${menu.channel.name}」失败：${errorText(error)}`);
    } finally {
      setBusy(false);
    }
  }

  function renderChannel(channel: Channel) {
    const path = channelLocation(channel);
    const count = counts.get(channel.id) ?? 0;
    const unread = inbox?.channelUnread.get(path) ?? 0;
    const chatDraft = chatDrafts.has(path);
    const taskDraft = hasTaskDraft?.(path);
    const archived = Boolean(current?.archived_at || channel.archived_at);
    const description = [archived && "已归档", unread && `${unread} 条未读`, count && `${count} 项待决`, chatDraft && "聊天草稿", taskDraft && "任务草稿"].filter(Boolean).join("，");
    const child = channel.id === channelId ? currentSubarea : undefined;
    const selected = channel.id === channelId && !child;
    function openMenu(trigger: HTMLElement | null, x: number, y: number) {
      setMenuError("");
      setChannelMenu({ channel, path, parentArchived: !!current?.archived_at, x, y, trigger });
    }
    return <Fragment key={channel.id}>
      <div
        className="tree-scope-row"
        data-selected={selected}
        data-pending={count > 0}
        data-unread={unread > 0 || undefined}
        data-menu-open={channelMenu?.channel.id === channel.id || undefined}
        onContextMenu={event => {
          event.preventDefault();
          openMenu(event.currentTarget.querySelector<HTMLElement>(".tree-channel"), event.clientX, event.clientY);
        }}
      >
        <button type="button" className="tree-channel" aria-current={selected ? "page" : undefined}
          aria-label={channel.name} aria-description={description || undefined}
          onKeyDown={event => {
            if (event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10")) return;
            event.preventDefault();
            const rect = event.currentTarget.getBoundingClientRect();
            openMenu(event.currentTarget, rect.left + 16, rect.bottom);
          }}
          onClick={() => onChannel(channel.project_id, channel.id)}>
          {archived && <Icon name="archive" size={13} />}<span>{channel.name}</span>
          {(chatDraft || taskDraft) && <small className="channel-draft">草稿</small>}
          {unread > 0 && <small className="inbox-unread">未读 {unread}</small>}
          {count > 0 && <small className="notification-count">待答 {count}</small>}
        </button>
        <Button type="button" variant="icon" className="channel-settings" disabled={busy} aria-label={`管理频道 ${channel.name}`} data-tip="设置"
          onClick={event => manage({ type: "channel", target: channel, path, parentArchived: !!current?.archived_at, trigger: event.currentTarget })}>
          <Icon name="settings" size={16} />
        </Button>
      </div>
      {child && <button type="button" className="tree-subarea" aria-current="page" onClick={child.onSelect}
        aria-label={`子区 ${child.title}`}><span>{child.title}</span></button>}
    </Fragment>;
  }

  function renderProject(project: Project) {
    const active = project.id === projectId;
    const expanded = active && !folded;
    const unread = inbox?.projects.get(project.id);
    const archived = Boolean(project.archived_at);
    const firstChannel = expanded && !archived && !error && channels?.length === 0;
    const allSourcesShown = expanded && channels && !error && inbox?.channels.every(source =>
      source.project_id !== project.id || !source.unread || activeChannels.some(channel => channel.id === source.channel_id));
    const toggle = !active ? "切换并展开项目" : expanded ? channelId ? "折叠其他频道" : "折叠频道" : "展开频道";
    return <div key={project.id} className="tree-project" data-active={active || undefined}>
      <div className="tree-project-row" data-active={active || undefined}>
        <button type="button" className="tree-project-toggle" aria-label={`${toggle} ${project.name}`}
          aria-expanded={expanded} onClick={() => {
            if (active) setFolded(value => !value);
            else { setFolded(false); onProject(project.id); }
          }}>
          {!expanded && <Icon name="down" size={10} className="tree-chevron" />}
        </button>
        <button type="button" className="tree-project-button" aria-label={project.name}
          data-unread={!!unread || undefined}
          aria-description={unread ? `${unread} 条未读` : undefined}
          aria-current={active ? "page" : undefined}
          onClick={() => {
            setFolded(false);
            onProject(project.id);
          }}>
          <Icon name={archived ? "archive" : "folder"} size={15} className="tree-project-icon" />
          <span>{project.name}</span>
          {!!unread && !allSourcesShown && <small className="inbox-unread">未读 {unread}</small>}
        </button>
        {active && <div className="tree-project-actions">
          {!archived && !firstChannel && <Button type="button" variant="icon" aria-label={`在「${project.name}」中新建频道`} data-tip="新频道" onClick={event => show("channel", event.currentTarget)}>
            <Icon name="plus" size={15} />
          </Button>}
          <Button type="button" variant="icon" disabled={busy} aria-label={`管理项目 ${project.name}`} data-tip="设置"
            onClick={event => manage({ type: "project", target: project, path: projectPath(project.id), trigger: event.currentTarget })}>
            <Icon name="settings" size={15} />
          </Button>
        </div>}
      </div>
      {active && <div className="tree-project-children">
        {!channels && !error && <p role="status">正在读取频道…</p>}
        {activeChannels.filter(channel => !folded || channel.id === channelId).map(renderChannel)}
        {firstChannel && <Button type="button" variant="secondary" className="empty-create" onClick={event => show("channel", event.currentTarget)}>创建第一个频道</Button>}
        {archivedChannels.length > 0 && <Disclosure variant="plain" className="tree-archive" open={archivedChannelsOpen}
          onToggle={event => setArchivedChannelsOpen(event.currentTarget.open)} chevron={false}
          label={<>已归档频道<Icon name="down" size={13} /></>}>
          {archivedChannels.map(renderChannel)}
        </Disclosure>}
      </div>}
    </div>;
  }

  const activeProjects = projects?.filter(project => !project.archived_at) ?? [];
  const archivedProjects = projects?.filter(project => project.archived_at) ?? [];
  const archivedChannels = channels?.filter(channel => channel.archived_at) ?? [];
  const activeChannels = channels?.filter(channel => !channel.archived_at) ?? [];
  const modalTitle = form ? (form === "channel" ? `在「${channelProject?.name ?? "当前项目"}」中新建频道` : form === "folder" ? "从文件夹新建项目" : "新建空白项目")
    : "";
  return <>
    <div className="sidebar-frame">
      <div className="sidebar-header">
        <span className="workspace-logo" aria-hidden="true">ct0x</span>
        <h1 tabIndex={0}>{workspace ?? "协作工作台"}</h1>
        <div className="sidebar-header-actions">
          {!emptyProjects && <>
            <Button type="button" variant="icon" aria-label="新建项目" data-tip="新项目" onClick={event => show("project", event.currentTarget)}><Icon name="plus" size={16} /></Button>
            <Button type="button" variant="icon" aria-label="打开已有文件夹" data-tip="文件夹" onClick={event => show("folder", event.currentTarget)}><Icon name="folder" size={16} /></Button>
          </>}
          {onCollapse && <button type="button" className="icon-button" aria-controls="project-list" aria-label="折叠侧栏" data-tip="折叠侧栏" onClick={onCollapse}>
            <Icon name="panelLeftClose" size={16} />
          </button>}
        </div>
      </div>
      {notifications}
      <nav aria-label="项目与频道" className="project-tree channel-list">
        {alerts}
        {direct && <DirectChats list={direct} projects={projects} drafts={chatDrafts} />}
        {!projects && !error && <p role="status">正在读取项目…</p>}
        {notice && <AlertBanner className="tree-notice" size="sm" title={notice} icon={false}
          dismissible dismissLabel="关闭删除结果" onOpenChange={() => setNotice("")} />}
        {menuError && <AlertBanner className="tree-notice" size="sm" variant="danger" title={menuError} icon={false}
          dismissible dismissLabel="关闭错误提示" onOpenChange={() => setMenuError("")} />}
        {activeProjects.length > 0 && <>
          <div className="tree-section-label">项目</div>
          {activeProjects.map(renderProject)}
        </>}
        {archivedProjects.length > 0 && <Disclosure variant="plain" className="archived-projects" open={archivedProjectsOpen}
          onToggle={event => setArchivedProjectsOpen(event.currentTarget.open)} chevron={false}
          label={<><Icon name="down" size={13} />已归档项目</>}>
          {archivedProjects.map(renderProject)}
        </Disclosure>}
        {emptyProjects && <EmptyState className="empty-projects" size="sm" headingAs="h2" announce={false}
          title="创建第一个项目"
          primaryAction={{ label: "创建空白项目", onClick: event => show("project", event.currentTarget) }}
          secondaryAction={{ label: "从文件夹创建", onClick: event => show("folder", event.currentTarget) }} />}
      </nav>
    </div>
    {channelMenu && <ContextMenu
      key={channelMenu.channel.id}
      x={channelMenu.x}
      y={channelMenu.y}
      label={`频道 ${channelMenu.channel.name} 操作`}
      heading={channelMenu.channel.name}
      groups={[
        [{
          id: "settings",
          label: "频道设置",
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
          label: channelMenu.channel.archived_at ? "恢复频道" : "归档频道",
          icon: "archive" as const,
          disabled: busy,
          onSelect: () => {
            void archiveChannel(channelMenu);
          },
        }])],
        [{
          id: "delete",
          label: "删除频道",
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
          {!discard && <Button type="button" variant="icon" className="tree-create-close" disabled={busy} aria-label="关闭弹窗" onClick={closeModal}>
            <Icon name="close" size={16} /><span>取消</span>
          </Button>}
        </header>
        <div className="ui-dialog-body ws-form" inert={discard}>
          <Input name="name" ref={nameField} required autoFocus disabled={busy}
            label={<span className="ws-field-label">{form === "channel" ? "频道名称" : "项目名称"}<span className="ws-required" aria-hidden="true">*</span></span>}
            validation={invalidName ? "error" : "none"} aria-describedby={invalidName ? nameErrorId : undefined}
            onInvalid={event => { event.preventDefault(); requireName(); }}
            onChange={() => setInvalidName(false)}
            placeholder={form === "channel" ? "例如：架构评审" : "例如：核心平台"} />
          {invalidName && <p className="tree-field-error" role="alert" id={nameErrorId}>请输入名称。</p>}
          {form === "folder" && <DirectoryField label="本机目录路径" path={rootPath} disabled={busy} onSelect={setRootPath} />}
          <Input label={<span className="ws-field-label">简介（可选）</span>} name="description" disabled={busy} />
          {failure && <p role="alert">{failure}</p>}
        </div>
        <footer className="ui-dialog-footer">
          {discard ? <div className="tree-discard">
            <p role="alert">关闭会放弃本次填写的内容。</p>
            <Button type="button" variant="secondary" autoFocus onClick={() => setDiscard(false)}>继续填写</Button>
            <Button type="button" variant="destructive" onClick={() => setCreateTrigger(undefined)}>放弃填写</Button>
          </div> : <Button type="submit" variant="primary" disabled={busy || (form === "folder" && !rootPath)}>{busy ? "正在创建…" : "创建"}</Button>}
        </footer>
      </form>}
    </DialogSurface>, document.body)}
    {settings && createPortal(<ScopeSettings key={settingsKey} settings={settings}
      parentArchived={settings.type === "channel" && (!!projects?.find(project => project.id === settings.target.project_id)?.archived_at || !!settings.parentArchived)}
      onOpenMembers={settings.type === "channel" && settings.target.project_id === projectId && settings.target.id === channelId ? onOpenMembers : undefined}
      onClose={() => setSettings(undefined)} onMutation={onMutation} onDeleted={scope => {
        setNotice(`${settings.target.name}已永久删除。`);
        onDeleted(scope);
      }} />, document.body)}
  </>;
}
