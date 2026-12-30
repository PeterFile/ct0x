import { t } from "../../i18n/members";
import { Fragment, useContext, useLayoutEffect, useMemo, useReducer, useRef, useState } from "react";
import { ModelFields } from "./ModelFields";
import { Avatar, defaultAppearance, MemberName, readAvatarDraft, saveAppearance, type Appearance } from "../../Avatar";
import { useLocale } from "../../i18n";
import { memberLabels } from "../../memberLabels";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Icon } from "../../Icon";
import { useMemberActivity } from "./MemberActivity";
import { LiveStep, runTarget } from "../chat/LiveActivity";
import { recipientNames } from "../chat/mentions";
import { MemberWork } from "./MemberWork";
import { Badge } from "../../ui/Badge";
import { ContextMenu } from "../../ui/ContextMenu";
import { DialogSurface, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { DropdownMenu } from "../../ui/DropdownMenu";
import { Input } from "../../ui/Input";
import { Textarea } from "../../ui/Textarea";
import { Data } from "../../ui/ReadState";
import { matching, useProfileLink } from "./catalogLink";
import { ProfileSummary } from "./ProfileSummary";
import { ProfileEditor, SkillInput } from "./ProfileEditor";
import { BotMemberEditor } from "./BotMemberEditor";
import { peopleInput } from "./peopleInput";
import { AvatarEditor, IdentityFields } from "./AvatarEditor";
import { MemberAvatar, MemberNameTrigger } from "./MemberAvatar";
import { api, channelPath, errorText, pendingWrites, request, type Write } from "../../api/client";
import { maxBotGroupMembers, minBotGroupMembers, type AgentProfile, type Channel, type Member, type MemberInput, type ProviderStatus } from "../../api/types";
import { statusTone } from "../../ui/format";
import "./people.css";

function MemberSkills({ skills, onChange }: { skills?: string[]; onChange: () => void }) {
  const [open, setOpen] = useState(!!skills?.length);
  return open ? <SkillInput skills={skills} onChange={onChange} autoFocus={!skills?.length} /> : <>
    <input type="hidden" name="skills" value="" />
    <Button type="button" variant="link" className="member-skills" onClick={() => setOpen(true)}>
      <Icon name="plus" size={14} />{t("添加技能")}
    </Button>
  </>;
}

function matchesMember(value: unknown, path: string, input: MemberInput, editing?: Member) {
  const member = value as Member | undefined;
  return !!member?.id && member.status === "active" && channelPath(member) === path &&
    (!editing || member.id === editing.id) && member.profile_id === input.profile_id &&
    member.name === input.name && member.provider_id === input.provider_id && (!input.role || member.role === input.role) &&
    (member.model ?? "") === input.model && (member.thinking_level ?? "") === input.thinking_level &&
    JSON.stringify(member.skills ?? []) === JSON.stringify(input.skills);
}

type Editor = Member | "create" | "browse";
type TemplateCatalog = { loading: boolean; error?: string; retry: () => void };

type EditorProps = {
  path: string; profiles: AgentProfile[]; providers: ProviderStatus[];
  catalog?: TemplateCatalog;
  trigger?: HTMLElement | null; onClose: () => void; onMutation: () => void;
};

export function MemberEditor({ initial, members = [], botRevision = 0, ...props }: EditorProps & {
  initial: Editor | "bots"; members?: Member[]; botRevision?: number;
}) {
  if (initial === "bots" || typeof initial !== "string" && initial.bot_id) {
    return <BotMemberEditor {...props} member={initial === "bots" ? undefined : initial}
      members={members} revision={botRevision} />;
  }
  return <MemberForm {...props} initial={initial} />;
}

function MemberForm({ initial, path, profiles, providers, catalog, trigger, onClose, onMutation }: EditorProps & { initial: Editor }) {
  const { onDismiss: close, ...layer } = useDialogExit(onClose);
  const [editor, setEditor] = useState<Editor | "avatar-error">(initial);
  const [avatar, setAvatar] = useState<Appearance>();
  const modal = useRef<HTMLDialogElement>(null);
  const form = useRef<HTMLFormElement>(null);
  const composing = useRef(false);
  const initialValues = useRef<string>(undefined);
  const keep = useRef<HTMLButtonElement>(null);
  const closeButton = useRef<HTMLButtonElement>(null);
  const submit = useRef<HTMLButtonElement>(null);
  const [invalid, setInvalid] = useState({ name: false, agent: false });
  const [modified, setModified] = useState(false);
  const [revision, changed] = useReducer(n => n + 1, 0);
  const [pending, setPending] = useState<Write>();
  const [leaving, setLeaving] = useState(false);
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<AgentProfile>();
  const [generation, setGeneration] = useState(0);
  const back = useRef<HTMLButtonElement>(null);
  const returning = useRef(false);
  const browsing = editor === "browse";
  const replacing = browsing && !!selected;
  useLayoutEffect(() => {
    const dialog = modal.current;
    if (!dialog?.open) return;
    if (returning.current) {
      returning.current = false;
      back.current?.focus();
    } else {
      dialog.scrollTop = 0;
      dialog.querySelector<HTMLElement>(editor === "avatar-error" ? "button" : "input")?.focus();
    }
  }, [editor]);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const current = selected && profiles.find(profile => profile.id === selected.id && !profile.archived_at);
  const unavailable = !!selected && (!current || current.updated_at !== selected.updated_at || catalog?.loading || !!catalog?.error);
  const editing = typeof editor !== "string" ? editor : undefined;
  const [originalAvatar] = useState(() => editing && readAvatarDraft(editing.id));
  const dirty = modified || !!avatar && (avatar.shape !== originalAvatar?.shape || avatar.tint !== originalAvatar?.tint);
  const item = editing ?? selected;

  useLayoutEffect(() => {
    if (!form.current) return;
    const data = new FormData(form.current);
    const values = JSON.stringify([...data].filter(([key]) => !["auth_revision", "shape", "tint"].includes(key)));
    initialValues.current ??= values;
    setModified(values !== initialValues.current);
    const input = peopleInput(data);
    setInvalid(previous => ({ name: previous.name && !input.name, agent: previous.agent && !input.provider_id }));
    setFailure("");
  }, [revision, generation]);

  useLayoutEffect(() => {
    if (leaving) keep.current?.focus();
    else if (failure && !busy && !browsing) {
      submit.current?.focus({ preventScroll: true });
      submit.current?.scrollIntoView?.({ block: "nearest" });
    }
  }, [leaving, failure, busy, browsing]);

  function selectTemplate(profile?: AgentProfile) {
    initialValues.current = undefined;
    setInvalid({ name: false, agent: false });
    setFailure("");
    setAvatar(undefined);
    setSelected(profile);
    setGeneration(previous => previous + 1);
    setSearch("");
    setEditor("create");
  }

  function leave() {
    if (busy) return;
    if (replacing) {
      returning.current = true;
      setSearch("");
      setEditor("create");
      return;
    }
    if (leaving) {
      setLeaving(false);
      closeButton.current?.focus();
    } else if (editor !== "avatar-error" && (dirty || pending)) setLeaving(true);
    else close();
  }

  async function save(body: MemberInput) {
    const endpoint = editing ? `${path}/members/${encodeURIComponent(editing.id)}` : `${path}/members`;
    const method = editing ? "PATCH" : "POST";
    setBusy(true);
    setFailure("");
    let member: Member;
    try {
      member = await request<Member>(endpoint, { method, body, key: pending?.key,
        confirmReceipt: value => matchesMember(value, path, body, editing) });
    } catch (error) {
      setPending(pendingWrites().find(write => write.path === endpoint && write.method === method &&
        JSON.stringify(write.body) === JSON.stringify(body)));
      setFailure(errorText(error));
      return;
    } finally { setBusy(false); }
    if (avatar) {
      try {
        saveAppearance(member.id, avatar);
      } catch {
        setEditor("avatar-error");
        onMutation();
        return;
      }
    }
    close();
    onMutation();
  }

  const title = editor === "avatar-error" ? t("成员已保存") : editing ? t("编辑成员") : editor === "browse" ? t("浏览模板") : t("添加成员");
  const term = search.trim().toLowerCase();
  const options = !browsing || catalog?.loading || catalog?.error ? [] : profiles.filter(item => !item.archived_at &&
    [item.name, item.role, item.provider_id, item.model, providers.find(agent => agent.id === item.provider_id)?.display_name]
      .join(" ").toLowerCase().includes(term));

  const groups = new Map<string, AgentProfile[]>();
  for (const item of options) {
    const vendor = item.model?.includes("/") ? item.model.split("/")[0] : "";
    const key = [item.provider_id, vendor].filter(Boolean).join(" ") || t("其他");
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key)!.push(item);
  }

  return <DialogSurface {...layer} className="ui-dialog bot-dialog" ref={modal} aria-label={title}
    trigger={trigger} busy={busy} dismissOnBackdrop={false} onDismiss={() => {
      const open = !browsing && !leaving && !pending && form.current?.querySelector<HTMLButtonElement>(".bot-avatar[aria-expanded=true]");
      if (open) { open.click(); open.focus(); }
      else leave();
    }}>
    <header><h3>{title}</h3>
      {!browsing && editor !== "avatar-error" && !busy && (pending || dirty) &&
        <span className="people-hint">{pending ? t("保存待确认") : t("未保存")}</span>}
      <Button type="button" ref={closeButton} variant={replacing ? "link" : "icon"} aria-label={replacing ? t("返回成员表单") : t("关闭")}
        disabled={busy} onClick={leave}>{replacing ? t("返回成员表单") : <Icon name="close" />}</Button>
    </header>
    {editor === "avatar-error" && <p role="alert"><span className="sr-only">{t("成员已保存，")}</span>{t("头像未存入此浏览器。请检查本地存储权限，再到成员资料重选头像。")}</p>}
    {browsing && <div className="bot-templates">
      <Input type="search" aria-label={t("搜索模板")} placeholder={t("搜索名称、角色、服务商 ID 或模型")} value={search}
        onKeyDown={event => {
          if (event.key !== "Enter" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || options.length !== 1) return;
          event.preventDefault();
          selectTemplate(options[0]);
        }} onValueChange={setSearch} />
      {replacing && <p className="template-warning">{t("选用模板或从空白开始会重填资料，并重置头像草稿。")}</p>}
      <div className="template-results">
        {[...groups].map(([group, items]) => <div key={group} role="group" aria-label={group}>
          {groups.size > 1 && <small>{group}</small>}
          {items.map(item => <button type="button" key={item.id} onClick={() => selectTemplate(item)}>
            <Avatar id={item.id} size={32} />
            <span className="template-description">
              <strong>{item.name}</strong>
              {item.role && <small>{item.role}</small>}
              <ProfileSummary profile={item} providers={providers} showId={groups.size === 1} />
            </span>
          </button>)}
        </div>)}
        {catalog?.loading ? <p role="status">{t("正在读取模板…")}</p> :
          catalog?.error ? <AlertBanner size="sm" variant="danger" title={t("模板读取失败，{0}", catalog.error)}
            action={{ label: t("重新读取模板"), onClick: catalog.retry }} /> :
          !options.length && <EmptyState compact variant={term ? "no-results" : "first-use"}
            title={term ? t("没有匹配的模板") : t("暂无可用模板")} />}
      </div>
      <Button type="button" variant="ghost" onClick={() => selectTemplate()}><Icon name="plus" />{t("从空白开始")}</Button>
    </div>}
    {editor !== "avatar-error" && (!browsing || replacing) && <form hidden={browsing} key={generation} ref={form}
      onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }}
      onPaste={event => { if (event.defaultPrevented) changed(); }}
      className="ws-form bot-form" aria-busy={busy} onChange={event => { if (event.currentTarget.contains(event.target)) changed(); }} onSubmit={event => {
      event.preventDefault();
      if (busy || unavailable || browsing || leaving || composing.current) return;
      if (pending) return void save(pending.body as MemberInput);
      const data = new FormData(event.currentTarget);
      const input = peopleInput(data);
      if (!input.name || !input.provider_id) {
        setInvalid({ name: !input.name, agent: !input.provider_id });
        event.currentTarget.querySelector<HTMLElement>(!input.name ? "[name=name]" : ".model-trigger")?.focus();
        return;
      }
      const body: MemberInput = {
        ...input,
        profile_id: editing?.profile_id ?? selected?.id,
        lifecycle: editing?.lifecycle ?? "permanent",
      };
      if (body.profile_id && !body.model) body.use_runner_model = true;
      if (body.profile_id && !body.thinking_level) body.use_runner_thinking_level = true;
      void save(body);
    }}>
      {selected && unavailable && (catalog?.loading ? <p role="status">{t("正在核对模板…")}</p> :
        catalog?.error ? <AlertBanner size="sm" variant="danger" title={t("模板核对失败，{0}", catalog.error)}
          action={{ label: t("重新读取模板"), onClick: catalog.retry }} /> :
        <p role="alert">{current ? t("预设模板已更新") : t("预设模板已不可用")}{t("，请更换模板或从空白开始。")}</p>)}
      <fieldset disabled={busy || !!pending || leaving} aria-label={t("成员资料")}>
        <IdentityFields name={item?.name} draft={avatar ?? originalAvatar ?? defaultAppearance(selected?.id ?? "bot")}
          automatic={!editing && !avatar} onChange={setAvatar} busy={busy} invalid={invalid.name}
          onReset={() => setAvatar(editing ? defaultAppearance(editing.id) : undefined)} />
        <Textarea name="role" label={<>{t("角色")}<span className="muted">{t("（选填）")}</span></>}
          aria-label={t("角色")} placeholder={t("描述职责、偏好与协作边界")} defaultValue={item?.role} minRows={2} />
        <ModelFields providers={providers} initial={item} owner={item?.id} invalid={invalid.agent} onApply={changed} />
        <MemberSkills skills={item?.skills} onChange={changed} />
      </fieldset>
      {failure && <p role="alert">{failure}<br />{pending ? t("请先核对成员名单，原请求见「写入待确认」。") : t("请核对后再保存。")}</p>}
      {leaving ? <div className="template-exit">
        <p role="alert">{pending ? t("退出后，原请求仍保留在「写入待确认」。") + (avatar ? t("头像草稿会丢失。") : "") : t("退出会放弃本次成员修改。")}</p>
        <div className="button-row">
          <Button type="button" variant="secondary" ref={keep} onClick={leave}>{pending ? t("留在此处") : t("继续编辑")}</Button>
          <Button type="button" variant={pending ? "secondary" : "destructive"} onClick={close}>{pending ? t("退出编辑") : t("放弃修改")}</Button>
        </div>
      </div> : <div className="button-row">
        {selected && !pending && <Button type="button" variant="secondary" ref={back} disabled={busy} onClick={() => setEditor("browse")}>{t("更换模板")}</Button>}
        <Button type="submit" variant="primary" ref={submit} disabled={busy || unavailable}>{busy ? t("正在保存…") : pending ? t("原样重试") : t("保存成员")}</Button>
      </div>}
    </form>}
  </DialogSurface>;
}

