import { createPortal } from "react-dom";
import { Fragment, useContext, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { ModelFields } from "./ModelFields";
import { Avatar, defaultAppearance, MemberName, Portrait, readAvatarDraft, resolveAppearance, saveAppearance, type Appearance } from "../../Avatar";
import { memberLabels } from "../../memberLabels";
import { Icon } from "../../Icon";
import { useMemberActivity } from "./MemberActivity";
import { LiveStep, runTarget } from "../chat/LiveActivity";
import { recipientNames } from "../chat/mentions";
import { MemberWork } from "./MemberWork";
import { ContextMenu } from "../../ui/ContextMenu";
import { ProfileSummary } from "./ProfileSummary";
import { AvatarEditor, AvatarOptions } from "./AvatarEditor";
import { MemberAvatar, MemberNameTrigger } from "./MemberAvatar";
import { api, errorText, request } from "../../api/client";
import type { AgentProfile, Member, MemberInput, ProfileInput, ProviderStatus } from "../../api/types";
import { statusTone } from "../../ui/format";
import "./people.css";

function text(data: FormData, key: string) {
  return String(data.get(key) ?? "").trim() || undefined;
}
const skills = (data: FormData) => (text(data, "skills") ?? "").split(/[\n,，]/).map(item => item.trim()).filter(Boolean);

function MemberIdentity({ member, template, avatar, onChange, busy }: {
  member?: Member; template?: AgentProfile; avatar?: Appearance; onChange: (value?: Appearance) => void; busy: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [initial] = useState(() => member ? readAvatarDraft(member.id) : defaultAppearance(template?.id ?? "bot"));
  const trigger = useRef<HTMLButtonElement>(null);
  const description = useId();
  const draft = avatar ?? initial;
  const { shape, tint } = resolveAppearance(draft);
  const automatic = !member && !avatar;
  const label = tint.name + shape.name;

  function collapse() {
    setOpen(false);
    trigger.current?.focus();
  }

  return <div className="bot-identity" onKeyDown={event => {
    if (!open || event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.preventDefault();
    event.stopPropagation();
    collapse();
  }}>
    <button type="button" className="bot-avatar" ref={trigger} disabled={busy} aria-expanded={open}
      aria-label="选择头像" data-tip="选择头像" aria-describedby={description} onClick={() => setOpen(!open)}>
      <span role="img" data-tint={tint.id} aria-label={automatic ? "自动头像示例" : "预览 " + label}><Portrait appearance={draft} size={56} /></span>
      <Icon name="edit" size={12} />
    </button>
    <div className="bot-name">
      <label className="ws-field"><span>名称<span className="ws-required" aria-hidden="true"> *</span></span>
        <input name="name" aria-label="名称" aria-required="true" readOnly={busy} defaultValue={member?.name ?? template?.name} />
      </label>
      <small id={description} aria-live="polite">{automatic ? "自动头像示例，保存成员后自动分配" :
        label + (shape.id === "pumpkin" ? " · 固定橙色" : "") + " · 头像仅存此浏览器"}</small>
    </div>
    {open && <div className="avatar-editor">
      <AvatarOptions draft={draft} automatic={automatic} disabled={busy} onChange={onChange} />
      <div className="button-row">
        <button type="button" disabled={busy} onClick={() => onChange(member ? defaultAppearance(member.id) : undefined)}>恢复默认头像</button>
        <button type="button" disabled={busy} className="button-secondary" onClick={collapse}>收起头像选项</button>
      </div>
    </div>}
  </div>;
}

function Fields({ item, providers }: { item?: Member | AgentProfile; providers: ProviderStatus[] }) {
  return <>
    <label>角色<textarea name="role" placeholder="描述职责、偏好与协作边界" defaultValue={item?.role} rows={2} /></label>
    <ModelFields providers={providers} initial={item} owner={item?.id} />
    <label>技能（以逗号或换行分隔）<textarea name="skills" placeholder="例如：go, sqlite, review" defaultValue={item?.skills?.join("\n")} rows={2} /></label>
  </>;
}

function peopleInput(data: FormData) {
  const account = data.get("account");
  const revision = Number(data.get("auth_revision"));
  return {
    ...(typeof account === "string" ? { account_policy: { account_id: account, auth_revision: revision || undefined } } : {}),
    name: text(data, "name"),
    role: text(data, "role"),
    provider_id: text(data, "provider"),
    model: String(data.get("model") ?? "").trim(),
    thinking_level: String(data.get("thinking") ?? "").trim(),
    skills: skills(data),
  };
}

type Editor = Member | "create" | "browse";
type TemplateCatalog = { loading: boolean; error?: string; retry: () => void };

export function MemberEditor({ initial, path, profiles, providers, catalog, onClose, onMutation }: {
  initial: Editor; path: string; profiles: AgentProfile[]; providers: ProviderStatus[];
  catalog?: TemplateCatalog;
  onClose: () => void; onMutation: () => void;
}) {
  const [editor, setEditor] = useState<Editor | "avatar-error">(initial);
  const [avatar, setAvatar] = useState<Appearance>();
  const modal = useRef<HTMLDialogElement>(null);
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<AgentProfile>();
  const [generation, setGeneration] = useState(0);
  const back = useRef<HTMLButtonElement>(null);
  const returning = useRef(false);
  const browsing = editor === "browse";
  const replacing = browsing && !!selected;
  useLayoutEffect(() => {
    const dialog = modal.current;
    if (!dialog) return;
    if (!dialog.open) dialog.showModal();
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

  function selectTemplate(profile?: AgentProfile) {
    setFailure("");
    setAvatar(undefined);
    setSelected(profile);
    setGeneration(previous => previous + 1);
    setSearch("");
    setEditor("create");
  }

  function close() {
    if (replacing) {
      returning.current = true;
      setSearch("");
      setEditor("create");
      return;
    }
    modal.current?.close();
    onClose();
  }

  async function mutate(fn: () => Promise<Member>) {
    setBusy(true);
    setFailure("");
    let member: Member;
    try {
      member = await fn();
    } catch (error) {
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

  const title = editor === "avatar-error" ? "成员已保存" : editing ? "编辑成员" : editor === "browse" ? "浏览模板" : "添加成员";
  const term = search.trim().toLowerCase();
  const options = !browsing || catalog?.loading || catalog?.error ? [] : profiles.filter(item => !item.archived_at &&
    [item.name, item.role, item.provider_id, item.model, providers.find(agent => agent.id === item.provider_id)?.name]
      .join(" ").toLowerCase().includes(term));

  const groups = new Map<string, AgentProfile[]>();
  for (const item of options) {
    const vendor = item.model?.includes("/") ? item.model.split("/")[0] : "";
    const key = [item.provider_id, vendor].filter(Boolean).join(" · ") || "其他";
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key)!.push(item);
  }

  return <dialog className="ui-dialog bot-dialog" ref={modal} aria-label={title}
    onCancel={event => { event.preventDefault(); if (!busy) close(); }}>
    <header><h3>{title}</h3>
      <button type="button" className={replacing ? "button-link" : "icon-button"} aria-label={replacing ? "返回成员表单" : "关闭"}
        disabled={busy} onClick={close}>{replacing ? "返回成员表单" : <Icon name="close" />}</button>
    </header>
    {editor === "avatar-error" && <p role="alert"><span className="sr-only">成员已保存，</span>头像未存入此浏览器。请检查本地存储权限，再到成员资料重选头像。</p>}
    {browsing && <div className="bot-templates">
      <input type="search" aria-label="搜索模板" placeholder="搜索名称、角色、服务商 ID 或模型" value={search}
        onKeyDown={event => {
          if (event.key !== "Enter" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || options.length !== 1) return;
          event.preventDefault();
          selectTemplate(options[0]);
        }} onChange={event => setSearch(event.target.value)} />
      {replacing && <p className="template-warning">选用模板或从空白开始会重填资料，并重置头像草稿。</p>}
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
        {catalog?.loading ? <p role="status">正在读取模板…</p> :
          catalog?.error ? <div role="alert">模板读取失败，{catalog.error}
            <button className="button-link" type="button" onClick={catalog.retry}>重新读取模板</button>
          </div> : !options.length && <p role="status">{term ? "没有匹配的模板" : "暂无可用模板"}</p>}
      </div>
      <button type="button" onClick={() => selectTemplate()}><Icon name="plus" />从空白开始</button>
    </div>}
    {editor !== "avatar-error" && (!browsing || replacing) && <form hidden={browsing} key={generation} className="ws-form bot-form" onSubmit={event => {
      event.preventDefault();
      if (busy || unavailable || browsing) return;
      const data = new FormData(event.currentTarget);
      const input = peopleInput(data);
      const body: MemberInput = {
        ...input,
        profile_id: editing?.profile_id ?? selected?.id,
        lifecycle: editing?.lifecycle ?? "permanent",
      };
      if (body.profile_id && !body.model) body.use_runner_model = true;
      if (body.profile_id && !body.thinking_level) body.use_runner_thinking_level = true;
      if (!body.name) { setFailure("请输入成员名称。"); return; }
      if (!body.provider_id) { setFailure("请选择 Agent。"); return; }
      const endpoint = editing ? `${path}/members/${encodeURIComponent(editing.id)}` : `${path}/members`;
      void mutate(() => request<Member>(endpoint, { method: editing ? "PATCH" : "POST", body }));
    }}>
      {selected && unavailable && (catalog?.loading ? <p role="status">正在核对模板…</p> :
        catalog?.error ? <div role="alert">模板核对失败，{catalog.error}
          <button type="button" className="button-link" onClick={catalog.retry}>重新读取模板</button>
        </div> : <p role="alert">{current ? "预设模板已更新" : "预设模板已不可用"}，请更换模板或从空白开始。</p>)}
      <MemberIdentity member={editing} template={selected} avatar={avatar} onChange={setAvatar} busy={busy} />
      <Fields item={editing ?? selected} providers={providers} />
      {failure && <p role="alert">{failure}</p>}
      <div className="button-row">
        {selected && <button type="button" className="button-secondary" ref={back} disabled={busy} onClick={() => setEditor("browse")}>更换模板</button>}
        <button className="primary" disabled={busy || unavailable}>保存</button>
      </div>
    </form>}
  </dialog>;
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

export function Members({ actions: actionHost, path, channelName, members, profiles, providers, catalog, error, loading, onRetry, onMention, onMutation }: {
  loading?: boolean; onRetry?: () => void;
  catalog?: TemplateCatalog;
  channelName?: string;
  path: string; members: Member[]; profiles: AgentProfile[]; providers: ProviderStatus[]; error?: string;
  onMention: (id: string) => void; onMutation: () => void;
  actions?: HTMLElement | null;
}) {
  const [editor, setEditor] = useState<Editor | null>(null);
  const [adding, setAdding] = useState<HTMLButtonElement>();
  const [menu, setMenu] = useState<{ id: string; x: number; y: number }>();
  const target = members.find(item => item.id === menu?.id && item.status === "active");
  const readOnly = useContext(MemberWork)?.readOnly;
  const actionTrigger = useRef<HTMLElement | null>(null);
  const [action, setAction] = useState<{ id: string; kind: "avatar" | "leave" }>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const formerHeading = useRef<HTMLHeadingElement>(null);
  const [headingVisible, setHeadingVisible] = useState(false);
  const removing = useRef(false);
  function open(value: Editor | null) {
    setFailure("");
    setAction(undefined);
    setEditor(value);
    if (!value) actionTrigger.current?.focus({ preventScroll: true });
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
      open(null);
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
    const root = heading.closest(".im-context");
    const header = root?.querySelector(".im-context-header")?.clientHeight ?? 0;
    const observer = new IntersectionObserver(([entry]) => {
      setHeadingVisible(entry.isIntersecting && entry.intersectionRatio >= 0.99);
    }, { root, rootMargin: `-${header}px 0px 0px`, threshold: 0.99 });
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
      setAdding(undefined);
      setEditor(null);
    }
  }, [members, menu, target, action, readOnly]);

  const { actions, fallback, runs, fresh } = useMemberActivity();
  const labels = useMemo(() => recipientNames(members), [members]);
  const names = useMemo(() => memberLabels(members), [members]);
  function progress(member: Member) {
    const action = actions.get(member.id);
    if (!action) return;
    const activeRuns = [...runs.values()].filter(run => !run.closed && run.member_id === member.id);
    const label = labels.get(member.id)?.recipient ?? "成员";
    const tone = statusTone(action.mood === "question" ? "waiting" : action.mood);
    return <>
      {(!activeRuns.length || action.mood === "question" || action.mood === "blocked" || action.mood === "unknown") &&
        <small className="ui-badge member-status" data-tone={tone === "neutral" ? undefined : tone}>{action.label}</small>}
      {activeRuns.map(run => <LiveStep key={run.turn_id} run={run} fresh={fresh} member={member} roster parallel={activeRuns.length > 1}
        target={runTarget(run, label, activeRuns.length > 1)} />)}
    </>;
  }

  const anchor = adding?.getBoundingClientRect();
  const blocked = readOnly ? "频道已归档，不能添加成员" : busy ? "正在移出成员" : undefined;
  const add = <button type="button" className={empty ? "button-link member-add" : "icon-button"} data-tip={blocked || "添加成员"}
    aria-label="添加成员" aria-description={blocked}
    aria-haspopup="menu" aria-expanded={!!adding} disabled={busy || readOnly}
    onClick={event => { actionTrigger.current = event.currentTarget; setAdding(adding ? undefined : event.currentTarget); }}>
    <Icon name="invite" size={17} />{empty && "添加成员"}
  </button>;
  return <div className="member-directory">
    {actionHost ? createPortal(add, actionHost) : add}
    {anchor && <ContextMenu anchor={adding} label="添加成员" x={anchor.left} y={anchor.bottom + 5} groups={[[
      { id: "blank", label: "从空白开始", icon: "plus", onSelect: () => open("create") },
      { id: "templates", label: "浏览模板", icon: "profiles", onSelect: () => open("browse") },
    ]]} onClose={reason => {
      setAdding(undefined);
      if (reason !== "select") open(null);
    }} />}
    {loading && <p role="status">正在读取频道成员…</p>}
    {active.length > 0 && fallback.mood === "unknown" && <p role="status" className="muted">{fallback.label}</p>}
    {error && <p role="alert">{members.length ? "成员更新失败，显示上次结果" : "成员读取失败"}：{error}
      {onRetry && <button type="button" className="button-link" onClick={onRetry}>重新读取成员</button>}
    </p>}
    {!editor && !action && failure && <p role="alert">{failure}</p>}
    {editor && !readOnly && (typeof editor === "string" || active.some(member => member.id === editor.id)) &&
      <MemberEditor initial={editor} path={path} profiles={profiles} providers={providers} catalog={catalog}
        onMutation={onMutation} onClose={() => open(null)} />}
    {menu && target && !readOnly && !busy && !action && <ContextMenu anchor={actionTrigger.current} x={menu.x} y={menu.y}
      heading={labels.get(target.id)?.recipient} label={(target.name || "成员") + " 快捷操作"} groups={[
      target.task_id ? [] : [{ id: "mention", label: "提及", hint: "加入主聊天窗草稿", icon: "at", onSelect: () => onMention(target.id) }],
      [
        { id: "edit", label: "编辑" + (target.name || "成员"), icon: "edit", onSelect: () => open(target) },
        { id: "avatar", label: "更换头像", icon: "profiles", hint: "仅此浏览器", onSelect: () => openAction(target.id, "avatar") },
      ],
      [{ id: "leave", label: "将" + (target.name || "该成员") + "移出频道", icon: "removeMember", danger: true, onSelect: () => openAction(target.id, "leave") }],
    ]} onClose={reason => {
      setMenu(undefined);
      if (reason === "escape") actionTrigger.current?.focus({ preventScroll: true });
    }} />}
    {[...active, ...former].map((member, index) => <Fragment key={member.id}>
      {(index === 0 || index === active.length) && <h3 ref={member.status === "left" ? formerHeading : undefined}>
        {member.status === "active" ? `已加入 · ${active.length}` : `已退出 · ${former.length}`}
      </h3>}
      <article className="member-row" data-status={member.status}
        aria-label={member.status === "left" ? `${names.get(member.id)!.roster} · 已退出` : undefined}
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
        <MemberAvatar member={member} displayName={names.get(member.id)!.roster} size={28} activity={member.status === "active" ? actions.get(member.id) ?? fallback : undefined} onRecipient={() => onMention(member.id)} />
        <div className="member-identity">
          {member.status === "active" ? <MemberNameTrigger member={member} displayName={names.get(member.id)!.roster} onRecipient={() => onMention(member.id)}>
            <MemberName id={member.id}>{names.get(member.id)!.roster}</MemberName>
          </MemberNameTrigger> : <RosterText text={names.get(member.id)!.roster} name />}
          {member.status === "left" && !headingVisible && <span className="roster-left">已退出</span>}
          {member.status === "active" && progress(member)}
          {member.role && <RosterText text={member.role} />}
        </div>
        {member.status === "active" && !readOnly && <div className="roster-actions">
          <button type="button" className="icon-button" aria-haspopup="dialog" aria-label={`设置 ${member.name || "成员"} 的 Agent`}
            data-tip={`设置 ${labels.get(member.id)?.recipient} 的 Agent`} disabled={busy}
            onClick={event => { actionTrigger.current = event.currentTarget; open(member); }}>
            <Icon name="settings" size={15} />
          </button>
          <button type="button" className="icon-button" aria-haspopup="menu" aria-expanded={menu?.id === member.id}
            aria-label={`成员操作 ${labels.get(member.id)?.recipient}`} data-tip="更多操作" disabled={busy}
            aria-disabled={!!action} onClick={event => {
              if (action) return;
              if (menu?.id === member.id) return setMenu(undefined);
              actionTrigger.current = event.currentTarget;
              const rect = event.currentTarget.getBoundingClientRect();
              setMenu({ id: member.id, x: rect.left, y: rect.bottom + 4 });
            }}><Icon name="more" size={16} /></button>
        </div>}
        {action?.id === member.id && member.status === "active" && action.kind === "avatar" &&
          <AvatarEditor id={member.id} onClose={closeAction} />}
        {action?.id === member.id && member.status === "active" && action.kind === "leave" && <div className="people-confirm" onKeyDown={event => {
          if (event.key !== "Escape" || event.nativeEvent.isComposing) return;
          event.stopPropagation();
          if (!busy) closeAction();
        }}>
          <p>确认将{labels.get(member.id)?.recipient}移出{channelName ? `「${channelName}」频道` : "频道"}？</p>
          <p>{member.lifecycle === "temporary" && "此成员为临时成员。"}{member.name || "该成员"}负责的未完任务可能进入待交接，待执行的委派可能停止。</p>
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
    {empty && <div className="people-empty">
      <p>暂无频道成员</p>
      <span>{readOnly ? "频道已归档，成员名单只读。" : "点添加成员，可从空白开始或浏览模板。"}</span>
    </div>}
  </div>;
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
    {(clipped || first !== role) && <button type="button" className="button-link" aria-expanded={expanded} aria-description={name}
      onClick={() => setExpanded(current => !current)}>{expanded ? "收起角色" : "展开角色"}</button>}
  </p>;
}

export function Profiles({ profiles, providers, error, updating, onMutation }: {
  profiles?: AgentProfile[]; providers: ProviderStatus[]; error?: string; updating?: boolean; onMutation: () => void;
}) {
  const [editor, setEditor] = useState<AgentProfile | "create" | null>(null);
  const [archiving, setArchiving] = useState("");
  const [archived, setArchived] = useState<ReadonlySet<string>>(new Set());
  const shown = profiles?.filter(profile => !archived.has(profile.id));
  const create = useRef<HTMLButtonElement>(null);
  const source = useRef<HTMLButtonElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const confirmation = useRef<HTMLDivElement>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const editing = editor && editor !== "create" ? editor : undefined;
  const path = `${api}/agent-profiles`;

  useLayoutEffect(() => {
    if (archiving && confirmation.current) {
      if (busy) confirmation.current.focus({ preventScroll: true });
      else cancel.current?.focus();
    } else if (source.current) {
      if (!source.current.isConnected) create.current?.focus();
      source.current = null;
    }
  }, [archiving, busy, profiles]);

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
    setEditor(value);
    setArchiving("");
    setFailure("");
  }

  return <div className="workspace-page ws-stack profiles">
    <header className="page-heading">
      <h1><Icon name="profiles" size={20} />预设模板</h1>
      {!editor && !!shown?.length && <span className="profile-count">{shown.length} 个模板</span>}
      {!editor && <button ref={create} className="primary" disabled={busy} onClick={() => open("create")}><Icon name="plus" size={16} /> 新建模板</button>}
    </header>
    {error && <div role="alert" className="profiles-error">
      <span>模板读取失败：{error}{profiles && " 当前列表可能未更新。"}</span>
      <button type="button" className="button-link" disabled={updating || busy}
        onClick={onMutation}>{updating ? "正在读取…" : "重新读取模板"}</button>
    </div>}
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
      <label>名称<input name="name" autoFocus placeholder="例如：后端工程师" defaultValue={editing?.name} /></label>
      <Fields item={editing} providers={providers} />
      {failure && <p role="alert">{failure}</p>}
      <div className="button-row">
        <button type="button" className="button-secondary" disabled={busy} onClick={() => open(null)}>关闭</button>
        <button className="primary" disabled={busy}>保存模板</button>
      </div>
    </form></div>}
    {!editor && shown && shown.length > 0 && <div className="profile-list">
      <div className="profile-labels" aria-hidden="true"><span>名称和角色</span><span>Agent、模型与推理级别</span></div>
      {shown.map(profile => <article key={profile.id} className="profile-row" aria-label={profile.name}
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
        {profile.archived_at ? <span className="muted ui-badge">已归档</span> : <div className="member-actions">
          <button className="icon-button" aria-label="编辑模板" aria-description={profile.name}
            data-tip={"编辑模板「" + profile.name + "」"} disabled={busy} onClick={() => open(profile)}><Icon name="edit" size={17} /></button>
          <button className="icon-button" aria-label="归档" aria-description={profile.name} aria-expanded={archiving === profile.id}
            data-tip={"归档模板「" + profile.name + "」"} disabled={busy} onClick={event => {
              if (archiving === profile.id) return dismissArchive();
              source.current = event.currentTarget;
              setFailure("");
              setArchiving(profile.id);
            }}><Icon name="archive" size={17} /></button>
        </div>}
        {archiving === profile.id && !profile.archived_at && <div className="people-confirm" role="group"
          ref={confirmation} tabIndex={-1} aria-busy={busy}
          aria-label={"归档模板「" + profile.name + "」"} onKeyDown={event => {
            if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
            event.preventDefault();
            event.stopPropagation();
            if (!busy) dismissArchive();
          }}>
          {failure ? <p role="alert">归档「{profile.name}」时出错：{failure}</p> : <p>归档「{profile.name}」？</p>}
          <p>归档后，添加成员时将无法再选择此模板。</p>
          <div className="button-row">
            <button type="button" className="button-secondary" ref={cancel} disabled={busy} onClick={dismissArchive}>取消</button>
            <button type="button" className="danger-solid" disabled={busy} onClick={() => void mutate(() => request<AgentProfile>(`${path}/${encodeURIComponent(profile.id)}`, { method: "DELETE" }))}>确认归档</button>
          </div>
        </div>}
      </article>)}
    </div>}
    {!editor && !error && !profiles && <p role="status">正在读取预设模板…</p>}
    {!editor && !error && shown?.length === 0 && <div className="people-empty">
      <p>暂无预设模板</p>
      <span>添加成员时可复用角色、Agent 和模型。</span>
    </div>}
  </div>;
}
