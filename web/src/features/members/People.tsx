import { useState } from "react";
import { MemberAvatar } from "./MemberAvatar";
import { api, errorText, request } from "../../api/client";
import type { AgentProfile, GrantScope, Member, MemberInput, MemberToolName, ProfileInput, ProviderStatus } from "../../api/types";

const tools: ReadonlyArray<[MemberToolName, string]> = [
  ["list_members", "查看成员"], ["create_member", "创建成员"], ["send_message", "发送消息"],
  ["read_channel", "读取频道"], ["search_history", "搜索历史"], ["read_history", "读取历史"],
  ["publish_run_explanation", "公布运行说明"], ["create_task", "建立任务"], ["propose_task_decision", "提出待决事项"],
  ["confirm_work_input", "确认收到任务输入"], ["read_task_progress", "查看任务进展"],
  ["delegate_work", "协作委派"], ["handback_work", "回交工作"], ["submit_result", "提交成果"],
  ["publish_artifact", "发布成果"], ["read_artifact", "读取成果"], ["search_skills", "搜索技能"], ["load_skill", "加载技能"],
  ["search_project_experiences", "搜索项目经验"], ["record_project_experience", "登记项目经验"], ["create_skill_draft", "生成项目技能草稿"],
];

function text(data: FormData, key: string) {
  return String(data.get(key) ?? "").trim() || undefined;
}
const skills = (data: FormData) => (text(data, "skills") ?? "").split(/[\n,，]/).map(item => item.trim()).filter(Boolean);

export function profileOptions(profiles: AgentProfile[] = []) {
  return profiles.filter(profile => !profile.archived_at).map(profile => [profile.id, profile.name] as const);
}

function Fields({ item, providers }: { item?: MemberInput | ProfileInput; providers: ProviderStatus[] }) {
  return <>
    <label>名称<input name="name" defaultValue={item?.name} /></label>
    <label>角色<textarea name="role" defaultValue={item?.role} rows={2} /></label>
    <label>运行器<input name="provider" defaultValue={item?.provider_id} list="member-providers" /></label>
    <datalist id="member-providers">{providers.filter(provider => provider.transport !== "pty" || provider.pty_agent).map(provider => <option key={provider.id} value={provider.id}>{provider.name}</option>)}</datalist>
    <label>模型<input name="model" defaultValue={item?.model} /></label>
    <label>推理级别<input name="thinking" defaultValue={item?.thinking_level} /></label>
    <label>技能（以逗号或换行分隔）<textarea name="skills" defaultValue={item?.skills?.join("\n")} rows={2} /></label>
    <details><summary>工具权限</summary><div className="choice-grid">{tools.map(([tool, label]) => <label key={tool}><input type="checkbox" name="tools" value={tool} defaultChecked={item?.tools?.includes(tool)} /> {label}</label>)}</div></details>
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
    tools: data.getAll("tools") as MemberToolName[],
  };
}