function RosterText({ text, name }: { text: string; name?: boolean }) {
  const ref = useRef<HTMLSpanElement>(null);
  const [clipped, setClipped] = useState(false);
  useLayoutEffect(() => {
    const node = ref.current!;
    const measure = () => setClipped(node.scrollWidth > node.clientWidth);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    return () => observer.disconnect();
  }, [text]);
  return <span ref={ref} className={name ? "roster-name" : "roster-role"} role={clipped ? "button" : undefined}
    tabIndex={clipped ? 0 : undefined} data-tip={clipped ? text : undefined} data-tip-on-click={clipped || undefined}
    onKeyDown={event => {
      if (clipped && (event.key === "Enter" || event.key === " ")) {
        event.preventDefault();
        event.currentTarget.click();
      }
    }}>{text}</span>;
}

export function Members({ path, channel, members, profiles, providers, catalog, botRevision, error, loading, onRetry, onMention, onMutation }: {
  loading?: boolean; onRetry?: () => void;
  botRevision?: number;
  catalog?: TemplateCatalog;
  channel?: Channel;
  path: string; members: Member[]; profiles: AgentProfile[]; providers: ProviderStatus[]; error?: string;
  onMention: (id: string) => void; onMutation: () => void;
}) {
  const [editor, setEditor, editorKey] = useDialogEntry<Editor | "bots">();
  const [addMenuOpen, setAddMenuOpen] = useState(false);
  const [prevAddPath, setPrevAddPath] = useState(path);
  const addTrigger = useRef<HTMLButtonElement>(null);
  const [menu, setMenu] = useState<{ id: string; x: number; y: number }>();
  const target = members.find(item => item.id === menu?.id && item.status === "active");
  const readOnly = useContext(MemberWork)?.readOnly;
  if (prevAddPath !== path) {
    setPrevAddPath(path);
    if (addMenuOpen) setAddMenuOpen(false);
  }
  if (readOnly && addMenuOpen) {
    setAddMenuOpen(false);
  }
  const actionTrigger = useRef<HTMLElement | null>(null);
  const [action, setAction] = useState<{ id: string; kind: "avatar" | "leave" }>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const formerHeading = useRef<HTMLHeadingElement>(null);
  const [headingVisible, setHeadingVisible] = useState(false);
  const removing = useRef(false);
  function open(value?: typeof editor) {
    setFailure("");
    setAction(undefined);
    setEditor(value);
    if (!value) actionTrigger.current?.focus({ preventScroll: true });
  }

  function openFromAdd(value: "create" | "browse" | "bots") {
    actionTrigger.current = addTrigger.current;
    open(value);
  }

  function openAction(id: string, kind: "avatar" | "leave") {
    setFailure("");
    setAction({ id, kind });
  }

  function closeAction() {
    setAction(undefined);
    setFailure("");
    actionTrigger.current?.focus({ preventScroll: true });
  }

  async function mutate(fn: () => Promise<Member>) {
    if (removing.current || readOnly) return;
    removing.current = true;
    setBusy(true);
    setFailure("");
    try {
      await fn();
      open();
      onMutation();
    } catch (error) { setFailure(errorText(error)); }
    finally {
      removing.current = false;
      setBusy(false);
    }
  }

  const active = members.filter(member => member.status === "active");
  const former = members.filter(member => member.status === "left");
  const empty = !members.length && !loading && !error;
  useLayoutEffect(() => {
    const heading = formerHeading.current;
    if (!heading || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) => {
      setHeadingVisible(entry.isIntersecting && entry.intersectionRatio >= 0.99);
    }, { root: heading.closest(".member-directory"), threshold: 0.99 });
    observer.observe(heading);
    return () => observer.disconnect();
  }, [active.length, former.length]);
  useLayoutEffect(() => {
    if (menu && (!target || readOnly)) setMenu(undefined);
    if (action && (readOnly || !members.some(member => member.id === action.id && member.status === "active"))) {
      setAction(undefined);
      setFailure("");
    }
    if (readOnly) {
      setEditor(undefined);
    }
  }, [members, menu, target, action, readOnly]);

  const { actions, fallback, runs, fresh } = useMemberActivity();
  const locale = useLocale();
  const labels = useMemo(() => recipientNames(members), [members, locale]);
  const names = useMemo(() => memberLabels(members), [members, locale]);
  function rosterName(id: string) {
    const { roster, suffix, identifier } = names.get(id)!;
    return suffix && !identifier ? `${roster} ${suffix}` : roster;
  }
  function progress(member: Member) {
    const action = actions.get(member.id);
    if (!action) return;
    const activeRuns = [...runs.values()].filter(run => !run.closed && run.member_id === member.id);
    const label = labels.get(member.id)?.recipient ?? t("成员");
    const tone = statusTone(action.mood === "question" ? "waiting" : action.mood);
    return <>
      {(!activeRuns.length || action.mood === "question" || action.mood === "blocked" || action.mood === "unknown") &&
        <Badge size="sm" data-tone={tone === "neutral" ? undefined : tone}>{action.label}</Badge>}
      {activeRuns.map(run => <LiveStep key={run.turn_id} run={run} fresh={fresh} member={member} roster parallel={activeRuns.length > 1}
        target={runTarget(run, label, activeRuns.length > 1)} />)}
    </>;
  }

  const groupFull = channel?.bot_group && active.length >= maxBotGroupMembers;
  const minimum = channel?.bot_group && active.length <= minBotGroupMembers ? t("群聊至少保留 2 个 Bot") : undefined;
  const blocked = readOnly ? t("频道已归档，不能添加成员") : busy ? t("正在移出成员") : groupFull ? t("群聊最多容纳 6 个 Bot") : undefined;
  const add = channel?.bot_group ? <Button ref={addTrigger} type="button" variant="ghost" className="member-add"
    aria-haspopup="dialog" aria-description={blocked} disabled={!!blocked} onClick={() => openFromAdd("bots")}>
    <Icon name="plus" size={17} />{t("添加 Bot")}
  </Button> : <DropdownMenu
    portal
    placement="top"
    align="end"
    className="member-add-menu"
    width={200}
    menuLabel={t("添加成员")}
    open={addMenuOpen}
    onOpenChange={setAddMenuOpen}
    disabled={busy || readOnly}
    trigger={<Button ref={addTrigger} type="button" variant="ghost" className="member-add" aria-description={blocked}>
      <Icon name="plus" size={17} />{t("添加 Bot")}
    </Button>}
    groups={[{
      items: [
        { id: "blank", label: t("从空白开始"), opensDialog: true, icon: <Icon name="plus" size={16} />, onSelect: () => openFromAdd("create") },
        { id: "templates", label: t("浏览模板"), opensDialog: true, icon: <Icon name="profiles" size={16} />, onSelect: () => openFromAdd("browse") },
        { id: "bots", label: t("选用已有 Bot"), opensDialog: true, icon: <Icon name="bots" size={16} />, onSelect: () => openFromAdd("bots") },
      ],
    }]}
  />;
  return <><div className="member-directory">
    {loading && <p role="status">{t("正在读取频道成员…")}</p>}
    {active.length > 0 && fallback.mood === "unknown" && <p role="status" className="muted">{fallback.label}</p>}
    {error && <AlertBanner variant="danger" size="sm"
      title={t(members.length ? "成员更新失败，显示上次结果：{0}" : "成员读取失败：{0}", error)}
      action={onRetry && { label: t("重新读取成员"), onClick: onRetry }} />}
    {!editor && !action && failure && <p role="alert">{failure}</p>}
    {editor && !readOnly && (typeof editor === "string" || active.some(member => member.id === editor.id)) &&
      <MemberEditor key={editorKey} trigger={actionTrigger.current} initial={editor} path={path} profiles={profiles} providers={providers} catalog={catalog}
        members={active} botRevision={botRevision}
        onMutation={onMutation} onClose={() => setEditor(undefined)} />}
    {menu && target && !readOnly && !busy && !action && <ContextMenu anchor={actionTrigger.current} x={menu.x} y={menu.y}
      heading={labels.get(target.id)?.recipient} label={t("{0} 快捷操作", target.name || t("成员"))} groups={[
      target.task_id ? [] : [{ id: "mention", label: t("提及"), hint: t("加入主聊天窗草稿"), icon: "at", onSelect: () => onMention(target.id) }],
      [
        { id: "edit", label: t("编辑{0}", target.name || t("成员")), icon: "edit", onSelect: () => open(target) },
        ...(!target.bot_id ? [{ id: "avatar", label: t("更换头像"), icon: "profiles" as const, hint: t("仅此浏览器"), onSelect: () => openAction(target.id, "avatar") }] : []),
      ],
      [{ id: "leave", label: t("将{0}移出频道", target.name || t("该成员")), icon: "removeMember", danger: true,
        disabled: !!minimum, hint: minimum, onSelect: () => openAction(target.id, "leave") }],
    ]} onClose={reason => {
      setMenu(undefined);
      if (reason === "escape") actionTrigger.current?.focus({ preventScroll: true });
    }} />}
    {[...active, ...former].map((member, index) => <Fragment key={member.id}>
      {(index === 0 || index === active.length) && <h3 ref={member.status === "left" ? formerHeading : undefined}>
        {member.status === "active" ? t("已加入 {0}", active.length) : t("已退出 {0}", former.length)}
      </h3>}
      <article className="member-row" data-status={member.status}
        aria-label={member.status === "left" ? t("{0} 已退出", names.get(member.id)!.roster) : undefined}
        onContextMenuCapture={event => {
          if (member.status !== "active" || readOnly || busy || action) return;
          event.preventDefault();
          event.stopPropagation();
          actionTrigger.current = (event.target as Element).closest("button") ?? event.currentTarget.querySelector("button");
          setMenu({ id: member.id, x: event.clientX, y: event.clientY });
        }}
        onKeyDownCapture={event => {
          if (member.status !== "active" || readOnly || busy || action ||
            !(event.key === "ContextMenu" || event.shiftKey && event.key === "F10")) return;
          event.preventDefault();
          event.stopPropagation();
          actionTrigger.current = event.target as HTMLElement;
          const rect = event.currentTarget.getBoundingClientRect();
          setMenu({ id: member.id, x: rect.left, y: rect.bottom });
        }}>
        <MemberAvatar member={member} displayName={names.get(member.id)!.roster} size={40} activity={member.status === "active" ? actions.get(member.id) ?? fallback : undefined} onRecipient={() => onMention(member.id)} />
        <div className="member-identity">
          {member.status === "active" ? <MemberNameTrigger member={member} displayName={names.get(member.id)!.roster} onRecipient={() => onMention(member.id)}>
            <MemberName id={member.id}>{rosterName(member.id)}</MemberName>
          </MemberNameTrigger> : <RosterText text={names.get(member.id)!.roster} name />}
          {member.status === "left" && !headingVisible && <span className="roster-left">{t("已退出")}</span>}
          {member.status === "active" && progress(member)}
          {member.status === "left" && member.role && <RosterText text={member.role} />}
        </div>
        {member.status === "active" && !readOnly && <div className="roster-actions">
          <Button type="button" variant="icon" aria-haspopup="dialog" aria-label={t("设置 {0} 的 Agent", member.name || t("成员"))}
            data-tip={t("设置")} disabled={busy}
            onClick={event => { actionTrigger.current = event.currentTarget; open(member); }}>
            <Icon name="settings" size={15} />
          </Button>
          <Button type="button" variant="icon" aria-haspopup="menu" aria-expanded={menu?.id === member.id}
            aria-label={t("成员操作 {0}", labels.get(member.id)?.recipient)} data-tip={t("更多")} disabled={busy}
            aria-disabled={!!action} onClick={event => {
              if (action) return;
              if (menu?.id === member.id) return setMenu(undefined);
              actionTrigger.current = event.currentTarget;
              const rect = event.currentTarget.getBoundingClientRect();
              setMenu({ id: member.id, x: rect.left, y: rect.bottom + 4 });
            }}><Icon name="more" size={16} /></Button>
          <button type="button" disabled={busy || !!minimum} className="roster-remove"
            aria-label={t("将{0}移出频道", rosterName(member.id))} aria-description={minimum}
            onClick={event => {
              if (action) return;
              actionTrigger.current = event.currentTarget;
              openAction(member.id, "leave");
            }}>{t("移出")}</button>
        </div>}
        {action?.id === member.id && !member.bot_id && member.status === "active" && action.kind === "avatar" &&
          <AvatarEditor id={member.id} onClose={closeAction} />}
        {action?.id === member.id && member.status === "active" && action.kind === "leave" && <div className="people-confirm" onKeyDown={event => {
          if (event.key !== "Escape" || event.nativeEvent.isComposing) return;
          event.stopPropagation();
          if (!busy) closeAction();
        }}>
          <p>{channel ? t("确认将{0}移出「{1}」频道？", labels.get(member.id)?.recipient ?? "", channel.name) :
            t("确认将{0}移出频道？", labels.get(member.id)?.recipient ?? "")}</p>
          <p>{member.lifecycle === "temporary" && t("此成员为临时成员。")}{t("{0}负责的未完任务可能进入待交接，待执行的委派可能停止。", member.name || t("该成员"))}</p>
          {minimum && <p role="status">{minimum}</p>}
          {failure && <p role="alert">{failure}</p>}
          <div className="button-row">
            <Button type="button" variant="secondary" autoFocus disabled={busy} onClick={closeAction}>{t("取消")}</Button>
            <Button type="button" variant="destructive" disabled={busy || !!minimum} onClick={() => void mutate(() => request<Member>(`${path}/members/${encodeURIComponent(member.id)}`, { method: "DELETE" }))}>
              {t("确认移出{0}", rosterName(member.id))}
            </Button>
          </div>
        </div>}
      </article>
    </Fragment>)}
    {empty && <EmptyState size="sm" headingAs="p" className="people-empty" announce={false} title={t("暂无频道成员")}
      description={readOnly ? t("频道已归档，成员名单只读。") : t("可从空白开始、浏览模板或选用已有 Bot。")} />}
  </div>{add}
    {channel?.bot_group && blocked && <small className="people-hint" role="status">{blocked}</small>}
  </>;
}

