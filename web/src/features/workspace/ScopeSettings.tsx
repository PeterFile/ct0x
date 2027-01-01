import { t } from "../../i18n/workspace";
import { type ReactNode, useSyncExternalStore, useId, useLayoutEffect, useRef, useState } from "react";
import { errorText, request, subscribeJournal, unconfirmedWrites } from "../../api/client";
import { projectChatWarning } from "./writeDetails";
import { useCatalog, useQuery } from "../../api/queries";
import type { Channel, Member, Policy, Project, Scope, ScopeDeleteInput, ScopeDeleteReceipt, ScopeUpdate } from "../../api/types";
import { Icon } from "../../Icon";
import { BudgetAction } from "../usage/BudgetAction";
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
  if (view === null) return <AlertBanner size="sm" variant="danger" title={t("仓库设置载入失败。")} action={{ label: t("重新载入"), onClick: retry }} />;
  if (!view) return <p role="status">{t("正在打开仓库设置…")}</p>;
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
  const name = member.name || t("成员");
  const peers = candidates.filter(other => other.id !== member.id && (other.name || t("成员")) === name);
  if (!peers.length) return name;
  let n = 6;
  while (n < member.id.length && peers.some(other => other.id.slice(-n) === member.id.slice(-n))) n++;
  return `${name} ${member.role || t("成员")} ${member.id.slice(-n)}`;
}

function ScopeHelp({ label, hint }: { label: string; hint: string }) {
  return <Button type="button" variant="icon" aria-label={label} data-tip-on-click data-tip={hint}>
    <Icon name="help" size={14} />
  </Button>;
}

function DefaultMember({ channel, path, current, selected, onSelect, busy, onAdd, memberRevision = 0 }: {
  channel: Channel; path: string; current: string; selected: string; onSelect: (id: string) => void;
  busy: boolean; onAdd?: () => void; memberRevision?: number;
}) {
  const id = useId();
  const hint = channel.bot_group ? t("未点名时按分工自动选择，也可以指定一位 Bot 接话。") :
    t("默认接话人同时管理频道。改选不改变任务负责人。");
  const issue = useId();
  const group = useRef<HTMLDivElement>(null);
  const [retry, setRetry] = useState(0);
  const revision = memberRevision + retry;
  const available = useCatalog<Member>(path + "/members", revision);
  const policy = useQuery<Policy>(path + "/policy", revision);
  const roster = available.revision === revision ? available : undefined;
  const rules = "revision" in policy && policy.revision === revision ? policy : undefined;
  const error = roster?.error || rules?.error;
  const placeholder = error ? t("接话人读取失败") : t("正在读取接话人");
  const members = roster?.data;
  const ready = !error && members !== undefined && rules?.data !== undefined;
  const allowed = rules?.data?.allowed_worker_ids;
  const eligible = ready ? members.filter(member => member.project_id === channel.project_id && member.channel_id === channel.id &&
    member.status === "active" && !member.task_id && (!allowed?.length || allowed.includes(member.id))) : [];
  const previous = eligible.find(member => member.id === current);
  const original = previous ? memberLabel(previous, eligible) : current ? t("当前接话人不可用") : channel.bot_group ? t("自动选择") : t("尚未指定");
  return <div ref={group} role="group" aria-label={t("接话人设置")} tabIndex={-1} className="tree-default">
    <div className="ws-field">
      <div className="tree-member-label">
        <label className="ws-field-label" htmlFor={id}>{t("默认接话人")}</label>
        <ScopeHelp label={t("接话人说明")} hint={hint} />
      </div>
      <Select id={id} name="default_chat_member_id" value={selected} aria-description={hint}
        disabled={busy || !eligible.length} onChange={event => onSelect(event.currentTarget.value)}>
        {!ready ? <option key={placeholder} disabled value={selected}>{placeholder}</option> : <>
          {channel.bot_group && <option value="">{t("自动选择")}</option>}
          {!previous && (!channel.bot_group || current) && <option value={current} disabled>{original}</option>}
          {selected !== current && (!channel.bot_group || selected) && !eligible.some(member => member.id === selected) &&
            <option value={selected} disabled>{t("原选择不可用，请重新选择")}</option>}
          {eligible.map(member => <option key={member.id} value={member.id}>{memberLabel(member, eligible)}</option>)}
        </>}
      </Select>
    </div>
    {ready && selected !== current && <small>{t("改选前 {0}", original)}</small>}
    {error && <AlertBanner size="sm" variant="danger" title={<span id={issue}>
      {roster?.error && <span>{t("成员读取失败：{0}", roster.error)}</span>}
      {roster?.error && rules?.error && <br />}
      {rules?.error && <span>{t("频道策略读取失败：{0}", rules.error)}</span>}
    </span>} action={{ label: t("重新读取接话人"), describedBy: issue, disabled: busy, onClick: () => {
      group.current?.focus({ preventScroll: true });
      setRetry(n => n + 1);
    } }} />}
    {ready && !eligible.length && <EmptyState compact announce={false}
      title={onAdd ? t("暂无可用接话人。请添加成员或检查频道名单。") : t("暂无可用接话人。请到「{0}」，点击顶部的频道成员头像组检查名单或添加成员。", channel.name)}>
      {onAdd && <Button type="button" variant="link" disabled={busy} onClick={onAdd}>{t("添加成员")}</Button>}
    </EmptyState>}
  </div>;
}

