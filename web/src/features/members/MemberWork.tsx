import { byLocale } from "../../i18n";
import { t } from "../../i18n/members";
import { createContext, useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { DialogSurface, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { handleMenuKey } from "../../ui/menuKeys";
import { Avatar, MemberName, useIdentity } from "../../Avatar";
import { Icon } from "../../Icon";
import { channelPath, query } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { Decision, Member, MemberWorkItem, Page } from "../../api/types";
import { formatDateTime, formatShortDateTime, statusTone } from "../../ui/format";
import { CursorPagination } from "../../ui/Pagination";
import type { ChatAuthor } from "../chat/authorNames";
import { statuses } from "../chat/liveStatus";
import { questionSummary } from "../inbox/inboxData";
import { taskStates } from "../operations/task-status";
import { AvatarEditor } from "./AvatarEditor";
import { decisionMember, runAction, useMemberActivity } from "./MemberActivity";

type WorkContext = {
  revision: number;
  readOnly: boolean;
  administratorId?: string;
  decisionError?: string;
  recipientTarget?: string;
  questionSource?: (decision: Decision) => string;
  onMention: (id: string) => void;
  onQuestion: (decision: Decision) => void;
  onTask: (id: string) => void;
  onRun: (member: Member, turn: string, target: "timeline" | "usage" | "reconcile") => void;
  onEdit?: (id: string) => void;
  onDocuments?: (bot: { id: string; name: string }) => void;
  onHistory: (member: Member) => void;
  onRuns: (member: Member) => void;
};

export const MemberWork = createContext<WorkContext | undefined>(undefined);

const groups = { turns: "当前运行", tasks: "负责和受托的任务", history: "历史记录" } as const;
const delegationLabels = { active: "已委派", waiting_dependencies: "等待依赖", reported: "已回报", suppressed: "已停止" } as const;
const kinds = { turn: "追踪", task: "负责", delegation: "受托" } as const;

const fullMinute = byLocale(locale => new Intl.DateTimeFormat(locale, {
  year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false,
}));

function WorkTime({ at }: { at: string }) {
  const date = new Date(at);
  if (!(date.getUTCFullYear() > 1)) return <small>{t("时间未知")}</small>;
  const year = date.getFullYear();
  const stamp = formatDateTime(at) + " " + at;
  return <Button type="button" variant="link" className="work-time" aria-label={t("记录于 {0}", stamp)} data-tip={stamp} data-tip-on-click>
    <time dateTime={at}>{year !== new Date().getFullYear() ? fullMinute().format(date) : formatShortDateTime(at)}</time>
  </Button>;
}

function workStatus(item: MemberWorkItem, memberId: string, activity: ReturnType<typeof useMemberActivity>) {
  if (item.kind === "task") return taskStates[item.state];
  if (item.kind === "delegation") return t(delegationLabels[item.state]);
  if (item.section === "turns") {
    if (activity.fallback.mood === "unknown") return t("状态未知");
    const run = activity.fresh && activity.runs.get(item.id);
    if (run && run.member_id === memberId && !run.closed) {
      const action = runAction(run);
      return action.detail ?? action.label;
    }
  }
  return item.state === "succeeded" ? t("已完成") : statuses[item.state];
}

function WorkRows({ rows, member, context, close }: {
  rows: MemberWorkItem[]; member: Member; context: WorkContext; close: () => void;
}) {
  const activity = useMemberActivity();
  function open(item: MemberWorkItem, target: "timeline" | "usage") {
    close();
    if (item.kind === "turn") context.onRun(member, item.id, target);
    else context.onTask(item.task_id);
  }
  return Object.entries(groups).map(([section, key]) => {
    const title = t(key);
    const items = rows.filter(item => item.section === section);
    if (!items.length) return null;
    return <div key={section} role="group" aria-label={title} className="work-group">
      <strong>{title}</strong>
      {items.map(item => {
        const subject = item.title || t("频道消息");
        const status = t(kinds[item.kind]) + " " + workStatus(item, member.id, activity);
        return <div key={item.kind + item.id} className="work-row">
          <div className="work-entry">
            <button type="button" className="work-open" aria-label={subject + " " + status}
              onClick={() => open(item, "timeline")}>{subject}</button>
            <small aria-hidden="true">{status}</small>
            <WorkTime at={item.created_at} />
          </div>
          {item.kind === "turn" && <Button type="button" variant="link" aria-label={t("用量 {0}", subject)}
            onClick={() => open(item, "usage")}>{t("用量")}</Button>}
        </div>;
      })}
    </div>;
  });
}

function questionTitle(context: WorkContext, questions: readonly Decision[], question: Decision) {
  const title = questionSummary(question.question);
  const same = questions.filter(item => questionSummary(item.question) === title);
  const source = context.questionSource?.(question) || question.channel_name || t("频道");
  const repeat = same.some(item => item !== question && context.questionSource?.(item) === context.questionSource?.(question));
  return <span>{title}{same.length > 1 && <small>{source}{repeat && " " + (same.indexOf(question) + 1)}</small>}</span>;
}

function ProfileAvatarButton({ id, name, children }: { id: string; name: string; children: ReactNode }) {
  const [trigger, setTrigger, key] = useDialogEntry<HTMLButtonElement>();

  return <>
    <button type="button" role="menuitem" tabIndex={-1} className="profile-avatar-edit"
      aria-label={t("更换头像")} data-tip={t("换头像")} aria-haspopup="dialog" onClick={event => setTrigger(event.currentTarget)}>
      {children}
      <Icon name="edit" size={22} className="profile-avatar-pencil" />
    </button>
    {trigger && createPortal(<ProfileAvatarDialog key={key} id={id} name={name} trigger={trigger}
      onClose={() => setTrigger(undefined)} />, document.body)}
  </>;
}

function ProfileAvatarDialog({ id, name, trigger, onClose }: {
  id: string; name: string; trigger: HTMLButtonElement; onClose: () => void;
}) {
  const dialog = useDialogExit(onClose);
  const modal = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    modal.current?.querySelector<HTMLInputElement>("input:checked")?.focus();
  }, []);

  return <DialogSurface {...dialog} trigger={trigger} ref={modal} className="ui-dialog profile-avatar-dialog"
    aria-label={t("更换头像")} aria-description={name} data-member-popup-sub="true">
    <header className="ui-dialog-header">
      <h2>{t("更换头像 ")}<span>{name}</span></h2>
      <Button type="button" variant="icon" aria-label={t("关闭头像编辑器")} onClick={dialog.onDismiss}>
        <Icon name="close" />
      </Button>
    </header>
    <AvatarEditor id={id} onClose={dialog.onDismiss} />
  </DialogSurface>;
}

