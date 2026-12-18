import { Fragment, useRef, useState } from "react";
import { ChoiceSelect } from "../ChoiceSelect";
import { ModelFields } from "./ModelFields";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { useMemberActivity } from "./MemberActivity";
import { LiveStep, runTarget } from "../chat/LiveActivity";
import { recipientNames } from "../chat/mentions";
import { PeoplePicker } from "../operations/PeoplePicker";
import { AvatarEditor } from "./AvatarEditor";
import { MemberAvatar, MemberMenu, MemberNameTrigger } from "./MemberAvatar";
import { api, errorText, request } from "../../api/client";
import type { AgentProfile, Member, MemberInput, ProfileInput, ProviderStatus } from "../../api/types";
import { statusTone } from "../../ui/format";
import "./people.css";

function text(data: FormData, key: string) {
  return String(data.get(key) ?? "").trim() || undefined;
}
const skills = (data: FormData) => (text(data, "skills") ?? "").split(/[\n,，]/).map(item => item.trim()).filter(Boolean);

export function profileOptions(profiles: AgentProfile[] = []) {
  return profiles.filter(profile => !profile.archived_at).map(profile => [profile.id, profile.name] as const);
}

function Fields({ item, providers, focusName }: { item?: MemberInput | ProfileInput; providers: ProviderStatus[]; focusName: boolean }) {
  const [selection, setRunner] = useState<string>();
  const runner = selection ?? item?.provider_id ?? "";
  const agents = providers.filter(provider => provider.transport !== "pty" || provider.pty_agent)
    .map(provider => ({ value: provider.id, label: provider.name || provider.id,
      detail: provider.install === "missing" ? "未安装" : provider.install === "incompatible" ? "不兼容" : provider.version }));
  return <>
    <label>名称<input name="name" autoFocus={focusName} placeholder="例如：后端工程师" defaultValue={item?.name} /></label>
    <label>角色<textarea name="role" placeholder="描述职责、偏好与协作边界" defaultValue={item?.role} rows={2} /></label>
    <ChoiceSelect label="Agent" name="provider" placeholder="选择 Agent" searchable
      value={runner} options={agents} onChange={setRunner} />
    <ModelFields key={runner} provider={providers.find(provider => provider.id === runner)}
      initial={selection === undefined ? item : undefined} />
    <label>技能（以逗号或换行分隔）<textarea name="skills" placeholder="例如：go, sqlite, review" defaultValue={item?.skills?.join("\n")} rows={2} /></label>
  </>;
}

