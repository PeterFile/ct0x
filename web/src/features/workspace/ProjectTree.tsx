import "./project-tree.css";
import { createPortal } from "react-dom";
import { Fragment, useImperativeHandle, type ReactNode, type Ref, useEffect, useId, useMemo, useReducer, useRef, useState } from "react";
import type { FormEvent } from "react";
import { api, channelPath, errorText, projectPath, readLocal, request } from "../../api/client";
import type { Channel, ChannelInput, Decision, Member, Policy, Project, ProjectInput, Scope, ScopeDeleteInput, ScopeDeleteReceipt, ScopeUpdate } from "../../api/types";
import { useCatalog, useQuery } from "../../api/queries";
import { Icon } from "../../Icon";
import { ContextMenu } from "../../ui/ContextMenu";
import { draftChanged, draftPresenceChanged, draftStorageKey, emptyDraft, hasChatDraft } from "../chat/draft";
import type { InboxSummary } from "../inbox/inboxData";
import { DirectoryField } from "../directories/DirectoryField";

type Props = {
  manageChannel?: Ref<(channel: Channel) => void>;
  workspace?: string;
  decisions?: Decision[];
  inbox?: InboxSummary;
  hasTaskDraft?: (path: string) => boolean;
  notifications?: ReactNode;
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

type Settings =
  | { type: "project"; target: Project; path: string; parentArchived?: undefined }
  | { type: "channel"; target: Channel; path: string; parentArchived?: boolean };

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

export function ProjectTree({ manageChannel, workspace, decisions, inbox, hasTaskDraft, notifications, onOpenMembers, projects, channels, projectId, channelId, currentSubarea, error,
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
  const chatDrafts = useMemo(() => new Set(channels?.filter(channel =>
    hasChatDraft(readLocal(draftStorageKey(channelLocation(channel)), emptyDraft)),
  ).map(channel => channel.id)), [channels, draftRevision]);
  const [folded, setFolded] = useState(false);
  const emptyProjects = !error && projects?.length === 0;
  const modal = useRef<HTMLDialogElement>(null);
  const [channelProject, setChannelProject] = useState<Project>();
  const current = projects?.find(item => item.id === projectId);
  const [form, setForm] = useState<"folder" | "project" | "channel" | null>(null);
  const [settings, setSettings] = useState<Settings>();
  const [rootPath, setRootPath] = useState("");
  const nameField = useRef<HTMLInputElement>(null);
  const [invalidName, setInvalidName] = useState(false);
  const nameErrorId = useId();
  const [discard, setDiscard] = useState(false);
  const [failure, setFailure] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmation, setConfirmation] = useState<string>();
  const [notice, setNotice] = useState("");
  const [memberChoice, setMemberChoice] = useState("");
  const [channelMenu, setChannelMenu] = useState<ChannelMenu | null>(null);
  const [menuError, setMenuError] = useState("");
  const channelSettings = settings?.type === "channel" && !settings.parentArchived && !settings.target.archived_at ? settings : undefined;
  const available = useCatalog<Member>(channelSettings ? channelSettings.path + "/members" : "", 0);
  const policy = useQuery<Policy>(channelSettings ? channelSettings.path + "/policy" : "", 0);
  const allowed = policy.data?.allowed_worker_ids;
  const eligible = available.data?.filter(member => member.status === "active" && !member.task_id &&
    (!allowed?.length || allowed.includes(member.id))) ?? [];
  const defaultChatMember = channelSettings?.target.default_chat_member_id ?? "";

  useEffect(() => {
    setChannelMenu(null);
    setMenuError("");
  }, [projectId]);

  useEffect(() => {
    if (form || settings) {
      if (!modal.current?.open) modal.current?.showModal();
      if (discard) return;
      const target = modal.current?.querySelector<HTMLElement>(".ui-dialog-body input, .ui-dialog-body textarea, .ui-dialog-body select")
        ?? modal.current?.querySelector<HTMLElement>(".ui-dialog-footer button, button");
      target?.focus();
    } else if (modal.current?.open) {
      modal.current.close();
    }
  }, [form, settings, confirmation !== undefined, discard]);

  function closeModal() {
    if (busy) return;
    if (discard) return setDiscard(false);
    if (form && nameField.current?.form) {
      const values = new FormData(nameField.current.form);
      if (values.get("name") || values.get("description") || rootPath) return setDiscard(true);
    }
    show(null);
  }

  function requireName() {
    setInvalidName(true);
    setFailure("");
    nameField.current?.focus();
  }

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !form || discard) return;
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
      setForm(null);
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  function show(next: typeof form) {
    setChannelProject(next === "channel" ? current : undefined);
    setInvalidName(false);
    setDiscard(false);
    setFailure("");
    setRootPath("");
    setSettings(undefined);
    setConfirmation(undefined);
    setNotice("");
    setMenuError("");
    setChannelMenu(null);
    setForm(next);
  }

  useImperativeHandle(manageChannel, () => channel => {
    if (!busy) manage({ type: "channel", target: channel, path: channelLocation(channel), parentArchived: !!current?.archived_at });
  });

  function manage(next: Settings) {
    show(null);
    setSettings(next);
    setMemberChoice(next.type === "channel" ? next.target.default_chat_member_id ?? "" : "");
  }

  async function remove(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!settings || busy || confirmation !== settings.target.name) return;
    setBusy(true);
    setFailure("");
    try {
      const body: ScopeDeleteInput = { confirm_name: confirmation };
      const result = await request<ScopeDeleteReceipt>(settings.path, { method: "DELETE", body });
      show(null);
      setNotice(`${settings.target.name}已永久删除。`);
      onDeleted(result.scope);
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  async function patchScope(targetPath: string, type: "project" | "channel", body: ScopeUpdate, inDialog: boolean) {
    if (busy) return;
    setBusy(true);
    if (inDialog) setFailure("");
    else setMenuError("");
    try {
      await request<Project | Channel>(targetPath, { method: "PATCH", body });
      onMutation(type);
      if (inDialog) setSettings(undefined);
    } catch (error) {
      if (inDialog) setFailure(errorText(error));
      else setMenuError(`${body.archived ? "归档" : "恢复"}频道「${channelMenu?.channel.name}」失败：${errorText(error)}`);
    } finally {
      setBusy(false);
    }
  }

  async function update(body: ScopeUpdate) {
    if (!settings) return;
    await patchScope(settings.path, settings.type, body, true);
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!settings) return;
    const data = new FormData(event.currentTarget);
    const name = String(data.get("name") ?? "").trim();
    const description = String(data.get("description") ?? "");
    if (!name) return setFailure("请输入名称。");
    const body: ScopeUpdate = {};
    if (name !== settings.target.name) body.name = name;
    if (description !== (settings.target.description ?? "")) body.description = description;
    const defaultMember = data.get("default_chat_member_id");
    if (settings.type === "channel" && typeof defaultMember === "string" && defaultMember !== defaultChatMember) {
      body.default_chat_member_id = defaultMember;
    }
    if (Object.keys(body).length === 0) setSettings(undefined);
    else void update(body);
  }

  function renderChannel(channel: Channel) {
    const path = channelLocation(channel);
    const count = counts.get(channel.id) ?? 0;
    const unread = inbox?.channelUnread.get(path) ?? 0;
    const chatDraft = chatDrafts.has(channel.id);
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
          aria-label={channel.name} aria-description={description || undefined} data-tip={description ? `${channel.name} · ${description}` : channel.name}
          onKeyDown={event => {
            if (event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10")) return;
            event.preventDefault();
            const rect = event.currentTarget.getBoundingClientRect();
            openMenu(event.currentTarget, rect.left + 16, rect.bottom);
          }}
          onClick={() => onChannel(channel.project_id, channel.id)}>
          <Icon name={archived ? "archive" : "hash"} size={14} /><span>{channel.name}</span>
          {(chatDraft || taskDraft) && <small className="channel-draft">草稿</small>}
          {unread > 0 && <small className="inbox-unread">未读 {unread}</small>}
          {count > 0 && <small className="notification-count">待答 {count}</small>}
        </button>
        <button type="button" className="icon-button channel-settings" disabled={busy} aria-label={`管理频道 ${channel.name}`} data-tip="频道设置"
          onClick={() => manage({ type: "channel", target: channel, path, parentArchived: !!current?.archived_at })}>
          <Icon name="settings" size={16} />
        </button>
      </div>
      {child && <button type="button" className="tree-subarea" aria-current="page" onClick={child.onSelect}
        title={child.title} aria-label={`子区 ${child.title}`}><span>{child.title}</span></button>}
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
        <button type="button" className="icon-button tree-project-toggle" aria-label={`${toggle} ${project.name}`}
          aria-expanded={expanded} onClick={() => {
            if (active) setFolded(value => !value);
            else { setFolded(false); onProject(project.id); }
          }}>
          <Icon name="down" size={14} className="tree-chevron" />
        </button>
        <button type="button" className="tree-project-button" aria-label={project.name}
          data-unread={!!unread || undefined}
          aria-description={unread ? `${unread} 条未读` : undefined}
          aria-current={active ? "page" : undefined}
          title={project.name}
          onClick={() => {
            setFolded(false);
            onProject(project.id);
          }}>
          <Icon name={archived ? "archive" : "folder"} size={15} className="tree-project-icon" />
          <span>{project.name}</span>
          {!!unread && !allSourcesShown && <small className="inbox-unread">未读 {unread}</small>}
        </button>
        {active && <div className="tree-project-actions">
          {!archived && !firstChannel && <button type="button" className="icon-button" aria-label={`在「${project.name}」中新建频道`} data-tip={`在「${project.name}」中新建频道`} onClick={() => show("channel")}>
            <Icon name="plus" size={15} />
          </button>}
          <button type="button" className="icon-button" disabled={busy} aria-label={`管理项目 ${project.name}`} data-tip={`项目设置 · ${project.name}`}
            onClick={() => manage({ type: "project", target: project, path: projectPath(project.id) })}>
            <Icon name="settings" size={15} />
          </button>
        </div>}
      </div>
      {active && <div className="tree-project-children">
        {!channels && !error && <p role="status">正在读取频道…</p>}
        {activeChannels.filter(channel => !folded || channel.id === channelId).map(renderChannel)}
        {firstChannel && <button type="button" className="empty-create" onClick={() => show("channel")}>创建第一个频道</button>}
        {archivedChannels.length > 0 && <details className="tree-archive" open={archivedChannels.some(channel => channel.id === channelId)}>
          <summary>已归档频道<Icon name="down" size={13} /></summary>
          {archivedChannels.map(renderChannel)}
        </details>}
      </div>}
    </div>;
  }

  const activeProjects = projects?.filter(project => !project.archived_at) ?? [];
  const archivedProjects = projects?.filter(project => project.archived_at) ?? [];
  const archivedChannels = channels?.filter(channel => channel.archived_at) ?? [];
  const activeChannels = channels?.filter(channel => !channel.archived_at) ?? [];
  const modalTitle = form ? (form === "channel" ? `在「${channelProject?.name ?? "当前项目"}」中新建频道` : form === "folder" ? "从文件夹新建项目" : "新建空白项目")
    : settings && confirmation !== undefined ? (settings.type === "project" ? "永久删除项目" : "永久删除频道")
    : settings ? (settings.type === "project" ? "项目设置" : "频道设置") : "";
  return <>
    <div className="sidebar-frame">
      <div className="sidebar-header">
        <h1 tabIndex={0} data-tip={workspace ?? "协作工作台"}>{workspace ?? "协作工作台"}</h1>
        {!emptyProjects && <div className="sidebar-header-actions">
          <button type="button" className="icon-button" aria-label="新建项目" data-tip="新建项目" onClick={() => show("project")}><Icon name="plus" size={16} /></button>
          <button type="button" className="icon-button" aria-label="打开已有文件夹" data-tip="从文件夹新建项目" onClick={() => show("folder")}><Icon name="folder" size={16} /></button>
        </div>}
      </div>
      {notifications}
      <nav aria-label="项目与频道" className="project-tree channel-list">
        {alerts}
        {!projects && !error && <p role="status">正在读取项目…</p>}
        {notice && <p role="status" className="ui-callout tree-notice">
          <span>{notice}</span>
          <button type="button" className="icon-button" aria-label="关闭提示" onClick={() => setNotice("")}><Icon name="close" size={14} /></button>
        </p>}
        {menuError && <p role="alert" className="ui-callout tree-notice" data-tone="danger">
          <span>{menuError}</span>
          <button type="button" className="icon-button" aria-label="关闭错误提示" onClick={() => setMenuError("")}><Icon name="close" size={14} /></button>
        </p>}
        {activeProjects.length > 0 && <>
          <div className="tree-section-label">项目</div>
          {activeProjects.map(renderProject)}
        </>}
        {archivedProjects.length > 0 && <details className="archived-projects" open={!!current?.archived_at}>
          <summary><Icon name="down" size={13} />已归档项目</summary>
          {archivedProjects.map(renderProject)}
        </details>}
        {emptyProjects && <div className="empty-projects">
          <h2>创建第一个项目</h2>
          <button type="button" className="primary" onClick={() => show("project")}>创建空白项目</button>
          <button type="button" onClick={() => show("folder")}>从文件夹创建</button>
        </div>}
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
            parentArchived: channelMenu.parentArchived,
          }),
        }, ...(channelMenu.parentArchived ? [] : [{
          id: "archive",
          label: channelMenu.channel.archived_at ? "恢复频道" : "归档频道",
          icon: "archive" as const,
          disabled: busy,
          onSelect: () => {
            void patchScope(channelMenu.path, "channel", { archived: !channelMenu.channel.archived_at }, false);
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
              parentArchived: channelMenu.parentArchived,
            });
            setConfirmation("");
          },
        }],
      ]}
      onClose={reason => {
        const trigger = channelMenu.trigger;
        setChannelMenu(null);
        if (reason === "escape") trigger?.focus({ preventScroll: true });
      }}
    />}
    {createPortal(<dialog className="ui-dialog tree-modal" ref={modal} aria-labelledby="tree-title" onCancel={event => {
      if (event.target !== event.currentTarget) return;
      event.preventDefault();
      closeModal();
    }} onClick={event => {
      if (event.target === event.currentTarget) closeModal();
    }}>
      {form && <form className="tree-modal-form" key={form} onSubmit={create}>
        <header className="ui-dialog-header">
          <h2 id="tree-title">{modalTitle}</h2>
          {!discard && <button type="button" className="icon-button tree-create-close" disabled={busy} aria-label="关闭弹窗" data-tip="关闭" onClick={closeModal}>
            <Icon name="close" size={16} /><span>取消</span>
          </button>}
        </header>
        <div className="ui-dialog-body ws-form" inert={discard}>
          <label>
            <span className="ws-field-label">{form === "channel" ? "频道名称" : "项目名称"}<span className="ws-required" aria-hidden="true">*</span></span>
            <input name="name" ref={nameField} required autoFocus disabled={busy}
              aria-invalid={invalidName || undefined} aria-describedby={invalidName ? nameErrorId : undefined}
              onInvalid={event => { event.preventDefault(); requireName(); }}
              onChange={() => setInvalidName(false)}
              placeholder={form === "channel" ? "例如：架构评审" : "例如：核心平台"} />
          </label>
          {invalidName && <p className="tree-field-error" role="alert" id={nameErrorId}>请输入名称。</p>}
          {form === "folder" && <DirectoryField label="本机目录路径" path={rootPath} disabled={busy} onSelect={setRootPath} />}
          <label>
            <span className="ws-field-label">简介（可选）</span>
            <input name="description" disabled={busy} />
          </label>
          {failure && <p role="alert">{failure}</p>}
        </div>
        <footer className="ui-dialog-footer">
          {discard ? <div className="tree-discard">
            <p role="alert">关闭会放弃本次填写的内容。</p>
            <button type="button" className="button-secondary" autoFocus onClick={() => setDiscard(false)}>继续填写</button>
            <button type="button" className="danger" onClick={() => show(null)}>放弃填写</button>
          </div> : <button type="submit" className="primary" disabled={busy || (form === "folder" && !rootPath)}>{busy ? "正在创建…" : "创建"}</button>}
        </footer>
      </form>}
      {settings && confirmation !== undefined && <form className="tree-modal-form" key={`delete:${settings.path}`} onSubmit={remove}>
        <header className="ui-dialog-header">
          <h2 id="tree-title">{modalTitle}</h2>
          <button type="button" className="icon-button" disabled={busy} aria-label="关闭弹窗" data-tip="关闭" onClick={() => show(null)}><Icon name="close" size={16} /></button>
        </header>
        <div className="ui-dialog-body ws-form">
          <div className="tree-delete-copy">
            <p>{settings.type === "project" ? "项目、频道和其中的消息、任务及附件将永久删除。" : "频道中的消息、任务和附件将永久删除。"}</p>
            <p className="muted">审计记录与本机项目目录会保留。</p>
          </div>
          <label>
            <span className="ws-field-label">输入名称 <strong className="scope-confirm-name">{settings.target.name}</strong> 确认</span>
            <input type="text" name="confirm_name" placeholder={settings.target.name} value={confirmation} onChange={event => setConfirmation(event.target.value)} required autoFocus />
          </label>
          {failure && <p role="alert">{failure}</p>}
        </div>
        <footer className="ui-dialog-footer">
          <button type="button" className="button-secondary" disabled={busy} onClick={() => { setConfirmation(undefined); setFailure(""); }}>返回</button>
          <button type="submit" className="danger-solid" disabled={busy || confirmation !== settings.target.name}>确认永久删除</button>
        </footer>
      </form>}
      {settings && confirmation === undefined && <form className="tree-modal-form" key={settings.path} onSubmit={save}>
        <header className="ui-dialog-header">
          <h2 id="tree-title">{modalTitle}</h2>
          <button type="button" className="icon-button" disabled={busy} aria-label="关闭弹窗" data-tip="关闭" onClick={() => show(null)}><Icon name="close" size={16} /></button>
        </header>
        <div className="ui-dialog-body ws-form">
          {settings.parentArchived ? <p className="muted">所属项目已归档，恢复项目后可编辑频道。</p> :
            settings.target.archived_at ? <p className="muted">{settings.target.name}已归档，恢复后可继续协作。</p> : <>
            <label>
              <span className="ws-field-label">名称<span className="ws-required" aria-hidden="true">*</span></span>
              <input name="name" required defaultValue={settings.target.name} autoFocus placeholder={settings.type === "channel" ? "例如：架构评审" : "例如：核心平台"} />
            </label>
            <label>
              <span className="ws-field-label">简介</span>
              <input name="description" defaultValue={settings.target.description} placeholder="简短说明用途（可选）" />
            </label>
            {channelSettings && <>
              <label>
                <span className="ws-field-label">默认接话人</span>
                <select name="default_chat_member_id" value={memberChoice}
                  disabled={!available.data || !policy.data || !eligible.length}
                  onChange={event => setMemberChoice(event.currentTarget.value)}>
                  {!defaultChatMember && <option value="" disabled>选择可用的默认接话人</option>}
                  {defaultChatMember && !eligible.some(member => member.id === defaultChatMember) &&
                    <option value={defaultChatMember} disabled>当前接话人不可用</option>}
                  {eligible.map(member => <option key={member.id} value={member.id}>
                    {member.name || "成员"}{eligible.some(other => other.id !== member.id && other.name === member.name)
                      ? ` · ${member.role || "成员"} · ${member.id.slice(-6)}` : ""}
                  </option>)}
                </select>
              </label>
              <small>默认接话人同时管理频道。改选不改变任务负责人。</small>
              {(available.error || policy.error) && <p role="alert">{available.error || policy.error}</p>}
              {available.data && policy.data && !eligible.length && <div className="ws-stack">
                <p>暂无可用的默认接话人。请先添加成员或检查频道名单。</p>
                {onOpenMembers && channelId === channelSettings.target.id &&
                  <button type="button" onClick={() => { show(null); onOpenMembers(); }}>添加成员</button>}
              </div>}
            </>}
          </>}
          {failure && <p role="alert">{failure}</p>}
          <div className="tree-danger-row">
            <div className="tree-danger-copy">
              <strong>{settings.type === "project" ? "删除项目" : "删除频道"}</strong>
              <small>{settings.type === "project" ? "永久移除所有频道、消息、任务与附件" : "永久移除所有消息、任务与附件"}</small>
            </div>
            <button type="button" className="danger-ghost" disabled={busy} onClick={() => { setFailure(""); setConfirmation(""); }}>永久删除</button>
          </div>
        </div>
        <footer className="ui-dialog-footer">
          <button type="button" className="button-ghost" disabled={busy} onClick={() => show(null)}>关闭</button>
          {!settings.parentArchived && <button type="button" className="button-secondary" disabled={busy} onClick={() => void update({ archived: !settings.target.archived_at })}>
            {settings.target.archived_at ? "恢复" : "归档"}
          </button>}
          {!settings.parentArchived && !settings.target.archived_at && <button type="submit" className="primary" disabled={busy}>保存</button>}
        </footer>
      </form>}
    </dialog>, document.body)}
  </>;
}
