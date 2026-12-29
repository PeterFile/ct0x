import { useId, useLayoutEffect, useRef, useState, type FormEvent } from "react";
import { errorText, request } from "../../api/client";
import { projectChatWarning } from "./writeDetails";
import { useCatalog, useQuery } from "../../api/queries";
import type { Channel, Member, Policy, Project, Scope, ScopeDeleteInput, ScopeDeleteReceipt, ScopeUpdate } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { deferredView } from "../../ui/deferredView";
import { Tabs } from "../../ui/Tabs";
import { Input } from "../../ui/Input";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { useRepositoryEditor } from "./repositoryEditor";
import type { Props as RepositoryProps } from "./RepositorySettings";

const useRepositories = deferredView(() => import("./RepositorySettings"));

function Repositories(props: RepositoryProps) {
  const { view, retry } = useRepositories();
  if (view === null) return <AlertBanner size="sm" variant="danger" title="仓库设置载入失败。" action={{ label: "重新载入", onClick: retry }} />;
  if (!view) return <p role="status">正在打开仓库设置…</p>;
  const Panel = view.default;
  return <Panel {...props} />;
}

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

function ScopeHelp({ label, hint }: { label: string; hint: string }) {
  return <Button type="button" variant="icon" aria-label={label} data-tip-on-click data-tip={hint}>
    <Icon name="help" size={14} />
  </Button>;
}