function peopleInput(data: FormData) {
  return {
    name: text(data, "name"),
    role: text(data, "role"),
    provider_id: text(data, "provider"),
    model: String(data.get("model") ?? "").trim(),
    thinking_level: String(data.get("thinking") ?? "").trim(),
    skills: skills(data),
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

  const { actions, fallback, runs, fresh } = useMemberActivity();
  const labels = recipientNames(members);
  function progress(member: Member) {
    const action = actions.get(member.id);
    if (!action) return;
    const activeRuns = [...runs.values()].filter(run => !run.closed && run.member_id === member.id);
    const label = labels.get(member.id)?.recipient ?? "成员";
    const tone = statusTone(action.mood === "question" ? "waiting" : action.mood);
    return <>
      {(!activeRuns.length || action.mood === "question" || action.mood === "blocked" || action.mood === "unknown") &&
        <small className="ui-badge member-status" data-tone={tone === "neutral" ? undefined : tone}>{action.label}</small>}
      {activeRuns.map(run => <LiveStep key={run.turn_id} run={run} fresh={fresh}
        target={runTarget(run, label, activeRuns.length > 1)} />)}
    </>;
  }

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
      const input = peopleInput(data);
      const body: MemberInput = {
        ...input,
        profile_id: editing?.profile_id ?? (template || undefined),
        lifecycle: data.get("lifecycle") === "temporary" ? "temporary" : "permanent",
      };
      if (body.profile_id && !body.model) body.use_runner_model = true;
      if (body.profile_id && !body.thinking_level) body.use_runner_thinking_level = true;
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
        <button type="button" className="button-secondary" disabled={busy} onClick={() => open(null)}>关闭</button>
        <button className="primary" disabled={busy || unavailable}>保存</button>
      </div>
    </form>}
    {!editor && [...active, ...former].map((member, index) => <Fragment key={member.id}>
      {(index === 0 || index === active.length) && <h3>
        {member.status === "active" ? `已加入 · ${active.length}` : `已退出 · ${former.length}`}
      </h3>}
      <article className="member-row" data-status={member.status}>
        <MemberAvatar member={member} activity={member.status === "active" ? actions.get(member.id) ?? fallback : undefined} onRecipient={() => onMention(member.id)} />
        <div className="member-identity">
          <MemberNameTrigger member={member} onRecipient={() => onMention(member.id)}>
            <MemberName id={member.id}>{member.name || "未命名成员"}</MemberName>
          </MemberNameTrigger>
          <p className="ui-badge member-lifecycle">{member.status === "left" ? "已退出" : member.lifecycle === "temporary" ? "临时成员" : "固定成员"}</p>
          {member.status === "active" && progress(member)}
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
            <button type="button" className="button-secondary" autoFocus disabled={busy} onClick={closeAction}>取消</button>
            <button type="button" className="danger-solid" disabled={busy} onClick={() => void mutate(() => request<Member>(`${path}/members/${encodeURIComponent(member.id)}`, { method: "DELETE" }))}>
              确认移出{member.name || "成员"}
            </button>
          </div>
        </div>}
      </article>
    </Fragment>)}
    {!editor && !members.length && !error && <div className="people-empty">
      <Icon name="members" size={36} />
      <p>暂无频道成员</p>
      <span>可从预设模板添加，也可以自定义角色。</span>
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
      <h1><Icon name="profiles" size={20} />预设模板</h1>
      {!editor && <button className="primary" disabled={busy} onClick={() => open("create")}><Icon name="plus" size={16} /> 新建模板</button>}
    </header>
    {error && <p role="alert">{error}</p>}
    {!editor && failure && <p role="alert">{failure}</p>}
    {editor && <div className="ui-card profile-editor-card"><form className="ws-form people-editor" key={editing?.id ?? "new"} onSubmit={event => {
      event.preventDefault();
      const data = new FormData(event.currentTarget);
      const input = peopleInput(data);
      const { name, role, provider_id, ...optional } = input;
      if (!name || !role || !provider_id) { setFailure("请填写名称和角色，并选择 Agent。"); return; }
      const body: ProfileInput = { name, role, provider_id, ...optional };
      void mutate(() => request<AgentProfile>(editing ? `${path}/${encodeURIComponent(editing.id)}` : path, { method: editing ? "PUT" : "POST", body }));
    }}>
      <h2>{editing ? "编辑模板" : "新建模板"}</h2>
      <Fields focusName item={editing} providers={providers} />
      {failure && <p role="alert">{failure}</p>}
      <div className="button-row">
        <button type="button" className="button-secondary" disabled={busy} onClick={() => open(null)}>关闭</button>
        <button className="primary" disabled={busy}>保存模板</button>
      </div>
    </form></div>}
    {!editor && profiles && profiles.length > 0 && <div className="profile-list">
      <div className="profile-labels" aria-hidden="true"><span>名称和角色</span><span>Agent 和模型</span></div>
      {profiles.map(profile => <article key={profile.id} className="profile-row" data-archived={!!profile.archived_at}>
        <div className="profile-identity">
          <Avatar id={profile.id} size={32} />
          <div><MemberName id={profile.id}>{profile.name}</MemberName><p>{profile.role}</p></div>
        </div>
        <div className="profile-provider">
          {providers.find(provider => provider.id === profile.provider_id)?.name ?? profile.provider_id}
          {profile.model && <p>{profile.model}</p>}
        </div>
        {profile.archived_at ? <span className="muted ui-badge">已归档</span> : <div className="member-actions">
          <button className="icon-button" aria-label="编辑模板" title="编辑模板" disabled={busy} onClick={() => open(profile)}><Icon name="edit" size={17} /></button>
          <button className="icon-button" aria-label="归档" title="归档" disabled={busy} onClick={() => setArchiving(profile.id)}><Icon name="archive" size={17} /></button>
        </div>}
        {archiving === profile.id && !profile.archived_at && <div className="people-confirm">
          <p>确认归档「{profile.name}」？归档后，添加成员时无法选择此模板。</p>
          <div className="button-row">
            <button type="button" className="button-secondary" disabled={busy} onClick={() => setArchiving("")}>取消</button>
            <button type="button" className="danger-solid" disabled={busy} onClick={() => void mutate(() => request<AgentProfile>(`${path}/${encodeURIComponent(profile.id)}`, { method: "DELETE" }))}>确认归档</button>
          </div>
        </div>}
      </article>)}
      <p className="profile-count">共 {profiles.length} 个模板</p>
    </div>}
    {!editor && !error && !profiles && <p role="status">正在读取…</p>}
    {!editor && !error && profiles?.length === 0 && <div className="people-empty">
      <Icon name="profiles" size={40} />
      <p>暂无预设模板</p>
      <span>创建模板后，向频道添加成员时可以复用角色、Agent 和模型。</span>
    </div>}
  </div>;
}