function ProfileValue({ label, value }: { label: string; value: string }) {
  const [expanded, setExpanded] = useState(false);
  if (value.length <= 18) return <span>{label} <code>{value}</code></span>;
  return <Button type="button" variant="link" role="menuitem" tabIndex={-1} aria-expanded={expanded}
    aria-label={label + " " + value} onClick={() => setExpanded(current => !current)}>
    {label}<code>{value}</code><Icon name="down" size={13} />
  </Button>;
}

function ProfileRole({ role }: { role: string }) {
  const [expanded, setExpanded] = useState(false);
  const standard = "负责频道接话、澄清需求和协调成员。";
  const first = role.startsWith(standard) ? standard : role.split("\n")[0];
  const long = first.length > 36 || first !== role;
  return <div className="profile-role">
    <p>{!long || expanded ? role : first.length > 36 ? Array.from(first).slice(0, 36).join("") + "…" : first}</p>
    {long && <Button type="button" variant="link" role="menuitem" tabIndex={-1}
      aria-expanded={expanded} onClick={() => setExpanded(value => !value)}>{expanded ? t("收起角色") : t("完整角色")}</Button>}
  </div>;
}

function ProfileSkills({ skills }: { skills: string[] }) {
  const [expanded, setExpanded] = useState(false);
  return <div className="profile-skills">
    <Button type="button" variant="link" role="menuitem" tabIndex={-1} aria-expanded={expanded} onClick={() => setExpanded(value => !value)}>
      {t("技能 {0}", skills.length)}<Icon name="down" size={13} />
    </Button>
    {expanded && <ul aria-label={t("技能")}>{skills.map(skill => <li key={skill}>{skill}</li>)}</ul>}
  </div>;
}

