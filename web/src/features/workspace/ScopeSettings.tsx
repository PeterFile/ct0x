import { useId, useLayoutEffect, useRef, useState, type FormEvent } from "react";
import { errorText, request } from "../../api/client";
import { projectChatWarning } from "./writeDetails";
import { useCatalog, useQuery } from "../../api/queries";
import type { Channel, Member, Policy, Project, Scope, ScopeDeleteInput, ScopeDeleteReceipt, ScopeUpdate } from "../../api/types";
import { Icon } from "../../Icon";
import { Select } from "../../ui/Select";
import { useDialogEntry } from "../../ui/Dialog";
import { deferredDialog } from "../../ui/deferredView";

const RepositorySettings = deferredDialog("项目仓库", () => import("./RepositorySettings"));

export type Settings = { path: string; confirm?: boolean } & (
  | { type: "project"; target: Project }
  | { type: "channel"; target: Channel; parentArchived?: boolean }
);

type Props = {
  settings: Settings;
  parentArchived: boolean;
  onClose: () => void;
  onOpenMembers?: () => void;
  onMutation: (type: Settings["type"]) => void;
  onDeleted: (scope: Scope) => void;
};

function memberLabel(member: Member, candidates: Member[]) {
  const name = member.name || "成员";
  const peers = candidates.filter(other => other.id !== member.id && (other.name || "成员") === name);
  if (!peers.length) return name;
  let n = 6;
  while (n < member.id.length && peers.some(other => other.id.slice(-n) === member.id.slice(-n))) n++;
  return `${name} ${member.role || "成员"} ${member.id.slice(-n)}`;
}

function DefaultMember({ channel, path, selected, onSelect, busy, onAdd }: {
  channel: Channel; path: string; selected: string; onSelect: (id: string) => void; busy: boolean; onAdd?: () => void;
}) {
  const hint = useId();
  const [revision, setRevision] = useState(0);
  const available = useCatalog<Member>(path + "/members", revision);
  const policy = useQuery<Policy>(path + "/policy", revision);
  const roster = available.revision === revision ? available : undefined;
  const rules = "revision" in policy && policy.revision === revision ? policy : undefined;
  const error = roster?.error || rules?.error;
  const members = roster?.data;
  const ready = !error && members !== undefined && rules?.data !== undefined;
  const allowed = rules?.data?.allowed_worker_ids;
  const eligible = ready ? members.filter(member => member.project_id === channel.project_id && member.channel_id === channel.id &&
    member.status === "active" && !member.task_id && (!allowed?.length || allowed.includes(member.id))) : [];
  const current = channel.default_chat_member_id ?? "";
  const previous = eligible.find(member => member.id === current);
  const original = previous ? memberLabel(previous, eligible) : current ? "当前接话人不可用" : "尚未指定";
  return <div className="tree-default">
    <label className="ws-field">
      <span className="ws-field-label">默认接话人</span>
      <Select name="default_chat_member_id" value={selected} aria-describedby={hint}
        disabled={busy || !eligible.length} onChange={event => onSelect(event.currentTarget.value)}>
        {!ready ? <option disabled value={selected}>{error ? "接话人读取失败" : "正在读取接话人"}</option> : <>
          {!previous && <option value={current} disabled>{original}</option>}
          {selected !== current && !eligible.some(member => member.id === selected) &&
            <option value={selected} disabled>原选择不可用，请重新选择</option>}
          {eligible.map(member => <option key={member.id} value={member.id}>{memberLabel(member, eligible)}</option>)}
        </>}
      </Select>
    </label>
    <small id={hint}>默认接话人同时管理频道。改选不改变任务负责人。</small>
    {ready && selected !== current && <small>改选前 {original}</small>}
    {error && <div role="alert">
      {roster?.error && <p>成员读取失败：{roster.error}</p>}
      {rules?.error && <p>频道策略读取失败：{rules.error}</p>}
      <button type="button" className="button-link" disabled={busy} onClick={() => setRevision(n => n + 1)}>重新读取接话人</button>
    </div>}
    {ready && !eligible.length && <div className="tree-no-member">
      <p>{onAdd ? "暂无可用接话人。请添加成员或检查频道名单。" : `暂无可用接话人。请到「${channel.name}」的频道管理检查名单或添加成员。`}</p>
      {onAdd && <button type="button" className="button-link" disabled={busy} onClick={onAdd}>添加成员</button>}
    </div>}
  </div>;
}