function TemplateRole({ role, name }: { role: string; name: string }) {
  const [expanded, setExpanded] = useState(false);
  const first = role.split(/\r?\n/, 1)[0];
  const content = useRef<HTMLSpanElement>(null);
  const [clipped, setClipped] = useState(false);
  useLayoutEffect(() => {
    if (expanded || first !== role) return;
    const node = content.current!;
    const measure = () => setClipped(node.scrollHeight > node.clientHeight);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    return () => observer.disconnect();
  }, [first, role, expanded]);
  return <p data-expanded={expanded}><span ref={content}>{expanded ? role : first}</span>
    {(clipped || first !== role) && <Button type="button" variant="link" aria-expanded={expanded} aria-description={name}
      onClick={() => setExpanded(current => !current)}>{expanded ? t("收起角色") : t("展开角色")}</Button>}
  </p>;
}

export function Profiles({ profiles, providers, error, updating, onMutation }: {
  profiles?: AgentProfile[]; providers: ProviderStatus[]; error?: string; updating?: boolean; onMutation: () => void;
}) {
  const link = useProfileLink();
  const [editor, setEditor] = useState<AgentProfile | "create" | null>(link.target === "new" ? "create" : null);
  const [archiving, setArchiving] = useState("");
  const [archived, setArchived] = useState<ReadonlySet<string>>(new Set());
  const shown = profiles?.filter(profile => !archived.has(profile.id));
  const matches = matching(shown, providers, link.query);
  const create = useRef<HTMLButtonElement>(null);
  const editTrigger = useRef<HTMLButtonElement>(null);
  const results = useRef<HTMLDivElement>(null);
  const [returning, setReturning] = useState<string>();
  const source = useRef<HTMLButtonElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const confirmation = useRef<HTMLDivElement>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const editing = editor && editor !== "create" ? editor : undefined;
  const path = `${api}/agent-profiles`;

  useLayoutEffect(() => {
    if (!link.target || editor || !profiles || error || updating) return;
    const profile = profiles.find(item => item.id === link.target && !item.archived_at);
    if (profile) setEditor(profile);
    else link.open();
  }, [link.target, editor, profiles, error, updating]);

  useLayoutEffect(() => {
    if (archiving && confirmation.current) {
      if (busy) confirmation.current.focus({ preventScroll: true });
      else cancel.current?.focus();
    } else if (source.current) {
      if (!source.current.isConnected) (create.current ?? results.current?.querySelector("button"))?.focus();
      source.current = null;
    }
  }, [archiving, busy, profiles]);

  useLayoutEffect(() => {
    if (returning !== undefined && !editor) {
      (editTrigger.current ?? create.current ?? results.current?.querySelector("button"))?.focus();
      setReturning(undefined);
    }
  }, [returning, editor]);

  function dismissArchive() {
    setFailure("");
    setArchiving("");
    source.current?.focus({ preventScroll: true });
  }

  async function mutate(operation: () => Promise<AgentProfile>) {
    if (busy) return;
    setBusy(true);
    setFailure("");
    try {
      await operation();
      if (archiving) setArchived(previous => new Set(previous).add(archiving));
      setEditor(null);
      setArchiving("");
      onMutation();
    } catch (error) { setFailure(errorText(error)); }
    finally { setBusy(false); }
  }

  function open(value: typeof editor) {
    link.open(value === "create" ? "new" : value?.id);
    if (!value) setReturning(editing?.id ?? "");
    setEditor(value);
    setArchiving("");
    setFailure("");
  }

  return <div className="workspace-page ws-stack profiles">
    {!editor && !!shown?.length && <div className="page-heading profile-list-heading">
      <Input className="catalog-search" type="search" aria-label={t("搜索模板")} placeholder={t("搜索名称、角色或模型")}
        leadingIcon={<Icon name="search" size={16} />} clearable value={link.query} disabled={busy}
        onValueChange={value => { setArchiving(""); setFailure(""); link.setQuery(value); }} />
      <Button type="button" ref={create} variant="primary" disabled={busy} onClick={() => open("create")}>
        <Icon name="plus" size={16} />{t("新建模板")}
      </Button>
    </div>}
    <div className="ws-stack catalog-results" ref={results} role="group" aria-label={t("预设模板列表")} tabIndex={-1}>
      {error && <AlertBanner variant="danger" size="sm"
        title={t("模板读取失败：{0}{1}", error, profiles ? t(" 当前列表可能未更新。") : "")}
        action={{ label: updating ? t("正在读取…") : t("重新读取模板"), disabled: updating || busy, onClick: () => {
          results.current?.focus({ preventScroll: true });
          onMutation();
        } }} />}
      {editor && <ProfileEditor kind="template" record={editing} providers={providers}
        close={() => open(null)} saved={() => { link.setQuery(""); open(null); onMutation(); }} />}
      {!editor && !!shown?.length && !matches.length && <EmptyState compact announce={false}
        variant="no-results" title={t("没有匹配的模板")} secondaryAction={{ label: t("清除筛选"), onClick: () => link.setQuery("") }} />}
      {!editor && !!matches.length && <div className="profile-list">
        {matches.map(profile => <article key={profile.id} className="profile-row" aria-label={profile.name}
          data-archived={!!profile.archived_at} data-confirming={archiving === profile.id || undefined}>
          <div className="profile-identity">
            <Avatar id={profile.id} size={32} />
            <div><MemberName id={profile.id}>{profile.name}</MemberName>
              {profile.role && <TemplateRole name={profile.name} role={profile.role} />}
            </div>
          </div>
          <div className="profile-provider">
            <ProfileSummary profile={profile} providers={providers} />
          </div>
          {profile.archived_at ? <span className="profile-archived"><Badge>{t("已归档")}</Badge></span> : <div className="member-actions">
            <Button variant="icon" aria-label={t("归档")} aria-description={profile.name} aria-expanded={archiving === profile.id}
              data-tip={t("归档")} disabled={busy} onClick={event => {
                if (archiving === profile.id) return dismissArchive();
                source.current = event.currentTarget;
                setFailure("");
                setArchiving(profile.id);
              }}><Icon name="archive" size={17} /></Button>
            <Button variant="icon" className="profile-edit" ref={returning === profile.id ? editTrigger : undefined} aria-label={t("编辑模板")} aria-description={profile.name}
              data-tip={t("编辑")} disabled={busy} onClick={() => open(profile)}><Icon name="chevronRight" size={17} /></Button>
          </div>}
          {archiving === profile.id && !profile.archived_at && <div className="people-confirm" role="group"
            ref={confirmation} tabIndex={-1} aria-busy={busy}
            aria-label={t("归档模板「{0}」", profile.name)} onKeyDown={event => {
              if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
              event.preventDefault();
              event.stopPropagation();
              if (!busy) dismissArchive();
            }}>
            {failure ? <p role="alert">{t("归档「{0}」时出错：{1}", profile.name, failure)}</p> : <p>{t("归档「{0}」？", profile.name)}</p>}
            <p>{t("归档后，添加成员时将无法再选择此模板。")}</p>
            <div className="button-row">
              <Button type="button" variant="secondary" ref={cancel} disabled={busy} onClick={dismissArchive}>{t("取消")}</Button>
              <Button type="button" variant="destructive" disabled={busy} onClick={() => void mutate(() => request<AgentProfile>(`${path}/${encodeURIComponent(profile.id)}`, { method: "DELETE" }))}>{t("确认归档")}</Button>
            </div>
          </div>}
        </article>)}
      </div>}
      {!editor && !error && !profiles && <Data label={t("预设模板")} skeleton="rows" data={undefined} />}
      {!editor && !error && shown?.length === 0 && <EmptyState announce={false} title={t("暂无预设模板")}
        primaryAction={{ label: t("新建模板"), onClick: () => open("create") }} />}
    </div>
  </div>;
}