export function WorkMenu({ member, author, recipientTarget, onRecipient, close }: {
  member: Member; author?: ChatAuthor; recipientTarget?: string; onRecipient: () => void; close: () => void;
}) {
  const context = useContext(MemberWork);
  const { actions, fallback, decisions } = useMemberActivity();
  const identity = useIdentity(member.id);
  const action = actions.get(member.id) ?? fallback;
  const name = member.name || t("成员");
  const suffix = author ? undefined : identity.suffix;
  const title = author?.name ?? name;
  const questions = decisions.filter(item => decisionMember(item) === member.id);
  const canEdit = member.status === "active" && context?.onEdit && !context.readOnly;
  const botId = member.bot_id;
  const avatar = <Avatar id={member.id} size={50} mood={member.status === "left" ? undefined : action.mood} />;
  const recipient = member.status === "active" && !context?.readOnly && !member.task_id;
  const tone = statusTone(action.mood === "question" ? "waiting" : action.mood);
  const statusText = member.status === "left" ? t("已退出") : (action.mood === "working" && action.detail) || action.label;
  const isAdmin = context?.administratorId === member.id;
  const skills = Array.from(new Set(member.skills?.map(skill => skill.trim()).filter(Boolean) ?? []));
  const [moreOpen, setMoreOpen] = useState(false);
  const moreButton = useRef<HTMLButtonElement>(null);
  const moreMenu = useRef<HTMLDivElement>(null);

  function closeMore(restoreFocus: boolean) {
    setMoreOpen(false);
    if (restoreFocus) moreButton.current?.focus({ preventScroll: true });
  }

  function choose(callback: () => void) {
    close();
    callback();
  }

  useLayoutEffect(() => {
    const anchor = moreButton.current, popup = moreMenu.current;
    if (!moreOpen || !context || !anchor || !popup) return;
    const card = anchor.closest<HTMLElement>(".member-work");
    const position = () => {
      const rect = (card ?? anchor).getBoundingClientRect();
      const buttonRect = anchor.getBoundingClientRect();
      const { width, height } = popup.getBoundingClientRect();
      const margin = 8;
      const gap = 6;
      const fitsRight = rect.right + gap + width + margin <= window.innerWidth;
      const fitsLeft = rect.left - gap - width >= margin;
      const x = fitsRight ? rect.right + gap : fitsLeft ? rect.left - gap - width : buttonRect.right - width;
      const below = (anchor?.closest(".profile-header")?.getBoundingClientRect().bottom ?? buttonRect.bottom) + gap;
      const y = fitsRight || fitsLeft ? buttonRect.top : below + height + margin <= window.innerHeight ?
        below : buttonRect.top - height - gap;
      popup.style.left = `${Math.max(margin, Math.min(x, window.innerWidth - width - margin))}px`;
      popup.style.top = `${Math.max(margin, Math.min(y, window.innerHeight - height - margin))}px`;
    };
    function dismiss(event: PointerEvent) {
      const target = event.target;
      if (target instanceof Node && !popup?.contains(target) && !anchor?.contains(target)) setMoreOpen(false);
    }
    function onScroll(event: Event) {
      if (event.target instanceof Node && popup?.contains(event.target)) return;
      if (event.target instanceof Element && anchor?.isConnected && !event.target.contains(anchor)) return;
      setMoreOpen(false);
    }
    function onResize() {
      setMoreOpen(false);
    }
    position();
    popup.querySelector<HTMLButtonElement>("button")?.focus({ preventScroll: true });
    const resize = typeof ResizeObserver !== "undefined" && new ResizeObserver(() => position());
    if (resize) resize.observe(popup);
    window.addEventListener("pointerdown", dismiss, true);
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", onResize);
    return () => {
      if (resize) resize.disconnect();
      window.removeEventListener("pointerdown", dismiss, true);
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", onResize);
    };
  }, [moreOpen, !!context]);

  return <>
    <div className="profile-header" role="presentation">
      <div className="profile-header-actions" role="presentation">
        {context && <Button ref={moreButton} type="button" role="menuitem" tabIndex={-1}
          variant="icon" aria-label={t("更多操作")} data-tip={t("更多")}
          aria-haspopup="menu" aria-expanded={moreOpen} onClick={() => setMoreOpen(value => !value)}
          onKeyDown={event => {
            if (event.key === "Escape" && moreOpen) {
              event.preventDefault();
              event.stopPropagation();
              setMoreOpen(false);
            }
          }}>
          <Icon name="more" size={16} />
        </Button>}
        <Button type="button" role="menuitem" tabIndex={-1}
          variant="icon" className="work-close" aria-label={t("关闭成员资料")} onClick={close}>
          <Icon name="close" size={16} />
        </Button>
      </div>
      <div className="profile-avatar-wrap">
        {canEdit && !member.bot_id ? <ProfileAvatarButton key={member.id} id={member.id}
          name={identity.suffix ? name + " " + identity.suffix : name}>{avatar}</ProfileAvatarButton> : avatar}
      </div>
      <div className="profile-heading" role="presentation">
        <div className="profile-name-row" role="presentation">
          <MemberName id={member.id} distinguish={!author}>{title}</MemberName>
          {isAdmin && <Badge size="sm">{t("管理员")}</Badge>}
        </div>
        <small className="work-status" data-tone={member.status === "left" ? "neutral" : tone}>{statusText}</small>
      </div>
    </div>
    <div className="profile-body" role="presentation">
      {member.role && member.role !== suffix && <ProfileRole role={member.role} />}
      {(member.provider_id || member.model) && <div className="profile-config">
        {member.provider_id && <ProfileValue label="Agent" value={member.provider_id} />}
        {member.model && <ProfileValue label={t("模型")} value={member.model} />}
      </div>}
      {context?.decisionError ? <p role="alert">{t("待答问题读取失败：{0}", context.decisionError)}</p> :
        context && !!questions.length && <div role="group" aria-label={t("待答问题")} className="work-group work-questions">
          <strong>{t("待答问题")}</strong>
          {questions.map(question => <button type="button" role="menuitem" tabIndex={-1} key={question.id + ":" + question.version}
              onClick={() => choose(() => context.onQuestion(question))}>
            <Icon name="decisions" size={15} />
            {questionTitle(context, questions, question)}
          </button>)}
        </div>}
      {skills.length > 0 && <ProfileSkills skills={skills} />}
    </div>
    {(recipient || canEdit) && <div className="work-tools" role="group" aria-label={t("成员快捷操作")}>
      {canEdit && <Button type="button" variant="ghost" role="menuitem" tabIndex={-1} aria-haspopup="dialog" className="profile-agent-button"
        onClick={() => choose(() => context.onEdit?.(member.id))}>
        <Icon name="settings" size={16} />{t("Agent 设置")}
      </Button>}
      {canEdit && botId && context.onDocuments && <Button type="button" variant="ghost" role="menuitem" tabIndex={-1} aria-haspopup="dialog"
        className="profile-agent-button" onClick={() => choose(() => context.onDocuments?.({ id: botId, name }))}>
        <Icon name="file" size={16} />{t("Bot 文档")}
      </Button>}
      {recipient && <Button type="button" variant="ghost" role="menuitem" tabIndex={-1} className="profile-mention-button" onClick={() => choose(onRecipient)}>
        <Icon name="at" size={16} />{recipientTarget ? t("设为「{0}」的收件人", recipientTarget) : t("设为消息接收者")}
      </Button>}
    </div>}
    {context && moreOpen && createPortal(<div ref={moreMenu} className="member-popup profile-more-menu"
      data-member-popup-sub="true" role="menu" aria-label={t("{0}{1}的更多操作", title, suffix ? " " + suffix : "")}
      aria-description={author?.description}
      onKeyDown={event => handleMenuKey(event, key => {
        if (key === "Escape") closeMore(true);
        else {
          setMoreOpen(false);
          close();
        }
      })}>
      <button type="button" role="menuitem" tabIndex={-1} aria-label={t("成员工作记录")} aria-description={t("在频道侧栏打开")} onClick={() => {
        setMoreOpen(false);
        choose(() => context.onHistory(member));
      }}><Icon name="journal" size={16} />{t("成员工作记录")}<small>{t("频道侧栏")}</small></button>
      <button type="button" role="menuitem" tabIndex={-1} aria-label={t("Agent 运行日志")} aria-description={t("在工作区设置按成员筛选")} onClick={() => {
        setMoreOpen(false);
        choose(() => context.onRuns(member));
      }}><Icon name="runs" size={16} />{t("Agent 运行日志")}<small>{t("工作区设置")}</small></button>
    </div>, moreButton.current?.closest("dialog[open]") ?? document.body)}
  </>;
}

