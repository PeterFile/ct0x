import { Fragment, useId, useRef, useState } from "react";
import { PiModelSelect, piModelRef } from "../PiModelSelect";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { useMemberActivity } from "./MemberActivity";
import { PeoplePicker } from "../operations/PeoplePicker";
import { AvatarEditor } from "./AvatarEditor";
import { MemberAvatar, MemberMenu } from "./MemberAvatar";
import { api, errorText, request } from "../../api/client";
import type { AgentProfile, Member, MemberInput, MemberToolName, ProfileInput, ProviderStatus } from "../../api/types";
import "./people.css";

const tools: ReadonlyArray<[MemberToolName, string]> = [
  ["list_members", "查看成员"], ["create_member", "创建成员"], ["send_message", "发送消息"],
  ["read_attachment", "读取聊天附件"], ["channel_todos", "维护频道待办"],
  ["publish_run_explanation", "公布运行说明"], ["create_task", "建立任务"], ["propose_task_decision", "提出待决事项"],
  ["confirm_work_input", "确认收到任务输入"], ["read_task_progress", "查看任务进展"],
  ["delegate_work", "协作委派"], ["handback_work", "回交工作"],
  ["list_workspace_directory", "查看工作区目录"], ["read_workspace_file", "读取工作区文件"], ["write_workspace_file", "写入工作区文件"],
  ["edit_workspace_file", "编辑工作区文件"], ["rename_workspace_file", "重命名工作区文件"], ["delete_workspace_file", "删除工作区文件"],
  ["search_skills", "搜索技能"], ["load_skill", "加载技能"],
  ["search_project_experiences", "搜索项目经验"], ["record_project_experience", "登记项目经验"], ["create_skill_draft", "生成项目技能草稿"],
];

function text(data: FormData, key: string) {
  return String(data.get(key) ?? "").trim() || undefined;
}
const skills = (data: FormData) => (text(data, "skills") ?? "").split(/[\n,，]/).map(item => item.trim()).filter(Boolean);

export function profileOptions(profiles: AgentProfile[] = []) {
  return profiles.filter(profile => !profile.archived_at).map(profile => [profile.id, profile.name] as const);
}

function Fields({ item, providers, focusName }: { item?: MemberInput | ProfileInput; providers: ProviderStatus[]; focusName: boolean }) {
  const providerList = useId();
  const [runner, setRunner] = useState(item?.provider_id ?? "");
  const pi = runner === "pi" ? providers.find(provider => provider.id === "pi") : undefined;
  const model = runner === item?.provider_id ? item.model : undefined;
  const current = piModelRef(pi?.pi_resolved_model);
  return <>
    <label>名称<input name="name" autoFocus={focusName} defaultValue={item?.name} /></label>
    <label>角色<textarea name="role" defaultValue={item?.role} rows={2} /></label>
    <label>运行器<input name="provider" value={runner} onChange={event => setRunner(event.currentTarget.value)} list={providerList} /></label>
    <datalist id={providerList}>{providers.filter(provider => provider.transport !== "pty" || provider.pty_agent).map(provider => <option key={provider.id} value={provider.id}>{provider.name}</option>)}</datalist>
    <PiModelSelect key={runner} label="模型" name="model" models={pi?.pi_models} initial={model} inherited={current}
      automatic={current ? `沿用运行器 · ${current}` : "沿用运行器默认模型"}>
      <label>模型<input name="model" defaultValue={model} /></label>
    </PiModelSelect>
    <label>推理级别<input name="thinking" defaultValue={item?.thinking_level} /></label>
    <label>技能（以逗号或换行分隔）<textarea name="skills" defaultValue={item?.skills?.join("\n")} rows={2} /></label>
    <details className="people-tools">
      <summary>工具权限</summary>
      <p className="muted">频道成员都可检索与回读本频道的历史。</p>
      <div className="people-switches">{tools.map(([tool, label]) => <label key={tool}>
        {label}<input type="checkbox" name="tools" value={tool} defaultChecked={item?.tools?.includes(tool)} />
      </label>)}</div>
    </details>
  </>;
}

