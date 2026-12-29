import { useId, useLayoutEffect, useRef, useState } from "react";
import { errorText, request } from "../../api/client";
import { projectChatWarning } from "./writeDetails";
import { useCatalog, useQuery } from "../../api/queries";
import type { Channel, Member, Policy, Project, Scope, ScopeDeleteInput, ScopeDeleteReceipt, ScopeUpdate } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import { DialogSurface, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { deferredDialog } from "../../ui/deferredView";
import { Input } from "../../ui/Input";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";

const RepositorySettings = deferredDialog("项目仓库", () => import("./RepositorySettings"));

export type Settings = { path: string; confirm?: boolean; trigger?: HTMLElement | null } & (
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

function DefaultMember({ channel, path, current, selected, onSelect, busy, onAdd, memberRevision = 0 }: {
  channel: Channel; path: string; current: string; selected: string; onSelect: (id: string) => void;
  busy: boolean; onAdd?: () => void; memberRevision?: number;
}) {
  const hint = useId();
  const issue = useId();
  const group = useRef<HTMLDivElement>(null);
  const [retry, setRetry] = useState(0);
  const revision = memberRevision + retry;
  const available = useCatalog<Member>(path + "/members", revision);
  const policy = useQuery<Policy>(path + "/policy", revision);
  const roster = available.revision === revision ? available : undefined;
  const rules = "revision" in policy && policy.revision === revision ? policy : undefined;
  const error = roster?.error || rules?.error;
  const placeholder = error ? "接话人读取失败" : "正在读取接话人";
  const members = roster?.data;
  const ready = !error && members !== undefined && rules?.data !== undefined;
  const allowed = rules?.data?.allowed_worker_ids;
  const eligible = ready ? members.filter(member => member.project_id === channel.project_id && member.channel_id === channel.id &&
    member.status === "active" && !member.task_id && (!allowed?.length || allowed.includes(member.id))) : [];
  const previous = eligible.find(member => member.id === current);
  const original = previous ? memberLabel(previous, eligible) : current ? "当前接话人不可用" : "尚未指定";
  return <div ref={group} role="group" aria-label="接话人设置" tabIndex={-1} className="tree-default">
    <label className="ws-field">
      <span className="ws-field-label">默认接话人</span>
      <Select name="default_chat_member_id" value={selected} aria-describedby={hint}
        disabled={busy || !eligible.length} onChange={event => onSelect(event.currentTarget.value)}>
        {!ready ? <option key={placeholder} disabled value={selected}>{placeholder}</option> : <>
          {!previous && <option value={current} disabled>{original}</option>}
          {selected !== current && !eligible.some(member => member.id === selected) &&
            <option value={selected} disabled>原选择不可用，请重新选择</option>}
          {eligible.map(member => <option key={member.id} value={member.id}>{memberLabel(member, eligible)}</option>)}
        </>}
      </Select>
    </label>
    <small id={hint}>默认接话人同时管理频道。改选不改变任务负责人。</small>
    {ready && selected !== current && <small>改选前 {original}</small>}
    {error && <AlertBanner size="sm" variant="danger" title={<span id={issue}>
      {roster?.error && <span>成员读取失败：{roster.error}</span>}
      {roster?.error && rules?.error && <br />}
      {rules?.error && <span>频道策略读取失败：{rules.error}</span>}
    </span>} action={{ label: "重新读取接话人", describedBy: issue, disabled: busy, onClick: () => {
      group.current?.focus({ preventScroll: true });
      setRetry(n => n + 1);
    } }} />}
    {ready && !eligible.length && <EmptyState compact announce={false}
      title={onAdd ? "暂无可用接话人。请添加成员或检查频道名单。" : `暂无可用接话人。请到「${channel.name}」，点击顶部的频道成员头像组检查名单或添加成员。`}>
      {onAdd && <Button type="button" variant="link" disabled={busy} onClick={onAdd}>添加成员</Button>}
    </EmptyState>}
  </div>;
}

export type ChannelDraft = Omit<ScopeUpdate, "archived">;

function useScopeEditor(settings: Settings, parentArchived: boolean, onMutation: Props["onMutation"],
  { onDismiss, drafts }: { onDismiss?: () => void; drafts?: Map<string, ChannelDraft> }) {
  const { type, target, path } = settings;
  const kind = type === "project" ? "项目" : "频道";
  const archived = !!target.archived_at;
  const editable = !parentArchived && !archived;
  const [localDraft, setLocalDraft] = useState<ChannelDraft>({});
  const draft: ChannelDraft = drafts ? drafts.get(path) ?? {} : localDraft;
  const [saved, setSaved] = useState<{ target: Channel | Project; body: ScopeUpdate }>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [invalid, setInvalid] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  const issue = useId();
  const pending = saved?.target === target ? saved.body : undefined;
  const originalName = pending?.name ?? target.name;
  const originalDescription = pending?.description ?? target.description ?? "";
  const current = pending?.default_chat_member_id ?? (settings.type === "channel" ? settings.target.default_chat_member_id ?? "" : "");
  const name = draft.name ?? originalName;
  const description = draft.description ?? originalDescription;
  const member = draft.default_chat_member_id ?? current;
  const dirty = name !== originalName || description !== originalDescription || member !== current;

  function setDraft(next: ChannelDraft) {
    if (Object.keys(next).length) drafts?.set(path, next);
    else drafts?.delete(path);
    setLocalDraft(next);
  }

  function discard() {
    setInvalid(false);
    setFailure("");
    setDraft({});
  }

  function change(next: ChannelDraft) {
    setFailure("");
    const patch = { ...draft, ...next };
    if (patch.name === originalName) delete patch.name;
    if (patch.description === originalDescription) delete patch.description;
    if (patch.default_chat_member_id === current) delete patch.default_chat_member_id;
    setDraft(patch);
  }

  async function update(body: ScopeUpdate) {
    if (busy || parentArchived || (archived && body.archived !== false)) return;
    setFailure("");
    setBusy(true);
    try {
      await request<Project | Channel>(path, { method: "PATCH", body });
      if (!onDismiss && (!drafts || drafts.get(path) === draft)) {
        setSaved({ target, body: { ...pending, ...body } });
        setDraft({});
      }
      onMutation(type);
      onDismiss?.();
    } catch (error) {
      const action = body.archived == null ? "保存" : body.archived ? "归档" : "恢复";
      setFailure(`${action}失败：${errorText(error)}`);
    } finally {
      setBusy(false);
    }
  }

  function requireName() {
    setInvalid(true);
    field.current?.focus();
  }

  function save(form: HTMLFormElement) {
    if (!editable || busy) return;
    if (!name.trim()) return requireName();
    const body: ScopeUpdate = {};
    if (name.trim() !== originalName) body.name = name.trim();
    if (description !== originalDescription) body.description = description;
    if (type === "channel" && member !== current) {
      const select = form.querySelector("select");
      if (!select || select.disabled || select.value !== member || select.selectedOptions[0]?.disabled) {
        return setFailure("请重新核对默认接话人。");
      }
      body.default_chat_member_id = member;
    }
    if (!Object.keys(body).length) {
      discard();
      onDismiss?.();
    } else void update(body);
  }

  function fields(onAdd?: () => void, memberRevision?: number) {
    return parentArchived ? <p>所属项目已归档，频道历史只读。请先在项目设置中恢复项目。</p> :
      archived ? <p>{kind}已归档，历史只读。恢复后可继续协作。</p> : <>
        <Input key="name" name="name" ref={field} value={name} required disabled={busy}
          label={<span className="ws-field-label">名称<span className="ws-required" aria-hidden="true">*</span></span>}
          validation={invalid ? "error" : "none"} aria-describedby={invalid ? issue : undefined}
          onInvalid={event => { event.preventDefault(); requireName(); }}
          onValueChange={value => { setInvalid(false); change({ name: value }); }} />
        {invalid && <p role="alert" id={issue} className="tree-field-error">请输入名称。</p>}
        <Input label={<span className="ws-field-label">简介（可选）</span>}
          name="description" value={description} disabled={busy} onValueChange={value => change({ description: value })} />
        {settings.type === "channel" && <DefaultMember channel={settings.target} path={path} current={current} selected={member} busy={busy}
          onSelect={value => change({ default_chat_member_id: value })} onAdd={onAdd} memberRevision={memberRevision} />}
      </>;
  }

  const confirmed = saved && (saved.body.name ?? originalName) === originalName &&
    (saved.body.description ?? originalDescription) === originalDescription && (saved.body.default_chat_member_id ?? current) === current;
  return { archived, editable, busy, setBusy, failure, setFailure, field, fields, dirty, name, save, update, confirmed, discard };
}

type ChannelSettingsProps = {
  channel: Channel; path: string; parentArchived: boolean; drafts?: Map<string, ChannelDraft>;
  onManage: () => void; onMutation: () => void; onOpenMembers: () => void; memberRevision?: number;
};

export function ChannelSettings(props: ChannelSettingsProps) {
  return <ChannelForm key={props.path} {...props} />;
}

function ChannelForm({ channel, path, parentArchived, onManage, onMutation, onOpenMembers, memberRevision, drafts }: ChannelSettingsProps) {
  const { fields, editable, busy, failure, dirty, save, confirmed, discard } =
    useScopeEditor({ type: "channel", target: channel, path }, parentArchived, onMutation, { drafts });
  return <form className="ws-form" aria-label="频道设置" onSubmit={event => {
    event.preventDefault();
    save(event.currentTarget);
  }}>
    {fields(onOpenMembers, memberRevision)}
    {editable && failure && <p role="alert">{failure}</p>}
    <div className="button-row">
      <Button type="button" variant="link" className="mr-auto" disabled={busy} aria-haspopup="dialog" onClick={onManage}>
        {parentArchived ? "删除频道" : channel.archived_at ? "恢复与删除" : "归档与删除"}
      </Button>
      {editable && <>
        {confirmed && !dirty && <small role="status">已保存</small>}
        {dirty && <Button type="button" variant="ghost" disabled={busy} onClick={discard}>放弃修改</Button>}
        <Button type="submit" disabled={busy || !dirty} loading={busy}>保存</Button>
      </>}
    </div>
  </form>;
}

export function ScopeSettings({ settings, parentArchived, onClose, onOpenMembers, onMutation, onDeleted }: Props) {
  const { type, target, path } = settings;
  const kind = type === "project" ? "项目" : "频道";
  const [confirmation, setConfirmation] = useState<string | undefined>(settings.confirm ? "" : undefined);
  const [leaving, setLeaving] = useState<"close" | "members" | "archive">();
  const [repositoryTrigger, setRepositoryTrigger, repositoryKey] = useDialogEntry<HTMLButtonElement>();
  const openMembersAfterExit = useRef(false);
  const layer = useDialogExit(() => {
    onClose();
    if (openMembersAfterExit.current) onOpenMembers?.();
  });
  const modal = useRef<HTMLDialogElement>(null);
  const { archived, editable, busy, setBusy, failure, setFailure, field, fields, dirty, name, save, update } =
    useScopeEditor(settings, parentArchived, onMutation, { onDismiss: layer.onDismiss });
  const title = useId();
  const info = useId();
  const issue = useId();
  const removing = confirmation !== undefined;
  const mismatch = !!confirmation && confirmation !== target.name;
  const reveal = !editable || name !== target.name;
  const scope = type === "project" ? "全部频道及其中的消息、任务和附件" : "频道内的消息、任务和附件";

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
    openMembersAfterExit.current = action === "members";
    layer.onDismiss();
  }

  async function remove() {
    if (confirmation !== target.name) return;
    setBusy(true);
    setFailure("");
    try {
      const body: ScopeDeleteInput = { confirm_name: confirmation };
      const result = await request<ScopeDeleteReceipt>(path, { method: "DELETE", body });
      layer.onDismiss();
      onDeleted(result.scope);
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  return <DialogSurface {...layer} className="ui-dialog tree-modal" ref={modal} aria-labelledby={title}
    trigger={settings.trigger} busy={busy} onDismiss={() => leave("close")}>
    <form className="tree-modal-form" onSubmit={event => {
      event.preventDefault();
      if (!modal.current?.open || busy || leaving) return;
      if (removing) void remove();
      else save(event.currentTarget);
    }}>
      <header className="ui-dialog-header">
        <h2 id={title}>{removing ? "永久删除" + kind : kind + "设置"}{!removing && reveal && <span>{target.name}</span>}</h2>
        <Button type="button" variant="icon" disabled={busy || !!leaving} aria-label="关闭弹窗"
          onClick={() => leave("close")}><Icon name="close" size={16} /></Button>
      </header>
      <div className="ui-dialog-body ws-form" inert={!!leaving}>
        {removing ? <>
          <div className="tree-delete-copy" id={info}>
            <p>将永久删除{type === "project" ? "项目、全部频道及其中的消息、任务和附件" : "频道及其中的消息、任务和附件"}。</p>
            <p>审计记录与本机项目目录会保留。</p>
            {type === "project" && <p>{projectChatWarning}</p>}
          </div>
          <Input key="confirm" type="text" name="confirm_name" ref={field} required disabled={busy} autoComplete="off"
            label={<span className="ws-field-label">输入名称 <strong className="scope-confirm-name">{target.name}</strong> 确认</span>}
            aria-describedby={info + (mismatch || failure ? " " + issue : "")} validation={mismatch ? "error" : "none"}
            value={confirmation} onValueChange={value => { setConfirmation(value); setFailure(""); }} />
          {(failure || mismatch) && <p role="alert" className="tree-field-error" id={issue}>{failure || "请核对完整名称及首尾空格。"}</p>}
        </> : <>
          {fields(onOpenMembers && (() => leave("members")))}
          {editable && settings.type === "project" && <div className="page-heading tree-repositories">
            <span className="ws-field-label">Git 仓库与初始化脚本</span>
            <Button type="button" variant="secondary" disabled={busy}
              onClick={event => setRepositoryTrigger(event.currentTarget)}>管理仓库</Button>
          </div>}
          {failure && <p role="alert">{failure}</p>}
          <div className="tree-danger-row">
            <small>{scope}将一并删除。</small>
            <Button type="button" variant="ghost" className="danger-ghost" disabled={busy} aria-description="进入名称确认" onClick={() => {
              setFailure("");
              setConfirmation("");
            }}>永久删除{kind}</Button>
          </div>
        </>}
      </div>
      <footer className="ui-dialog-footer tree-settings-footer">
        {leaving ? <div className="tree-discard">
          <p role="alert">{leaving === "archive" ? "只归档，不保存本次修改。" : leaving === "members" ? "前往添加成员会放弃本次修改。" : "关闭会放弃未保存的修改。"}</p>
          <Button type="button" variant="secondary" onClick={() => setLeaving(undefined)}>继续编辑</Button>
          <Button type="button" variant="destructive" onClick={() => finish(leaving)}>
            {leaving === "archive" ? "确认归档" : leaving === "members" ? "放弃并前往" : "放弃修改"}
          </Button>
        </div> : removing ? <>
          <Button type="button" variant="secondary" disabled={busy} onClick={() => { setConfirmation(undefined); setFailure(""); }}>返回设置</Button>
          <Button type="submit" variant="destructive" disabled={busy || confirmation !== target.name}>确认永久删除</Button>
        </> : <>
          {!parentArchived && <div className="tree-archive-controls">
            <Button type="button" variant="link" disabled={busy} aria-describedby={editable ? info : undefined}
              onClick={() => leave("archive")}>{archived ? "恢复" : "归档"}</Button>
            {editable && <small id={info}>{dirty ? "归档不会保存上面的修改" : "归档后历史只读，可在此恢复"}</small>}
          </div>}
          <Button type="button" variant="ghost" data-compact={editable} disabled={busy} onClick={() => leave("close")}>关闭</Button>
          {editable && <Button type="submit" variant="primary" disabled={busy}>保存</Button>}
        </>}
      </footer>
    </form>
    {repositoryTrigger && settings.type === "project" && <RepositorySettings key={repositoryKey} project={settings.target} path={path + "/repositories"}
      trigger={repositoryTrigger} onClose={() => setRepositoryTrigger(undefined)} onMutation={() => onMutation("project")} />}
  </DialogSurface>;
}