export function ScopeSettings({ settings, parentArchived, onClose, onOpenMembers, onMutation, onDeleted }: Props) {
  const { type, target, path } = settings;
  const kind = type === "project" ? "项目" : "频道";
  const current = settings.type === "channel" ? settings.target.default_chat_member_id ?? "" : "";
  const [name, setName] = useState(target.name);
  const [description, setDescription] = useState(target.description ?? "");
  const [member, setMember] = useState(current);
  const [confirmation, setConfirmation] = useState<string | undefined>(settings.confirm ? "" : undefined);
  const [failure, setFailure] = useState("");
  const [invalid, setInvalid] = useState(false);
  const [leaving, setLeaving] = useState<"close" | "members" | "archive">();
  const [busy, setBusy] = useState(false);
  const [repositoryTrigger, setRepositoryTrigger, repositoryKey] = useDialogEntry<HTMLButtonElement>();
  const modal = useRef<HTMLDialogElement>(null);
  const field = useRef<HTMLInputElement>(null);
  const title = useId();
  const info = useId();
  const issue = useId();
  const archived = !!target.archived_at;
  const editable = !parentArchived && !archived;
  const removing = confirmation !== undefined;
  const mismatch = !!confirmation && confirmation !== target.name;
  const dirty = name !== target.name || description !== (target.description ?? "") || member !== current;
  const reveal = !editable || name !== target.name;
  const scope = type === "project" ? "全部频道及其中的消息、任务和附件" : "频道内的消息、任务和附件";

  useLayoutEffect(() => {
    const dialog = modal.current!;
    dialog.showModal();
    return () => dialog.close();
  }, []);

  useLayoutEffect(() => {
    const target = leaving ? modal.current?.querySelector<HTMLButtonElement>(".tree-discard button") :
      field.current ?? modal.current?.querySelector<HTMLButtonElement>(".ui-dialog-header button");
    target?.focus();
  }, [removing, leaving, editable]);

  function leave(action: NonNullable<typeof leaving>) {
    if (busy) return;
    if (leaving && action === "close") return setLeaving(undefined);
    if (dirty) return setLeaving(action);
    finish(action);
  }

  function finish(action: NonNullable<typeof leaving>) {
    if (busy) return;
    if (action === "archive") {
      setLeaving(undefined);
      void update({ archived: !archived });
      return;
    }
    onClose();
    if (action === "members") onOpenMembers?.();
  }

  async function update(body: ScopeUpdate) {
    if (busy || parentArchived || (archived && body.archived !== false)) return;
    setFailure("");
    setBusy(true);
    try {
      await request<Project | Channel>(path, { method: "PATCH", body });
      onMutation(type);
      onClose();
    } catch (error) {
      const action = body.archived == null ? "保存" : body.archived ? "归档" : "恢复";
      setFailure(`${action}失败：${errorText(error)}`);
    } finally {
      setBusy(false);
    }
  }

  async function remove() {
    if (confirmation !== target.name) return;
    setBusy(true);
    setFailure("");
    try {
      const body: ScopeDeleteInput = { confirm_name: confirmation };
      const result = await request<ScopeDeleteReceipt>(path, { method: "DELETE", body });
      onClose();
      onDeleted(result.scope);
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  function requireName() {
    setInvalid(true);
    field.current?.focus();
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || leaving) return;
    if (removing) return void remove();
    if (!editable) return;
    if (!name.trim()) return requireName();
    const body: ScopeUpdate = {};
    if (name.trim() !== target.name) body.name = name.trim();
    if (description !== (target.description ?? "")) body.description = description;
    if (type === "channel" && member !== current) {
      const select = event.currentTarget.querySelector("select");
      if (!select || select.disabled || select.value !== member || select.selectedOptions[0]?.disabled) {
        return setFailure("请重新核对默认接话人。");
      }
      body.default_chat_member_id = member;
    }
    if (!Object.keys(body).length) onClose();
    else void update(body);
  }

  return <dialog className="ui-dialog tree-modal" ref={modal} aria-labelledby={title} onCancel={event => {
    event.preventDefault();
    leave("close");
  }} onClick={event => { if (event.target === event.currentTarget) leave("close"); }}>
    <form className="tree-modal-form" onSubmit={save}>
      <header className="ui-dialog-header">
        <h2 id={title}>{removing ? "永久删除" + kind : kind + "设置"}{!removing && reveal && <span>{target.name}</span>}</h2>
        <button type="button" className="icon-button" disabled={busy || !!leaving} aria-label="关闭弹窗"
          onClick={() => leave("close")}><Icon name="close" size={16} /></button>
      </header>
      <div className="ui-dialog-body ws-form" inert={!!leaving}>
        {removing ? <>
          <div className="tree-delete-copy" id={info}>
            <p>将永久删除{type === "project" ? "项目、全部频道及其中的消息、任务和附件" : "频道及其中的消息、任务和附件"}。</p>
            <p>审计记录与本机项目目录会保留。</p>
            {type === "project" && <p>{projectChatWarning}</p>}
          </div>
          <label>
            <span className="ws-field-label">输入名称 <strong className="scope-confirm-name">{target.name}</strong> 确认</span>
            <input key="confirm" type="text" name="confirm_name" ref={field} required disabled={busy} autoComplete="off"
              aria-describedby={info + (mismatch || failure ? " " + issue : "")} aria-invalid={mismatch || undefined}
              value={confirmation} onChange={event => { setConfirmation(event.target.value); setFailure(""); }} />
          </label>
          {(failure || mismatch) && <p role="alert" className="tree-field-error" id={issue}>{failure || "请核对完整名称及首尾空格。"}</p>}
        </> : <>
          {parentArchived ? <p>所属项目已归档，频道历史只读。请先在项目设置中恢复项目。</p> :
            archived ? <p>{kind}已归档，历史只读。恢复后可继续协作。</p> : <>
              <label>
                <span className="ws-field-label">名称<span className="ws-required" aria-hidden="true">*</span></span>
                <input key="name" name="name" ref={field} value={name} required disabled={busy}
                  aria-invalid={invalid || undefined} aria-describedby={invalid ? issue : undefined}
                  onInvalid={event => { event.preventDefault(); requireName(); }}
                  onChange={event => { setInvalid(false); setName(event.target.value); }} />
              </label>
              {invalid && <p role="alert" id={issue} className="tree-field-error">请输入名称。</p>}
              <label>
                <span className="ws-field-label">简介（可选）</span>
                <input name="description" value={description} disabled={busy} onChange={event => setDescription(event.target.value)} />
              </label>
              {settings.type === "project" && <div className="page-heading tree-repositories">
                <span className="ws-field-label">Git 仓库与初始化脚本</span>
                <button type="button" className="button-secondary" disabled={busy}
                  onClick={event => setRepositoryTrigger(event.currentTarget)}>管理仓库</button>
              </div>}
              {settings.type === "channel" && <DefaultMember channel={settings.target} path={path} selected={member} busy={busy}
                onSelect={setMember} onAdd={onOpenMembers && (() => leave("members"))} />}
            </>}
          {failure && <p role="alert">{failure}</p>}
          <div className="tree-danger-row">
            <small>{scope}将一并删除。</small>
            <button type="button" className="danger-ghost" disabled={busy} aria-description="进入名称确认" onClick={() => {
              setFailure("");
              setConfirmation("");
            }}>永久删除{kind}</button>
          </div>
        </>}
      </div>
      <footer className="ui-dialog-footer tree-settings-footer">
        {leaving ? <div className="tree-discard">
          <p role="alert">{leaving === "archive" ? "只归档，不保存本次修改。" : leaving === "members" ? "前往添加成员会放弃本次修改。" : "关闭会放弃未保存的修改。"}</p>
          <button type="button" className="button-secondary" onClick={() => setLeaving(undefined)}>继续编辑</button>
          <button type="button" className="danger" onClick={() => finish(leaving)}>
            {leaving === "archive" ? "确认归档" : leaving === "members" ? "放弃并前往" : "放弃修改"}
          </button>
        </div> : removing ? <>
          <button type="button" className="button-secondary" disabled={busy} onClick={() => { setConfirmation(undefined); setFailure(""); }}>返回设置</button>
          <button type="submit" className="danger-solid" disabled={busy || confirmation !== target.name}>确认永久删除</button>
        </> : <>
          {!parentArchived && <div className="tree-archive-controls">
            <button type="button" className="button-link" disabled={busy} aria-describedby={editable ? info : undefined}
              onClick={() => leave("archive")}>{archived ? "恢复" : "归档"}</button>
            {editable && <small id={info}>{dirty ? "归档不会保存上面的修改" : "归档后历史只读，可在此恢复"}</small>}
          </div>}
          <button type="button" className="button-ghost" data-compact={editable} disabled={busy} onClick={() => leave("close")}>关闭</button>
          {editable && <button type="submit" className="primary" disabled={busy}>保存</button>}
        </>}
      </footer>
    </form>
    {repositoryTrigger && settings.type === "project" && <RepositorySettings key={repositoryKey} project={settings.target} path={path + "/repositories"}
      trigger={repositoryTrigger} onClose={() => setRepositoryTrigger(undefined)} onMutation={() => onMutation("project")} />}
  </dialog>;
}