const missingTools = "原工具权限包含已停用的工具，请明确选择可用的工具后保存。";

function peopleInput(data: FormData, previous?: MemberInput | ProfileInput) {
  if (!data.has("tools") && previous?.tools?.some(name => name !== "read_history" && !tools.some(([key]) => key === name))) return;
  return {
    name: text(data, "name"),
    role: text(data, "role"),
    provider_id: text(data, "provider"),
    model: String(data.get("model") ?? "").trim(),
    thinking_level: String(data.get("thinking") ?? "").trim(),
    skills: skills(data),
    tools: !data.has("tools") && previous?.tools?.includes("read_history") ? ["read_history" as const] : data.getAll("tools") as MemberToolName[],
  };
}

export function Members({ path, members, profiles, providers, error, onMention, onMutation, onInviteDone }: {
  path: string; members: Member[]; profiles: AgentProfile[]; providers: ProviderStatus[]; error?: string;
  onMention: (id: string) => void; onMutation: () => void;
  onInviteDone?: () => void;
}) {
  const [editor, setEditor] = useState<Member | "create" | null>(onInviteDone ? "create" : null);
  const directory = useRef<HTMLDivElement>(null);
  const [restore, setRestore] = useState<typeof editor>(null);
  const actionTrigger = useRef<HTMLButtonElement>(null);
  const [template, setTemplate] = useState("");
  const [action, setAction] = useState<{ id: string; kind: "avatar" | "leave" }>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const selected = profiles.find(profile => profile.id === template && !profile.archived_at);
  const unavailable = !!template && !selected;
  const editing = editor && editor !== "create" ? editor : undefined;

  function open(value: typeof editor) {
    setFailure("");
    setTemplate("");
    setAction(undefined);
    setEditor(value);
    const list = directory.current;
    const ownsFocus = list?.contains(document.activeElement) || document.activeElement === document.body;
    setRestore(!value && ownsFocus ? editor : null);
    if (onInviteDone && !value && list) {
      if (ownsFocus) list.closest("aside")?.focus({ preventScroll: true });
      onInviteDone();
    }
  }

  function openAction(id: string, kind: "avatar" | "leave", trigger: HTMLButtonElement) {
    setFailure("");
    actionTrigger.current = trigger;
    setAction({ id, kind });
  }

  function closeAction() {
    setAction(undefined);
    setFailure("");
    actionTrigger.current?.focus({ preventScroll: true });
  }

  async function mutate(fn: () => Promise<Member>) {
    setBusy(true);
    setFailure("");
    try {
      await fn();
      open(null);
      onMutation();
    } catch (error) { setFailure(errorText(error)); }
    finally { setBusy(false); }
  }

  const active = members.filter(member => member.status === "active");
  const former = members.filter(member => member.status === "left");

  const { actions, fallback } = useMemberActivity();

  return <div className="member-directory" ref={directory}>
    {!editor && <button className="member-add" autoFocus={restore === "create"} disabled={busy} onClick={() => open("create")}>
      <Icon name="invite" size={18} />添加成员
    </button>}
    {error && <p role="alert">{error}</p>}
    {!editor && !action && failure && <p role="alert">{failure}</p>}
    {editor && <form className="ws-form people-editor" key={editing?.id ?? "new"} onSubmit={event => {
      event.preventDefault();
      if (unavailable) return;
      const data = new FormData(event.currentTarget);
      const input = peopleInput(data, editing ?? selected);
      if (!input) return setFailure(missingTools);
      const body: MemberInput = {
        ...input,
        profile_id: editing?.profile_id ?? (template || undefined),
        lifecycle: data.get("lifecycle") === "temporary" ? "temporary" : "permanent",
        workspace: editing?.workspace,
      };
      if (body.profile_id && body.provider_id === "pi" && !body.model) body.use_runner_model = true;
      if (!body.name && !body.profile_id) { setFailure("请输入成员名称或选择预设模板。"); return; }
      const endpoint = editing ? `${path}/members/${encodeURIComponent(editing.id)}` : `${path}/members`;
      void mutate(() => request<Member>(endpoint, { method: editing ? "PATCH" : "POST", body }));
    }}>
      <h3>{editing ? "编辑成员" : "添加成员"}</h3>
      {!editing && <PeoplePicker label="预设模板" name="profile_id" autoFocus groupModels people={profiles}
        selected={template} onChange={id => { setTemplate(id); setFailure(""); }} placeholder="自定义" options={profileOptions(profiles)} />}
      {unavailable && <p role="alert">预设模板已不可用，请重新选择或改为自定义。</p>}
      <Fields focusName={!!editing} key={template} item={editing ?? selected} providers={providers} />
      <label>成员类型<select name="lifecycle" defaultValue={editing?.lifecycle ?? "permanent"}><option value="permanent">固定成员</option><option value="temporary">临时成员</option></select></label>
      {failure && <p role="alert">{failure}</p>}
      <div className="button-row">
        <button type="button" disabled={busy} onClick={() => open(null)}>关闭</button>
        <button disabled={busy || unavailable}>保存</button>
      </div>
    </form>}
    {!editor && [...active, ...former].map((member, index) => <Fragment key={member.id}>
      {(index === 0 || index === active.length) && <h3>
        {member.status === "active" ? `已加入 · ${active.length}` : `已退出 · ${former.length}`}
      </h3>}
      <article className="member-row" data-status={member.status}>
        <MemberAvatar member={member} activity={member.status === "active" ? actions.get(member.id) ?? fallback : undefined} onRecipient={() => onMention(member.id)} />
        <div className="member-identity">
          <MemberName id={member.id}>{member.name || "未命名成员"}</MemberName>
          <p>{member.status === "left" ? "已退出" : member.lifecycle === "temporary" ? "临时成员" : "固定成员"}</p>
          {member.status === "active" && actions.has(member.id) && <small>{actions.get(member.id)?.label}</small>}
          {member.role && <span>{member.role}</span>}
        </div>
        {member.status === "active" && <MemberMenu member={member} busy={busy}
          autoFocus={!!restore && restore !== "create" && restore.id === member.id} actions={[
            { label: `编辑${member.name || "成员"}`, icon: "edit", run: () => open(member) },
            { label: "更换头像", run: trigger => openAction(member.id, "avatar", trigger) },
            { label: `将${member.name || "该成员"}移出频道`, danger: true, run: trigger => openAction(member.id, "leave", trigger) },
          ]} />}
        {action?.id === member.id && member.status === "active" && action.kind === "avatar" &&
          <AvatarEditor id={member.id} onClose={closeAction} />}
        {action?.id === member.id && member.status === "active" && action.kind === "leave" && <div className="people-confirm" onKeyDown={event => {
          if (event.key !== "Escape" || busy) return;
          event.stopPropagation();
          closeAction();
        }}>
          <p>确认将{member.name || "该成员"}移出频道？{member.lifecycle === "temporary" && "退出后，未完结任务将暂停并进入待交接。"}</p>
          {failure && <p role="alert">{failure}</p>}
          <div className="button-row">
            <button autoFocus disabled={busy} onClick={closeAction}>取消</button>
            <button className="danger" disabled={busy} onClick={() => void mutate(() => request<Member>(`${path}/members/${encodeURIComponent(member.id)}`, { method: "DELETE" }))}>
              确认移出{member.name || "成员"}
            </button>
          </div>
        </div>}
      </article>
    </Fragment>)}
    {!editor && !members.length && !error && <div className="people-empty">
      <Icon name="members" size={36} />
      <p>暂无频道成员</p>
      <span>可从预设模板添加，也可以自定义角色和工具权限。</span>
    </div>}
  </div>;
}