export function MemberWorkTitle({ member }: { member: Member }) {
  const { suffix } = useIdentity(member.id);
  const name = (member.name || t("成员")) + (suffix ? " " + suffix : "");
  const label = suffix ? t(" 工作记录") : t("的工作记录");
  const text = useRef<HTMLSpanElement>(null);
  const [clipped, setClipped] = useState(false);
  useLayoutEffect(() => {
    const target = text.current!;
    const measure = () => setClipped(target.scrollWidth > target.clientWidth);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(target);
    return () => observer.disconnect();
  }, [name]);

  return <h2 className="member-work-title" aria-label={name + label}>
    <span ref={text} tabIndex={clipped ? 0 : undefined} role={clipped ? "button" : undefined}
      data-tip={clipped ? name : undefined} data-tip-on-click={clipped || undefined}
      onKeyDown={event => {
        if (clipped && (event.key === "Enter" || event.key === " ")) {
          event.preventDefault();
          event.currentTarget.click();
        }
      }}>{name}</span>{label}
  </h2>;
}

function WorkRole({ role }: { role: string }) {
  const [expanded, setExpanded] = useState(false);
  const [clipped, setClipped] = useState(false);
  const text = useRef<HTMLParagraphElement>(null);
  useLayoutEffect(() => {
    if (expanded) return;
    const target = text.current!;
    const measure = () => setClipped(role.includes("\n") || target.scrollWidth > target.clientWidth);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(target);
    return () => observer.disconnect();
  }, [expanded, role]);
  return <div className="member-work-role" data-expanded={expanded}>
    <p ref={text}>{role}</p>
    {clipped && <Button type="button" variant="link" aria-expanded={expanded}
      onClick={() => setExpanded(value => !value)}>{expanded ? t("收起角色") : t("完整角色")}</Button>}
  </div>;
}

