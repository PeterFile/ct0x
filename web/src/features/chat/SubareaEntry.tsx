import { getLocale, useLocale } from "../../i18n";
import { t } from "../../i18n/chat";
import { useCallback, type ReactNode, useMemo, useState, useSyncExternalStore } from "react";
import { streamKey } from "../../api/client";
import type { Decision, Task } from "../../api/types";
import { Avatar } from "../../Avatar";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { DecisionCard, hasDecisionDraft } from "../inbox/Inbox";
import { TaskMark } from "../operations/StatusMark";
import { taskStatusLabel, taskStatusState } from "../operations/task-status";
import { answerDraftKey } from "./answers";
import { plainMessageExcerpt } from "./MessageContent";
import { recipientNames, type RecipientNames } from "./mentions";
import type { SubareaContext } from "./Subareas";

const MAX_VISIBLE_SPEAKERS = 4;

type SubareaSpeaker = {
  id: string;
  kind: "user" | "system" | "member";
  name: string;
};

function speakerKind(id: string): SubareaSpeaker["kind"] {
  return id === "user" ? "user" : id === "platform" ? "system" : "member";
}

function speakerName(id: string, names: RecipientNames) {
  return id === "user" ? t("你") : id === "platform" ? t("平台") : names.get(id)?.recipient || t("成员");
}

function subareaSpeakers(task: Task, names: RecipientNames): SubareaSpeaker[] {
  const seen = new Set<string>();
  const ids: string[] = [];
  for (const id of task.preview?.recent_senders ?? []) {
    if (!id || seen.has(id)) continue;
    seen.add(id);
    ids.push(id);
  }
  if (!ids.length && task.assignee_member_id) ids.push(task.assignee_member_id);
  return ids.map(id => ({ id, kind: speakerKind(id), name: speakerName(id, names) }));
}

function assignment(task: Task, context: SubareaContext) {
  const member = context.members.find(item => item.id === task.assignee_member_id);
  if (!member) return { name: "", state: task.assignee_member_id ? t("负责人不可用") : t("待分派") };
  return { name: member.name || t("未命名成员"), state: member.status === "active" ? "" : t("（不可用）") };
}

export function activityAt(task: Task) {
  return task.preview?.created_at ?? task.created_at;
}

function elapsed(date: Date) {
  const minutes = Math.floor((Date.now() - date.getTime()) / 60000);
  if (minutes < 1) return t("刚刚");
  if (minutes < 60) return t("{0} 分钟前", minutes);
  if (minutes < 1440) return t("{0} 小时前", Math.floor(minutes / 60));
  if (minutes < 10080) return t("{0} 天前", Math.floor(minutes / 1440));
  return date.toLocaleDateString(getLocale());
}

function DraftMark({ questions }: { questions: Decision[] }) {
  const subscribe = useCallback((notify: () => void) => {
    const keys = questions.map(answerDraftKey);
    for (const key of keys) window.addEventListener(key, notify);
    return () => { for (const key of keys) window.removeEventListener(key, notify); };
  }, [questions]);
  const filled = useSyncExternalStore(subscribe, () => questions.some(hasDecisionDraft), () => false);
  return filled ? <span className="subarea-draft">{t("未发送")}</span> : null;
}

