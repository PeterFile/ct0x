import { useState } from "react";
import type { FormEvent } from "react";
import { api, channelPath, errorText, projectPath, request } from "../../api/client";
import type { Channel, ChannelInput, Member, Project, ProjectInput, Scope, ScopeDeleteInput, ScopeDeleteReceipt, ScopeUpdate } from "../../api/types";
import { useCatalog } from "../../api/queries";
import { DirectoryField } from "../directories/DirectoryField";

type Props = {
  workspace?: string;
  projects?: Project[];
  channels?: Channel[];
  projectId?: string;
  channelId?: string;
  error?: string;
  onProject: (id: string) => void;
  onChannel: (projectId: string, channelId: string) => void;
  onMutation: (type: "project" | "channel") => void;
  onDeleted: (scope: Scope) => void;
};

type Settings =
  | { type: "project"; target: Project; path: string; parentArchived?: undefined }
  | { type: "channel"; target: Channel; path: string; parentArchived?: boolean };

export function ProjectTree({ workspace, projects, channels, projectId, channelId, error, onProject, onChannel, onMutation, onDeleted }: Props) {
  const [form, setForm] = useState<"folder" | "project" | "channel" | null>(null);
  const [settings, setSettings] = useState<Settings>();
  const [rootPath, setRootPath] = useState("");
  const [failure, setFailure] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmation, setConfirmation] = useState<string>();
  const [notice, setNotice] = useState("");
  const [memberChoice, setMemberChoice] = useState("");
  const channelSettings = settings?.type === "channel" && !settings.parentArchived && !settings.target.archived_at ? settings : undefined;
  const available = useCatalog<Member>(channelSettings ? channelSettings.path + "/members" : "", 0);
  const eligible = available.data?.filter(member => member.status === "active" && !member.task_id) ?? [];
  const defaultChatMember = channelSettings?.target.default_chat_member_id ?? "";

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !form) return;
    const data = new FormData(event.currentTarget);
    const name = String(data.get("name") ?? "").trim();
    const description = String(data.get("description") ?? "").trim() || undefined;
    if (!name) return setFailure("请输入名称。");
    setFailure("");
    setBusy(true);
    try {
      if (form === "channel" && projectId) {
        const body: ChannelInput = { name, description };
        const channel = await request<Channel>(`${projectPath(projectId)}/channels`, { method: "POST", body });
        onMutation("channel");
        onChannel(projectId, channel.id);
      } else {
        const root_path = form === "folder" ? rootPath : undefined;
        if (form === "folder" && !root_path) return setFailure("请选择本机目录。");
        const body: ProjectInput = { name, description, root_path, default_policy_tier: "chat_only", create_default_channel: true };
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
    setFailure("");
    setRootPath("");
    setSettings(undefined);
    setConfirmation(undefined);
    setNotice("");
    setForm(next);
  }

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

  async function update(body: ScopeUpdate) {
    if (!settings || busy) return;
    setBusy(true);
    setFailure("");
    try {
      await request<Project | Channel>(settings.path, { method: "PATCH", body });
      onMutation(settings.type);
      setSettings(undefined);
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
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

  function renderChannel(project: Project, channel: Channel) {
    return <div className="tree-scope-row" key={channel.id}>
      <button className="tree-channel" aria-current={channel.id === channelId ? "page" : undefined}
        onClick={() => onChannel(project.id, channel.id)}><span aria-hidden="true"># </span>{channel.name}</button>
      <button type="button" className="tree-scope-actions" disabled={busy} aria-label={`管理频道 ${channel.name}`}
        onClick={() => manage({ type: "channel", target: channel, path: channelPath({ project_id: project.id, channel_id: channel.id }), parentArchived: !!project.archived_at })}>设置</button>
    </div>;
  }

  function renderProject(project: Project) {
    const expanded = project.id === projectId;
    const archivedChannels = expanded && channels?.filter(channel => channel.archived_at);
    return <div key={project.id} className="project-branch">
      <div className="tree-scope-row">
        <button className="tree-project" aria-expanded={expanded} onClick={() => onProject(project.id)}>{project.name}</button>
        <button type="button" className="tree-scope-actions" disabled={busy} aria-label={`管理项目 ${project.name}`}
          onClick={() => manage({ type: "project", target: project, path: projectPath(project.id) })}>设置</button>
      </div>
      {expanded && <div className="tree-channels">
        {channels?.filter(channel => !channel.archived_at).map(channel => renderChannel(project, channel))}
        {!!archivedChannels && archivedChannels.length > 0 && <details className="tree-archive" open={archivedChannels.some(channel => channel.id === channelId)}>
          <summary>已归档频道</summary>
          <div className="tree-archive-content">{archivedChannels.map(channel => renderChannel(project, channel))}</div>
        </details>}
        {!project.archived_at && <button className="tree-add" onClick={() => show("channel")}>＋ 新建频道</button>}
      </div>}
    </div>;
  }

  const archivedProjects = projects?.filter(project => project.archived_at) ?? [];
  return <>
    <header className="im-brand"><span className="brand-mark" aria-hidden="true" /><h1>{workspace ?? "协作工作台"}</h1></header>
    <div className="tree-actions">
      <button onClick={() => show("folder")}>打开已有文件夹</button>
      <button onClick={() => show("project")}>新建项目</button>
    </div>
    <div className="im-tree-body">
      {error && <p role="alert">{error}</p>}
      {notice && <p role="status">{notice}</p>}
      {form && <form className="ws-form" key={form} onSubmit={create}>
        <h2>{form === "channel" ? "新建频道" : form === "folder" ? "从文件夹新建项目" : "新建项目"}</h2>
        <label>名称<input name="name" required autoFocus /></label>
        {form === "folder" && <DirectoryField label="本机目录路径" path={rootPath} onSelect={setRootPath} />}
        <label>简介<input name="description" /></label>
        {form !== "channel" && <small>默认仅聊天，无目录读取或写入授权。</small>}
        <div className="button-row"><button disabled={busy || (form === "folder" && !rootPath)}>创建</button><button type="button" onClick={() => show(null)}>关闭</button></div>
        {failure && <p role="alert">{failure}</p>}
      </form>}
      {settings && confirmation !== undefined && <form className="ws-form" key={`delete:${settings.path}`} onSubmit={remove}>
        <h2>{settings.type === "project" ? "永久删除项目" : "永久删除频道"}</h2>
        <p>{settings.type === "project" ? "项目、频道和其中的消息、任务及成果记录将永久删除。" : "频道中的消息、任务和成果记录将永久删除。"}</p>
        <p className="muted">审计记录与本机项目目录会保留。</p>
        <label>输入名称 <strong className="scope-confirm-name">{settings.target.name}</strong> 确认
          <textarea name="confirm_name" rows={1} value={confirmation} onChange={event => setConfirmation(event.target.value)} required autoFocus />
        </label>
        <div className="button-row">
          <button type="button" disabled={busy} onClick={() => { setConfirmation(undefined); setFailure(""); }}>返回</button>
          <button disabled={busy || confirmation !== settings.target.name}>确认永久删除</button>
        </div>
        {failure && <p role="alert">{failure}</p>}
      </form>}
      {settings && confirmation === undefined && <form className="ws-form" key={settings.path} onSubmit={save}>
        <h2>{settings.type === "project" ? "项目设置" : "频道设置"}</h2>
        {settings.parentArchived ? <p className="muted">所属项目已归档，恢复项目后可编辑频道。</p> :
          settings.target.archived_at ? <p className="muted">{settings.target.name}已归档，恢复后可继续协作。</p> : <>
          <label>名称<input name="name" required defaultValue={settings.target.name} autoFocus /></label>
          <label>简介<input name="description" defaultValue={settings.target.description} /></label>
          {channelSettings && <label>默认接话成员<select name="default_chat_member_id" value={memberChoice} disabled={!available.data}
            onChange={event => setMemberChoice(event.currentTarget.value)}>
            <option value="">按需安排</option>
            {defaultChatMember && !eligible.some(member => member.id === defaultChatMember) &&
              <option value={defaultChatMember}>当前接话成员不可用</option>}
            {eligible.map(member => <option key={member.id} value={member.id}>{member.name || "成员"}</option>)}
          </select></label>}
          {channelSettings && available.error && <p role="alert">{available.error}</p>}
        </>}
        <div className="button-row">
          {!settings.parentArchived && !settings.target.archived_at && <button disabled={busy}>保存</button>}
          {!settings.parentArchived && <button type="button" disabled={busy} onClick={() => void update({ archived: !settings.target.archived_at })}>
            {settings.target.archived_at ? "恢复" : "归档"}
          </button>}
          <button type="button" disabled={busy} onClick={() => show(null)}>关闭</button>
        </div>
        <button type="button" className="tree-scope-actions" disabled={busy} onClick={() => { setFailure(""); setConfirmation(""); }}>永久删除</button>
        {failure && <p role="alert">{failure}</p>}
      </form>}
      <nav aria-label="项目与频道" className="project-tree">
        {projects?.filter(project => !project.archived_at).map(renderProject)}
        {archivedProjects.length > 0 && <details className="tree-archive" open={archivedProjects.some(project => project.id === projectId)}>
          <summary>已归档项目</summary>
          <div className="tree-archive-content">{archivedProjects.map(renderProject)}</div>
        </details>}
        {projects?.length === 0 && !form && <p className="muted">暂无项目</p>}
      </nav>
    </div>
  </>;
}