export function MemberWorkPanel({ member, onClose }: { member: Member; onClose: () => void }) {
  const context = useContext(MemberWork);
  const identity = useIdentity(member.id);
  const { actions, fallback, decisions } = useMemberActivity();
  const action = actions.get(member.id) ?? fallback;
  const questions = decisions.filter(item => decisionMember(item) === member.id);
  const records = useRef<HTMLDivElement>(null);
  const [before, setBefore] = useState("");
  const [retry, setRetry] = useState(0);
  const path = channelPath(member) + "/members/" + encodeURIComponent(member.id) + "/work";
  const revision = (context?.revision ?? 0) + retry;
  const result = useQuery<Page<MemberWorkItem>>(context ? query(path, { before, limit: 12 }) : "", revision);
  const { data, error } = result;
  const rows = data?.items ?? [];
  const loading = (!data && !error) || (error && "revision" in result && result.revision !== revision);
  const more = !loading && !error && data?.next_cursor && data.next_cursor !== before ? data.next_cursor : "";
  const tone = statusTone(action.mood === "question" ? "waiting" : action.mood);
  const statusText = member.status === "left" ? t("已退出") : (action.mood === "working" && action.detail) || action.label;

  useLayoutEffect(() => {
    const target = records.current;
    if (!target) return;
    target.focus({ preventScroll: true });
    const panel = target.closest(".im-context");
    if (panel) panel.scrollTop = 0;
    if (panel && target.getBoundingClientRect().top > panel.getBoundingClientRect().bottom - 60) {
      target.scrollIntoView?.({ block: "start" });
    }
  }, [before, retry]);

  return <div className="member-work-panel">
    <div className="member-work-summary">
      <Avatar id={member.id} size={32} mood={member.status === "left" ? undefined : action.mood} />
      <div className="member-work-summary-meta">
        <span className="work-status" data-tone={member.status === "left" ? "neutral" : tone}>{t("当前 {0}", statusText)}</span>
        {member.role && member.role !== identity.suffix && <WorkRole role={member.role} />}
        {context && <Button type="button" variant="link" className="member-work-runs" onClick={() => context.onRuns(member)}>
          <Icon name="runs" size={14} />{t("按此成员查看运行日志")}
        </Button>}
      </div>
    </div>
    {context && <>
      {context.decisionError ? <p role="alert">{t("待答问题读取失败：{0}", context.decisionError)}</p> :
        !!questions.length && <div role="group" aria-label={t("当前待答问题")} className="work-group work-questions">
          <strong>{t("当前待答问题")}</strong>
          {questions.map(question => <button type="button" key={question.id + ":" + question.version} onClick={() => context.onQuestion(question)}>
            <Icon name="decisions" size={16} />{questionTitle(context, questions, question)}
          </button>)}
        </div>}
      <div className="member-work-records" ref={records} tabIndex={-1} role="region"
        aria-label={before ? t("较早工作记录") : t("最近工作记录")}>
        {loading ? <p role="status">{t("正在读取工作记录…")}</p> : error ?
          <AlertBanner size="sm" variant="danger" announce={false}
            title={<span role="alert">{t("工作记录读取失败：{0}", error)}</span>} /> : !rows.length ?
            <EmptyState compact variant="no-results" title={before ? t("没有更早的记录") : t("暂无工作记录")} /> :
            <WorkRows rows={rows} member={member} context={context} close={onClose} />}
        {(before || more || (error && !loading)) && <div className="member-work-pages">
          <CursorPagination aria-label={t("工作记录分页")}
            first={before ? { label: t("回到最新"), onClick: () => setBefore("") } : undefined}
            next={more ? { label: t("查看更早记录"), onClick: () => setBefore(more) } : undefined} />
          {error && !loading && <Button type="button" variant="secondary"
            onClick={() => setRetry(value => value + 1)}>{t("重试读取工作记录")}</Button>}
        </div>}
      </div>
    </>}
  </div>;
}