export function Profiles({ profiles, providers, error, onMutation }: {
  profiles?: AgentProfile[]; providers: ProviderStatus[]; error?: string; onMutation: () => void;
}) {
  const [editor, setEditor] = useState<AgentProfile | "create" | null>(null);
  const [archiving, setArchiving] = useState("");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const editing = editor && editor !== "create" ? editor : undefined;
  const path = `${api}/agent-profiles`;

  async function mutate(operation: () => Promise<AgentProfile>) {
    setBusy(true);
    setFailure("");
    try {
      await operation();
      setEditor(null);
      setArchiving("");
      onMutation();
    } catch (error) { setFailure(errorText(error)); }
    finally { setBusy(false); }
  }

  function open(value: typeof editor) {
    setEditor(value);
    setArchiving("");
    setFailure("");
  }

  return <div className="workspace-page ws-stack profiles">
    <header className="page-heading">
      <h1><Icon name="profiles" size={24} />预设模板</h1>
      {!editor && <button className="primary" disabled={busy} onClick={() => open("create")}><Icon name="plus" size={16} /> 新建模板</button>}
    </header>
    {error && <p role="alert">{error}</p>}
    {!editor && failure && <p role="alert">{failure}</p>}
    {editor && <form className="ws-form people-editor" key={editing?.id ?? "new"} onSubmit={event => {
      event.preventDefault();
      const data = new FormData(event.currentTarget);
      const input = peopleInput(data, editing);
      if (!input) return setFailure(missingTools);
      const { name, role, provider_id, ...optional } = input;
      if (!name || !role || !provider_id) { setFailure("请输入名称、角色和运行器。"); return; }
      const body: ProfileInput = { name, role, provider_id, ...optional, permission_requirements: editing?.permission_requirements };
      void mutate(() => request<AgentProfile>(editing ? `${path}/${encodeURIComponent(editing.id)}` : path, { method: editing ? "PUT" : "POST", body }));
    }}>
      <h2>{editing ? "编辑模板" : "新建模板"}</h2>
      <Fields focusName item={editing} providers={providers} />
      {failure && <p role="alert">{failure}</p>}
      <div className="button-row">
        <button type="button" disabled={busy} onClick={() => open(null)}>关闭</button>
        <button disabled={busy}>保存模板</button>
      </div>
    </form>}
    {!editor && profiles && profiles.length > 0 && <div className="profile-list">
      <div className="profile-labels" aria-hidden="true"><span>名称和角色</span><span>运行器和模型</span></div>
      {profiles.map(profile => <article key={profile.id} className="profile-row" data-archived={!!profile.archived_at}>
        <div className="profile-identity">
          <Avatar id={profile.id} size={32} />
          <div><MemberName id={profile.id}>{profile.name}</MemberName><p>{profile.role}</p></div>
        </div>
        <div className="profile-provider">
          {providers.find(provider => provider.id === profile.provider_id)?.name ?? profile.provider_id}
          {profile.model && <p>{profile.model}</p>}
        </div>
        {profile.archived_at ? <span className="muted">已归档</span> : <div className="member-actions">
          <button className="icon-button" aria-label="编辑模板" title="编辑模板" disabled={busy} onClick={() => open(profile)}><Icon name="edit" size={17} /></button>
          <button className="icon-button" aria-label="归档" title="归档" disabled={busy} onClick={() => setArchiving(profile.id)}><Icon name="archive" size={17} /></button>
        </div>}
        {archiving === profile.id && !profile.archived_at && <div className="people-confirm">
          <p>确认归档「{profile.name}」？归档后，添加成员时无法选择此模板。</p>
          <div className="button-row">
            <button disabled={busy} onClick={() => setArchiving("")}>关闭</button>
            <button className="danger" disabled={busy} onClick={() => void mutate(() => request<AgentProfile>(`${path}/${encodeURIComponent(profile.id)}`, { method: "DELETE" }))}>确认归档</button>
          </div>
        </div>}
      </article>)}
      <p className="profile-count">共 {profiles.length} 个模板</p>
    </div>}
    {!editor && !error && !profiles && <p role="status">正在读取…</p>}
    {!editor && !error && profiles?.length === 0 && <div className="people-empty">
      <Icon name="profiles" size={40} />
      <p>暂无预设模板</p>
      <span>创建模板后，向频道添加成员时可以复用角色、运行器和工具权限。</span>
    </div>}
  </div>;
}