export type ChannelDraft = Omit<ScopeUpdate, "archived">;

function useScopeEditor(settings: Settings, parentArchived: boolean, onMutation: Props["onMutation"],
  { onDismiss, drafts }: { onDismiss?: () => void; drafts?: Map<string, ChannelDraft> }) {
  const { type, target, path } = settings;
  const kind = type === "project" ? t("项目") : t("频道");
  const archived = !!target.archived_at;
  const editable = !parentArchived && !archived;
  const [localDraft, setLocalDraft] = useState<ChannelDraft>({});
  const draft: ChannelDraft = drafts ? drafts.get(path) ?? {} : localDraft;
  const [saved, setSaved] = useState<{ target: Channel | Project; body: ScopeUpdate }>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [invalid, setInvalid] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  const unconfirmed = useSyncExternalStore(subscribeJournal, () =>
    unconfirmedWrites().some(write => write.path === path && write.method === "PATCH"));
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
    if (unconfirmed) return setFailure(t("正在确认是否保存。可在收件箱查看原操作。"));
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
      const action = body.archived == null ? t("保存") : body.archived ? t("归档") : t("恢复");
      setFailure(t("{0}失败：{1}", action, errorText(error)));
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
        return setFailure(t("请重新核对默认接话人。"));
      }
      body.default_chat_member_id = member;
    }
    if (!Object.keys(body).length) {
      discard();
      onDismiss?.();
    } else void update(body);
  }

  function fields(onAdd?: () => void, memberRevision?: number, navigation?: ReactNode) {
    return parentArchived ? <p>{t("所属项目已归档，频道历史只读。请先在项目设置中恢复项目。")}</p> :
      archived ? <p>{t("{0}已归档，历史只读。恢复后可继续协作。", kind)}</p> : <>
        {unconfirmed && !busy && <p role="status">{t("正在确认是否保存。可在收件箱查看原操作。")}</p>}
        <Input key="name" name="name" ref={field} value={name} required disabled={busy}
          label={<span className="ws-field-label">{t("名称")}<span className="ws-required" aria-hidden="true">*</span></span>}
          error={invalid ? t("请输入名称。") : undefined}
          onInvalid={event => { event.preventDefault(); requireName(); }}
          onValueChange={value => { setInvalid(false); change({ name: value }); }} />
        {navigation}
        <Input label={<span className="ws-field-label">{t("简介")}</span>} placeholder={navigation ? t("添加简介") : undefined}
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
  children?: ReactNode; onMutation: () => void; onOpenMembers: () => void; memberRevision?: number;
};