export function Members({ path, members, profiles, providers, error, onMention, onMutation }: {
  path: string; members: Member[]; profiles: AgentProfile[]; providers: ProviderStatus[]; error?: string;
  onMention: (id: string) => void; onMutation: () => void;
}) {
  const [editor, setEditor] = useState<Member | "create" | null>(null);
  const [template, setTemplate] = useState("");
  const [leave, setLeave] = useState<Member | null>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const selected = profiles.find(profile => profile.id === template);
  const editing = editor && editor !== "create" ? editor : undefined;

  function open(value: typeof editor) {
    setFailure("");
    setTemplate("");
    setLeave(null);
    setEditor(value);
  }

  async function mutate(fn: () => Promise<Member>) {
    setBusy(true);
    setFailure("");
    try {
      await fn();
      setEditor(null);
      setLeave(null);
      onMutation();
    } catch (error) { setFailure(errorText(error)); }
    finally { setBusy(false); }
  }

  return <div className="ws-stack">
    <button onClick={() => open("create")}>添加成员</button>
    {error && <p role="alert">{error}</p>}
    {failure && <p role="alert">{failure}</p>}
    {editor && <form className="ws-form" key={editing?.id ?? "new"} onSubmit={event => {
      event.preventDefault();
      const data = new FormData(event.currentTarget);
      const body: MemberInput = {
        ...peopleInput(data),
        profile_id: editing?.profile_id ?? (template || undefined),
        lifecycle: data.get("lifecycle") === "temporary" ? "temporary" : "permanent",
        workspace: String(data.get("workspace") ?? "").trim(),
      };
      if (!body.name && !body.profile_id) { setFailure("请输入成员名称或选择预设模板。"); return; }
      const endpoint = editing ? `${path}/members/${encodeURIComponent(editing.id)}` : `${path}/members`;
      void mutate(() => request<Member>(endpoint, { method: editing ? "PATCH" : "POST", body }));
    }}>
      <h3>{editing ? "编辑成员" : "添加成员"}</h3>
      {!editing && <label>预设模板<select value={template} onChange={event => setTemplate(event.target.value)}><option value="">自定义</option>{profileOptions(profiles).map(([id, name]) => <option key={id} value={id}>{name}</option>)}</select></label>}
      <Fields key={template} item={editing ?? selected} providers={providers} />
      <label>成员类型<select name="lifecycle" defaultValue={editing?.lifecycle ?? "permanent"}><option value="permanent">固定成员</option><option value="temporary">临时成员</option></select></label>
      <label>执行目录<input name="workspace" defaultValue={editing?.workspace} /></label>
      <div className="button-row"><button disabled={busy}>保存</button><button type="button" onClick={() => open(null)}>关闭</button></div>
    </form>}
    {members.map(member => <article key={member.id} className="person-card">
      <header>
        <MemberAvatar member={member} onRecipient={() => onMention(member.id)} />
        <div><strong>{member.name ?? member.id}</strong><p className="muted">{member.status === "left" ? "已退出" : member.lifecycle === "temporary" ? "临时成员" : "固定成员"}</p></div>
      </header>
      {member.role && <p>{member.role}</p>}
      {member.status === "active" && <div className="button-row">
        <button onClick={() => open(member)}>编辑</button>
        <button onClick={() => { open(null); setLeave(member); }}>退出频道</button>
      </div>}
      {leave?.id === member.id && <div className="ws-stack">
        <p>{member.lifecycle === "temporary" ? "退出后，未完结任务将暂停并进入待交接。" : `确认让 ${member.name ?? member.id} 退出频道？`}</p>
        <div className="button-row"><button disabled={busy} onClick={() => void mutate(() => request<Member>(`${path}/members/${encodeURIComponent(member.id)}`, { method: "DELETE" }))}>确认退出</button><button onClick={() => setLeave(null)}>关闭</button></div>
      </div>}
    </article>)}
    {!members.length && !error && <p className="muted">暂无频道成员</p>}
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

  return <div className="workspace-page ws-stack">
    <header className="page-heading"><h1>预设模板</h1><button onClick={() => { setEditor("create"); setFailure(""); }}>新建模板</button></header>
    {(error || failure) && <p role="alert">{error || failure}</p>}
    {editor && <form className="ws-form" key={editing?.id ?? "new"} onSubmit={event => {
      event.preventDefault();
      const data = new FormData(event.currentTarget);
      const { name, role, provider_id, ...optional } = peopleInput(data);
      if (!name || !role || !provider_id) { setFailure("请输入名称、角色和运行器。"); return; }
      const body: ProfileInput = { name, role, provider_id, ...optional, permission_requirements: data.getAll("permissions") as GrantScope[] };
      void mutate(() => request<AgentProfile>(editing ? `${path}/${encodeURIComponent(editing.id)}` : path, { method: editing ? "PUT" : "POST", body }));
    }}>
      <Fields item={editing} providers={providers} />
      <fieldset><legend>所需目录授权</legend>
        <label><input type="checkbox" name="permissions" value="read_only" defaultChecked={editing?.permission_requirements?.includes("read_only")} /> 只读</label>
        <label><input type="checkbox" name="permissions" value="read_write" defaultChecked={editing?.permission_requirements?.includes("read_write")} /> 读写</label>
      </fieldset>
      <div className="button-row"><button disabled={busy}>保存模板</button><button type="button" onClick={() => setEditor(null)}>关闭</button></div>
    </form>}
    {profiles?.map(profile => <article key={profile.id} className="person-card">
      <header><strong>{profile.name}</strong>{profile.archived_at && <span className="muted">已归档</span>}</header>
      <p>{profile.role}</p>
      <p className="muted">{providers.find(provider => provider.id === profile.provider_id)?.name ?? profile.provider_id}{profile.model ? ` · ${profile.model}` : ""}</p>
      {!profile.archived_at && <div className="button-row"><button onClick={() => { setEditor(profile); setFailure(""); }}>编辑模板</button><button onClick={() => setArchiving(profile.id)}>归档</button></div>}
      {archiving === profile.id && <div className="button-row"><button disabled={busy} onClick={() => void mutate(() => request<AgentProfile>(`${path}/${encodeURIComponent(profile.id)}`, { method: "DELETE" }))}>确认归档</button><button onClick={() => setArchiving("")}>关闭</button></div>}
    </article>)}
    {profiles?.length === 0 && <p className="muted">暂无预设模板</p>}
  </div>;
}