function Activity({ task, context, questions, expanded, children, toggle }: {
  task: Task; context: SubareaContext; questions: Decision[]; expanded: boolean; children: ReactNode; toggle: ReactNode;
}) {
  const locale = useLocale();
  const preview = task.preview;
  const sender = preview?.sender_id;
  const excerpt = useMemo(() => preview && plainMessageExcerpt(preview.excerpt), [preview?.excerpt, locale]);
  const names = useMemo(() => recipientNames(context.members), [context.members, locale]);
  const speakers = useMemo(() => subareaSpeakers(task, names), [task, names]);
  const visible = speakers.slice(0, MAX_VISIBLE_SPEAKERS);
  const overflow = Math.max(0, speakers.length - visible.length);
  const speakersLabel = visible.length
    ? t("参与成员：") + visible.map(speaker => speaker.name).join(t("、")) + (overflow ? t("，另 {0} 位", overflow) : "")
    : undefined;
  const at = activityAt(task);
  const matching = expanded && preview && questions.some(item => item.question.text === preview.excerpt);

  return <div className="subarea-row subarea-activity">
    <button type="button" className="subarea-open" aria-current={context.current === task.id || undefined}
      onClick={() => context.onOpen(task.id)}>
      <span className="subarea-name">{children}</span>
      <span className="subarea-meta">
        <span className="subarea-preview">
          {sender && <span className="subarea-sender-avatar" aria-hidden="true">
            <Avatar id={sender} kind={speakerKind(sender)} size={18} />
          </span>}
          <span className="subarea-excerpt">
            {preview && sender ? <><b>{speakerName(sender, names)}</b>{!matching && <>{t("：")}{excerpt || t("附件")}</>}</> : t("暂无消息")}
          </span>
          <time dateTime={at}>{!preview && t("创建于 ")}{elapsed(new Date(at))}</time>
        </span>
        {visible.length > 0 && <span className="subarea-avatar-stack" data-tip-group role="group" aria-label={speakersLabel}>
          {visible.map(speaker => (
            <span key={speaker.id} className="subarea-avatar-stack-item" data-avatar-name={speaker.name} aria-hidden="true">
              <Avatar id={speaker.id} kind={speaker.kind} size={20} />
            </span>
          ))}
          {overflow > 0 && <span className="subarea-avatar-stack-overflow" aria-hidden="true">+{overflow}</span>}
        </span>}
      </span>
    </button>
    {toggle}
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
  const action = count ? t("{0} 项待答", count) : t("已答回执");
  const unread = context.unread.get(streamKey(context.path, task.id))?.unread;
  const { name, state } = assignment(task, context);
  const title = <>
    <strong>{task.title}</strong>
    {!preview && <span className="subarea-owner" data-state-label={!!state || undefined}>
      {name && <span>{name}</span>}{state}
    </span>}
    <span data-state={taskStatusState(task)}><TaskMark task={task} /> {taskStatusLabel(task)}</span>
    {context.readOnly && <span className="subarea-readonly">{t("只读")}</span>}
    {!!unread && <span className="subarea-unread" aria-label={t("{0} 条未读", unread)}>{t("未读")} {unread}</span>}
  </>;
  const toggle = (count > 0 || receipts.length > 0) && <button type="button" aria-label={task.title + t("，") + action}
    className="subarea-questions" data-pending={count > 0} aria-expanded={expanded}
    aria-description={waiting ? t("其中 {0} 项待确认", waiting) : undefined}
    onClick={() => setExpanded(!expanded)}>
    {!expanded && editable.length > 0 && <DraftMark questions={editable} />}
    {action}<Icon name="down" size={14} />
  </button>;
  return <div className="subarea-entry">
    {preview ? <Activity task={task} context={context} questions={questions} expanded={expanded} toggle={toggle}>
      {title}
    </Activity> : <div className="subarea-row">
      <button type="button" className="subarea-open" aria-current={context.current === task.id || undefined}
        onClick={() => context.onOpen(task.id)}>{title}</button>
      {context.onDetails && <Button type="button" variant="icon" className="subarea-details"
        aria-label={t("查看任务详情")} aria-description={task.title} onClick={() => context.onDetails?.(task.id)}>
        <Icon name="panelRight" size={16} />
      </Button>}
      {toggle}
    </div>}
    {expanded && count > 1 && waiting > 0 && <p className="subarea-waiting">{t("其中 {0} 项答复待确认", waiting)}</p>}
    {expanded && [...questions, ...receipts].map(item =>
      <DecisionCard key={item.id + ":" + item.version} decision={item} members={context.members} onAnswer={context.onAnswer}
        place={preview ? "popover" : "summary"} inline />)}
  </div>;
}