export function ChannelSettings(props: ChannelSettingsProps) {
  return <ChannelForm key={props.path} {...props} />;
}

function ChannelForm({ channel, path, parentArchived, onMutation, onOpenMembers, memberRevision, drafts, children }: ChannelSettingsProps) {
  const { fields, editable, busy, failure, dirty, save, confirmed, discard } =
    useScopeEditor({ type: "channel", target: channel, path }, parentArchived, onMutation, { drafts });
  const composing = useRef(false);
  return <form className="channel-inline" aria-label={t("频道设置")}
    onCompositionStart={() => { composing.current = true; }}
    onCompositionEnd={() => { composing.current = false; }}
    onKeyDown={event => {
      if (!(event.target instanceof HTMLInputElement)) return;
      if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) {
        event.stopPropagation();
        return;
      }
      if (event.key === "Enter") {
        event.preventDefault();
        if (!event.repeat) save(event.currentTarget);
      } else if (event.key === "Escape" && dirty && !busy) {
        event.preventDefault();
        event.stopPropagation();
        discard();
      }
    }}
    onSubmit={event => {
      event.preventDefault();
      if (!composing.current) save(event.currentTarget);
    }}>
    {!editable && <><h2 className="channel-profile-name">{channel.name}</h2>{children}</>}
    {fields(onOpenMembers, memberRevision, children)}
    {editable && failure && <AlertBanner size="sm" variant="danger" title={failure} />}
    {editable && confirmed && !dirty && <small className="sr-only" role="status">{t("已保存")}</small>}
    {editable && dirty && <div className="button-row">
      <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={discard}>{t("放弃修改")}</Button>
      <Button type="submit" size="sm" disabled={busy} loading={busy}>{t("保存")}</Button>
    </div>}
  </form>;
}

