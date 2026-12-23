import { useCallback, useLayoutEffect, type ReactNode, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { streamKey } from "../../api/client";
import type { Decision, Task } from "../../api/types";
import { Avatar } from "../../Avatar";
import { Icon } from "../../Icon";
import { formatDateTime } from "../../ui/format";
import { DecisionCard, hasDecisionDraft } from "../inbox/Inbox";
import { TaskMark } from "../operations/StatusMark";
import { taskStatusLabel, taskStatusState } from "../operations/task-status";
import { answerDraftKey } from "./answers";
import { plainMessageExcerpt } from "./MessageContent";
import { recipientNames } from "./mentions";
import type { SubareaContext } from "./Subareas";

function assignment(task: Task, context: SubareaContext) {
  const member = context.members.find(item => item.id === task.assignee_member_id);
  if (!member) return { name: "", state: task.assignee_member_id ? "负责人不可用" : "待分派" };
  return { name: member.name || "未命名成员", state: member.status === "active" ? "" : "（不可用）" };
}

export function owner(task: Task, context: SubareaContext) {
  const { name, state } = assignment(task, context);
  return name + state;
}

export function activityAt(task: Task) {
  return task.preview?.created_at ?? task.created_at;
}

function elapsed(date: Date) {
  const minutes = Math.floor((Date.now() - date.getTime()) / 60000);
  if (minutes < 1) return "刚刚";
  if (minutes < 60) return minutes + " 分钟前";
  if (minutes < 1440) return Math.floor(minutes / 60) + " 小时前";
  if (minutes < 10080) return Math.floor(minutes / 1440) + " 天前";
  return date.toLocaleDateString("zh-CN");
}

function DraftMark({ questions }: { questions: Decision[] }) {
  const subscribe = useCallback((notify: () => void) => {
    const keys = questions.map(answerDraftKey);
    for (const key of keys) window.addEventListener(key, notify);
    return () => { for (const key of keys) window.removeEventListener(key, notify); };
  }, [questions]);
  const filled = useSyncExternalStore(subscribe, () => questions.some(hasDecisionDraft), () => false);
  return filled ? <span className="subarea-draft">未提交</span> : null;
}

function Activity({ task, context, questions, expanded, children, toggle }: {
  task: Task; context: SubareaContext; questions: Decision[]; expanded: boolean; children: ReactNode; toggle: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const summary = useRef<HTMLButtonElement>(null);
  const [clipped, setClipped] = useState({ title: true, message: true });
  const preview = task.preview;
  const sender = preview?.sender_id;
  const excerpt = useMemo(() => preview && plainMessageExcerpt(preview.excerpt), [preview?.excerpt]);
  const names = useMemo(() => recipientNames(context.members), [context.members]);
  const name = (id: string) => id === "user" ? "你" : id === "platform" ? "平台" : names.get(id)?.recipient || "成员";
  const kind = (id: string) => id === "user" ? "user" : id === "platform" ? "system" : "member";
  const senders = [...new Set(preview?.recent_senders)];
  const at = activityAt(task);
  const time = (preview ? "最近消息 " : "创建于 ") + formatDateTime(at);
  const matching = expanded && preview && questions.some(item => item.question.text === preview.excerpt);
  const more = Math.max(0, senders.length - 4);
  const people = senders.length ? "最近发言人 " + senders.slice(0, 4).map(name).join("、") + (more ? "，另 " + more + " 位" : "") :
    "负责人 " + owner(task, context);
  const subject = senders.length ? "最近发言人" : "负责人";
  const label = matching ? "最近消息" : subject;
  const description = [people, time].join(" · ");
  useLayoutEffect(() => {
    if (!open || !summary.current) return;
    const title = summary.current.querySelector<HTMLElement>(".subarea-name strong");
    const message = summary.current.querySelector<HTMLElement>(".subarea-meta > span");
    const isClipped = (node: HTMLElement | null) => !node?.clientWidth || node.scrollWidth > node.clientWidth;
    const measure = () => setClipped({ title: isClipped(title), message: isClipped(message) });
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    if (title) observer.observe(title);
    if (message) observer.observe(message);
    return () => observer.disconnect();
  }, [open, task.title, excerpt, sender, names, matching]);

  return <div className="subarea-row subarea-activity" onKeyDown={event => {
    if (!open || event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.preventDefault();
    event.stopPropagation();
    setOpen(false);
    button.current?.focus();
  }}>
    <button type="button" className="subarea-open" ref={summary} aria-current={context.current === task.id || undefined}
      onClick={() => context.onOpen(task.id)} data-tip={task.title}>
      <span className="subarea-name">{children}</span>
      <span className="subarea-meta">
        {sender && <Avatar id={sender} kind={kind(sender)} size={16} />}
        <span>{preview && sender ? <><b>{name(sender)}</b>{!matching && <>：{excerpt || "附件"}</>}</> : "暂无消息"}</span>
        <time dateTime={at}>{!preview && "创建于 "}{elapsed(new Date(at))}</time>
      </span>
    </button>
    {toggle}
    <button type="button" className="button-link subarea-people" ref={button}
      aria-expanded={open} aria-label={task.title + "，" + (matching ? senders.length ? "最近消息与发言人" : "最近消息与负责人" : subject)}
      aria-description={description}
      data-tip={open ? undefined : description}
      onClick={() => setOpen(!open)}>{label}<Icon name="down" size={12} /></button>
    {open && <div className="subarea-activity-detail">
      {clipped.title && <strong>{task.title}</strong>}
      <span>{time}</span>
      {preview && (matching || !sender || clipped.message) && <p>{sender && <b>{name(sender)}：</b>}{excerpt || "附件"}</p>}
      <span>负责人　{owner(task, context)}</span>
      {senders.length > 0 && <div className="subarea-people-list" role="group" aria-label="最近发言人">
        <span>按最近 6 条发言</span>
        {senders.map((id, index) => <span key={id}>
          {index === 4 && <small>另 {more} 位</small>}
          <Avatar id={id} kind={kind(id)} size={20} />{name(id)}
        </span>)}
      </div>}
    </div>}
  </div>;
}

export function SubareaEntry({ task, context, preview }: { task: Task; context: SubareaContext; preview?: boolean }) {
  const [expanded, setExpanded] = useState(false);
  const questions = useMemo(() => context.readOnly ? [] : context.questions.filter(item => item.subarea_id === task.id),
    [context.questions, context.readOnly, task.id]);
  const receipts = context.receipts.filter(item => item.subarea_id === task.id);
  const count = questions.length;
  const editable = useMemo(() => questions.filter(item => !context.waiting?.has(item.id)), [questions, context.waiting]);
  const waiting = count - editable.length;
  const action = count ? count + " 项待答" : "已答回执";
  const unread = context.unread.get(streamKey(context.path, task.id))?.unread;
  const { name, state } = assignment(task, context);
  const title = <>
    <strong>{task.title}</strong>
    {!preview && <span className="subarea-owner" data-state-label={!!state || undefined}>
      {name && <span>{name}</span>}{state}
    </span>}
    <span data-state={taskStatusState(task)}><TaskMark task={task} /> {taskStatusLabel(task)}</span>
    {context.readOnly && <span className="subarea-readonly">只读</span>}
    {!!unread && <span className="subarea-unread" aria-label={unread + " 条未读"}>未读 {unread}</span>}
  </>;
  const toggle = (count > 0 || receipts.length > 0) && <button type="button" aria-label={task.title + "，" + action}
    className="subarea-questions" data-pending={count > 0} aria-expanded={expanded}
    aria-description={waiting ? `其中 ${waiting} 项待确认` : undefined}
    onClick={() => setExpanded(!expanded)}>
    {!expanded && editable.length > 0 && <DraftMark questions={editable} />}
    {action}<Icon name="down" size={14} />
  </button>;
  return <div className="subarea-entry">
    {preview ? <Activity task={task} context={context} questions={questions} expanded={expanded} toggle={toggle}>
      {title}
    </Activity> : <div className="subarea-row">
      <button type="button" className="subarea-open" aria-current={context.current === task.id || undefined}
        onClick={() => context.onOpen(task.id)} data-tip={task.title + " · " + (name ? "负责人 " + name : "") + state}>{title}</button>
      {context.onDetails && <button type="button" className="subarea-details"
        aria-label="查看任务详情" aria-description={task.title} data-tip={task.title + " · 查看任务详情"} onClick={() => context.onDetails?.(task.id)}>
        <Icon name="panelRight" size={16} />
      </button>}
      {toggle}
    </div>}
    {expanded && count > 1 && waiting > 0 && <p className="subarea-waiting">其中 {waiting} 项答复待确认</p>}
    {expanded && [...questions, ...receipts].map(item =>
      <DecisionCard key={item.id + ":" + item.version} decision={item} members={context.members} onAnswer={context.onAnswer}
        place={preview ? "popover" : "summary"} inline />)}
  </div>;
}