function DefaultMember({ channel, path, selected, onSelect, busy, onAdd }: {
  channel: Channel; path: string; selected: string; onSelect: (id: string) => void; busy: boolean; onAdd?: () => void;
}) {
  const id = useId();
  const hint = "默认接话人同时管理频道。改选不改变任务负责人。";
  const issue = useId();
  const group = useRef<HTMLDivElement>(null);
  const [revision, setRevision] = useState(0);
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
  const current = channel.default_chat_member_id ?? "";
  const previous = eligible.find(member => member.id === current);
  const original = previous ? memberLabel(previous, eligible) : current ? "当前接话人不可用" : "尚未指定";
  return <div ref={group} role="group" aria-label="接话人设置" tabIndex={-1} className="tree-default">
    <div className="ws-field">
      <div className="tree-member-label">
        <label className="ws-field-label" htmlFor={id}>默认接话人</label>
        <ScopeHelp label="接话人说明" hint={hint} />
      </div>
      <Select id={id} name="default_chat_member_id" value={selected} aria-description={hint}
        disabled={busy || !eligible.length} onChange={event => onSelect(event.currentTarget.value)}>
        {!ready ? <option key={placeholder} disabled value={selected}>{placeholder}</option> : <>
          {!previous && <option value={current} disabled>{original}</option>}
          {selected !== current && !eligible.some(member => member.id === selected) &&
            <option value={selected} disabled>原选择不可用，请重新选择</option>}
          {eligible.map(member => <option key={member.id} value={member.id}>{memberLabel(member, eligible)}</option>)}
        </>}
      </Select>
    </div>
    {ready && selected !== current && <small>改选前 {original}</small>}
    {error && <AlertBanner size="sm" variant="danger" title={<span id={issue}>
      {roster?.error && <span>成员读取失败：{roster.error}</span>}
      {roster?.error && rules?.error && <br />}
      {rules?.error && <span>频道策略读取失败：{rules.error}</span>}
    </span>} action={{ label: "重新读取接话人", describedBy: issue, disabled: busy, onClick: () => {
      group.current?.focus({ preventScroll: true });
      setRevision(n => n + 1);
    } }} />}
    {ready && !eligible.length && <EmptyState compact announce={false}
      title={onAdd ? "暂无可用接话人。请添加成员或检查频道名单。" : `暂无可用接话人。请到「${channel.name}」的频道管理检查名单或添加成员。`}>
      {onAdd && <Button type="button" variant="link" disabled={busy} onClick={onAdd}>添加成员</Button>}
    </EmptyState>}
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
  const [tab, setTab] = useState<"basic" | "repositories">("basic");
  const repositories = useRepositoryEditor();
  const layer = useDialogExit(onClose);
  const modal = useRef<HTMLDialogElement>(null);
  const field = useRef<HTMLInputElement>(null);
  const form = useId();
  const info = useId();
  const issue = useId();
  const archived = !!target.archived_at;
  const editable = !parentArchived && !archived;
  const removing = confirmation !== undefined;
  const showTabs = type === "project" && editable && !removing;
  const listing = showTabs && tab === "repositories";
  const editing = listing && !!repositories.editor;
  const mismatch = !!confirmation && confirmation !== target.name;
  const dirty = name !== target.name || description !== (target.description ?? "") || member !== current;
  const reveal = !editable || name !== target.name || listing;
  const archiveHint = dirty ? "归档不会保存上面的修改" : "归档后历史只读，可在此恢复";

  useLayoutEffect(() => {
    const target = leaving ? modal.current?.querySelector<HTMLButtonElement>(".tree-discard button") :
      field.current ?? modal.current?.querySelector<HTMLButtonElement>(".ui-layer-close");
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
    layer.onDismiss();
    if (action === "members") onOpenMembers?.();
  }

  async function update(body: ScopeUpdate) {
    if (busy || parentArchived || (archived && body.archived !== false)) return;
    setFailure("");
    setBusy(true);
    try {
      await request<Project | Channel>(path, { method: "PATCH", body });
      onMutation(type);
      layer.onDismiss();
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
      layer.onDismiss();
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
    if (!modal.current?.open || busy || leaving || listing) return;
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
    if (!Object.keys(body).length) layer.onDismiss();
    else void update(body);
  }

  const basic = <form id={form} className="ws-form" onSubmit={save}>
    {removing ? <>
      <div className="tree-delete-copy" id={info}>
        <p>将永久删除{type === "project" ? "项目、全部频道及其中的消息、任务和附件" : "频道及其中的消息、任务和附件"}。</p>
        <p>审计记录与本机项目目录会保留。</p>
        {type === "project" && <p>{projectChatWarning}</p>}
      </div>
      <Input key="confirm" type="text" name="confirm_name" ref={field} required disabled={busy} autoComplete="off"
        label={<span className="ws-field-label">输入名称 <strong className="scope-confirm-name">{target.name}</strong> 确认</span>}
        aria-describedby={failure ? info + " " + issue : info} error={mismatch ? "请核对完整名称及首尾空格。" : undefined}
        value={confirmation} onValueChange={value => { setConfirmation(value); setFailure(""); }} />
      {failure && <AlertBanner id={issue} size="sm" variant="danger" title={failure} />}
    </> : <>
      {parentArchived ? <p>所属项目已归档，频道历史只读。请先在项目设置中恢复项目。</p> :
        archived ? <p>{kind}已归档，历史只读。恢复后可继续协作。</p> : <>
          <Input key="name" name="name" ref={field} value={name} required disabled={busy}
            label={<span className="ws-field-label">名称<span className="ws-required" aria-hidden="true">*</span></span>}
            error={invalid ? "请输入名称。" : undefined}
            onInvalid={event => { event.preventDefault(); requireName(); }}
            onValueChange={value => { setInvalid(false); setName(value); }} />
          <Input label={<span className="ws-field-label">简介</span>}
            name="description" value={description} disabled={busy} onValueChange={setDescription} />
          {settings.type === "channel" && <DefaultMember channel={settings.target} path={path} selected={member} busy={busy}
            onSelect={setMember} onAdd={onOpenMembers && (() => leave("members"))} />}
        </>}
      {failure && <AlertBanner size="sm" variant="danger" title={failure} />}
      <div className="tree-danger-row">
        <Button type="button" variant="ghost" className="danger-ghost" disabled={busy} aria-description="进入名称确认" onClick={() => {
          setFailure("");
          setConfirmation("");
        }}>永久删除{kind}</Button>
      </div>
    </>}
  </form>;

  const footer = leaving ? <div className="tree-discard">
    <p role="alert">{leaving === "archive" ? "只归档，不保存本次修改。" : leaving === "members" ? "前往添加成员会放弃本次修改。" : "关闭会放弃未保存的修改。"}</p>
    <Button type="button" variant="secondary" onClick={() => setLeaving(undefined)}>继续编辑</Button>
    <Button type="button" variant="destructive" onClick={() => finish(leaving)}>
      {leaving === "archive" ? "确认归档" : leaving === "members" ? "放弃并前往" : "放弃修改"}
    </Button>
  </div> : listing ? null : removing ? <>
    <Button type="button" variant="secondary" disabled={busy} onClick={() => { setConfirmation(undefined); setFailure(""); }}>返回设置</Button>
    <Button type="submit" form={form} variant="destructive" disabled={busy || confirmation !== target.name}>确认永久删除</Button>
  </> : <>
    {!parentArchived && <div className="tree-archive-controls">
      <Button type="button" variant="link" disabled={busy} aria-description={editable ? archiveHint : undefined}
        onClick={() => leave("archive")}>{archived ? "恢复" : "归档"}</Button>
      {editable && <ScopeHelp label="归档说明" hint={archiveHint} />}
    </div>}
    {editable && <Button type="submit" form={form} variant="primary" disabled={busy}>保存{kind}</Button>}
  </>;

  return <Dialog {...layer} className="scope-settings" ref={modal} icon={false}
    title={<>{removing ? "永久删除" + kind : kind + "设置"}{!removing && reveal && <span>{target.name}</span>}</>}
    trigger={settings.trigger} busy={busy} initialFocus={field} closeLabel={leaving ? false : editing ? "关闭仓库编辑" : "关闭弹窗"}
    onDismiss={editing ? repositories.back : () => leave("close")} footer={footer}>
    <div inert={!!leaving}>
      {showTabs && settings.type === "project" ? <Tabs label="项目设置" value={tab} onValueChange={setTab} focusPanel={false}
        size="sm" items={[
          { value: "basic", label: "基本设置", disabled: busy || editing, content: basic },
          { value: "repositories", label: "Git 仓库", disabled: busy, content: <Repositories project={settings.target}
            path={path + "/repositories"} navigation={repositories} busy={busy} setBusy={setBusy}
            onMutation={() => onMutation("project")} /> },
        ]} /> : basic}
    </div>
  </Dialog>;
}