export function ScopeSettings({ settings, parentArchived, onClose, onOpenMembers, onMutation, onDeleted }: Props) {
  const { type, target, path } = settings;
  const deleteLabel = type === "project" ? t("永久删除项目") : t("永久删除频道");
  const [confirmation, setConfirmation] = useState<string | undefined>(settings.confirm ? "" : undefined);
  const [leaving, setLeaving] = useState<"close" | "members" | "archive">();
  const [tab, setTab] = useState<"basic" | "repositories">("basic");
  const repositories = useRepositoryEditor();
  const openMembersAfterExit = useRef(false);
  const layer = useDialogExit(() => {
    onClose();
    if (openMembersAfterExit.current) onOpenMembers?.();
  });
  const modal = useRef<HTMLDialogElement>(null);
  const { archived, editable, busy, setBusy, failure, setFailure, field, fields, dirty, name, save, update } =
    useScopeEditor(settings, parentArchived, onMutation, { onDismiss: layer.onDismiss });
  const form = useId();
  const info = useId();
  const issue = useId();
  const removing = confirmation !== undefined;
  const showTabs = type === "project" && editable && !removing;
  const listing = showTabs && tab === "repositories";
  const editing = listing && !!repositories.editor;
  const mismatch = !!confirmation && confirmation !== target.name;
  const reveal = !editable || name !== target.name || listing;
  const archiveHint = dirty ? t("归档不会保存上面的修改") : t("归档后历史只读，可在此恢复");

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

  const basic = <form id={form} className="ws-form" onSubmit={event => {
    event.preventDefault();
    if (!modal.current?.open || busy || leaving || listing) return;
    if (removing) void remove();
    else save(event.currentTarget);
  }}>
    {removing ? <>
      <div className="tree-delete-copy" id={info}>
        <p>{type === "project" ? t("将永久删除项目、全部频道及其中的消息、任务和附件。") : t("将永久删除频道及其中的消息、任务和附件。")}</p>
        <p>{t("审计记录与本机项目目录会保留。")}</p>
        {type === "project" && <p>{t(projectChatWarning)}</p>}
      </div>
      <Input key="confirm" type="text" name="confirm_name" ref={field} required disabled={busy} autoComplete="off"
        label={<span className="ws-field-label">{t("输入名称")} <strong className="scope-confirm-name">{target.name}</strong> {t("确认")}</span>}
        aria-describedby={failure ? info + " " + issue : info} error={mismatch ? t("请核对完整名称及首尾空格。") : undefined}
        value={confirmation} onValueChange={value => { setConfirmation(value); setFailure(""); }} />
      {failure && <AlertBanner id={issue} size="sm" variant="danger" title={failure} />}
    </> : <>
      {fields(onOpenMembers && (() => leave("members")))}
      {settings.type === "project" && editable && <BudgetAction disabled={busy}
        target={{ scope: "project", target_id: settings.target.id, target_name: settings.target.name }} />}
      {failure && <AlertBanner size="sm" variant="danger" title={failure} />}
      <div className="tree-danger-row">
        <Button type="button" variant="ghost" className="danger-ghost" disabled={busy} aria-description={t("进入名称确认")} onClick={() => {
          setFailure("");
          setConfirmation("");
        }}>{deleteLabel}</Button>
      </div>
    </>}
  </form>;

  const footer = leaving ? <div className="tree-discard">
    <p role="alert">{leaving === "archive" ? t("只归档，不保存本次修改。") : leaving === "members" ? t("前往添加成员会放弃本次修改。") : t("关闭会放弃未保存的修改。")}</p>
    <Button type="button" variant="secondary" onClick={() => setLeaving(undefined)}>{t("继续编辑")}</Button>
    <Button type="button" variant="destructive" onClick={() => finish(leaving)}>
      {leaving === "archive" ? t("确认归档") : leaving === "members" ? t("放弃并前往") : t("放弃修改")}
    </Button>
  </div> : listing ? null : removing ? <>
    <Button type="button" variant="secondary" disabled={busy} onClick={() => { setConfirmation(undefined); setFailure(""); }}>{t("返回设置")}</Button>
    <Button type="submit" form={form} variant="destructive" disabled={busy || confirmation !== target.name}>{t("确认永久删除")}</Button>
  </> : <>
    {!parentArchived && <div className="tree-archive-controls">
      <Button type="button" variant="link" disabled={busy} aria-description={editable ? archiveHint : undefined}
        onClick={() => leave("archive")}>{archived ? t("恢复") : t("归档")}</Button>
      {editable && <ScopeHelp label={t("归档说明")} hint={archiveHint} />}
    </div>}
    {editable && <Button type="submit" form={form} variant="primary" disabled={busy}>{type === "project" ? t("保存项目") : t("保存频道")}</Button>}
  </>;

  return <Dialog {...layer} className="scope-settings" ref={modal} icon={false}
    title={<>{removing ? deleteLabel : type === "project" ? t("项目设置") : t("频道设置")}{!removing && reveal && <span>{target.name}</span>}</>}
    trigger={settings.trigger} busy={busy} initialFocus={field} closeLabel={leaving ? false : editing ? t("关闭仓库编辑") : t("关闭弹窗")}
    onDismiss={editing ? repositories.back : () => leave("close")} footer={footer}>
    <div inert={!!leaving}>
      {showTabs && settings.type === "project" ? <Tabs label={t("项目设置")} value={tab} onValueChange={setTab} focusPanel={false}
        size="sm" items={[
          { value: "basic", label: t("基本设置"), disabled: busy || editing, content: basic },
          { value: "repositories", label: t("Git 仓库"), disabled: busy, content: <Repositories project={settings.target}
            path={path + "/repositories"} navigation={repositories} busy={busy} setBusy={setBusy}
            onMutation={() => onMutation("project")} /> },
        ]} /> : basic}
    </div>
  </Dialog>;
}
