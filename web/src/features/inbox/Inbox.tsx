import { lazy, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { ApiError, api, channelPath, errorText, getAnswerPath, pendingWrites, projectPath, readLocal, request, writeLocal, type ApiRequest, type Write } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { AnswerInput, Decision, InboxChannel, Member, Project, ReviewInput, Scope } from "../../api/types";
import { answerDraftKey, clearSentAnswer } from "../chat/answers";
import { Data, query, TechnicalFacts, usePage, useWrite } from "../operations/shared";
import { projectMarks, type ProjectMark } from "../workspace/ProjectTree";
import { groupInbox, inlineDecisionKind, type InboxRow, type InboxSummary, type InboxTab } from "./inboxData";
import { InboxMessages } from "./InboxMessages";
import { PermissionFacts, permissionLabel } from "./PermissionFacts";
import { QuestionCard, restoreQuestionDraft, type QuestionDraft } from "./QuestionCard";
import "./inbox.css";

const labels: Record<Decision["kind"], string> = { decision: "业务决定", authorization: "授权", unblock: "解除阻塞", clarification: "澄清", handover: "任务交接" };
const effects: Record<string, string> = {
  authorize: "授权本次", authorize_permanent: "持续授权", dismiss: "继续讨论", cancel: "取消任务", handover: "任务交接",
  continue_work: "继续工作", rebind_dependency: "改绑依赖", review_submission: "验收提交",
};
const reviewLabels = { accepted: "接纳提交", rejected: "拒收", repair: "拒收并发起修复" };
const initial = { text: "", option: "", member: "", permanent: false, question: undefined as QuestionDraft | undefined };
function readDraft(key: string, decision: Decision) {
  const draft = readLocal(key, initial);
  return inlineDecisionKind(decision) === "question" ? { ...initial, question: restoreQuestionDraft(decision.question, draft?.question) } : draft;
}

export function useDecisionExpiry(deadline: number) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!Number.isFinite(deadline) || deadline <= now) return;
    const timer = setTimeout(() => setNow(Date.now()), Math.min(deadline - Date.now(), 2147483647));
    return () => clearTimeout(timer);
  }, [deadline, now]);
  return !(deadline > now);
}

const WorktreeReviewDialog = lazy(() => import("../operations/WorktreeReviewDialog"));
const receiptTime = new Intl.DateTimeFormat("zh-CN", { dateStyle: "short", timeStyle: "medium" });

export function pendingDecisionAnswer(decision: Decision, writes: Write[]) {
  const path = getAnswerPath(decision.id);
  return writes.find(write => write.method === "POST" && write.path === path &&
    (write.body as AnswerInput | undefined)?.version === decision.version);
}

function reviewLabel(review: NonNullable<Decision["answer_review"]>) {
  return reviewLabels[review.repair ? "repair" : review.outcome];
}

function receiptSummary(decision: Decision) {
  const review = decision.answer_review;
  const option = decision.question.options?.[decision.answer_option_index ?? -1];
  const outcome = review ? reviewLabel(review) : option?.label;
  const note = decision.answers?.length ? decision.question.text : review?.reason || decision.answer_text;
  const stages = { saved: "答复已保存", received: "答复已接收", resumed: "工作已恢复" };
  return [stages[decision.answer_progress ?? "saved"], outcome, note === outcome ? undefined : note].filter(Boolean).join(" · ");
}

type Props = {
  decision: Decision;
  members?: Member[];
  inline?: boolean;
  focused?: boolean;
  onOrigin?: () => void;
  onOriginal?: () => void;
  onAnswer: (receipt?: Decision, issue?: string) => void;
  request?: ApiRequest;
};

export function DecisionCard({ decision, members, inline, focused, onOrigin, onOriginal, onAnswer, request: send = request }: Props) {
  const localKey = answerDraftKey(decision);
  const [draft, setDraft] = useState(() => readDraft(localKey, decision));
  const card = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const synchronize = (event: Event) => {
      if (event.target !== card.current) setDraft(readDraft(localKey, decision));
    };
    window.addEventListener(localKey, synchronize);
    return () => window.removeEventListener(localKey, synchronize);
  }, [localKey, decision]);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [choosing, setChoosing] = useState(false);
  const [saved, setSaved] = useState<Decision>();
  const [invalid, setInvalid] = useState(false);
  const [reviewingWorktree, setReviewingWorktree] = useState(false);
  useEffect(() => {
    if (focused) card.current?.focus();
  }, [focused]);
  const cardKind = inlineDecisionKind(decision);
  const authorization = cardKind === "authorization";
  const deadline = cardKind && decision.status === "open" && decision.expires_at ? Date.parse(decision.expires_at) : Infinity;
  const expired = useDecisionExpiry(deadline);
  const choices = useCatalog<Member>(choosing && !members && decision.channel_id ? `${channelPath(decision)}/members` : "", decision.version);
  const available = (members ?? choices.data)?.filter(member => member.status === "active");
  const path = getAnswerPath(decision.id);
  const pending = pendingDecisionAnswer(decision, pendingWrites());
  const pendingAnswer = pending?.body as AnswerInput | undefined;
  const receipt = decision.status === "open" && saved?.id === decision.id && saved.version === decision.version ? saved : decision;
  const question = decision.question;
  const handover = decision.kind === "handover";
  const review = question.action === "review_submission";
  const experienceConfirmation = question.action === "confirm_experience";
  const experience = experienceConfirmation ? question.experience?.candidate : undefined;
  const unavailable = new Set(decision.unavailable_option_indices);
  const optionIndex = draft.option === "" ? -1 : Number(draft.option);
  const selectedOption = unavailable.has(optionIndex) ? undefined : question.options?.[optionIndex];
  const chosenMember = handover ? draft.member || selectedOption?.member_id : undefined;
  const text = draft.text.trim();
  const canAnswer = authorization || experienceConfirmation ? !!selectedOption : !!(text || selectedOption || chosenMember);
  const answered = receipt.status === "answered";
  const authorId = decision.author_member_id;
  const kind = authorId === "user" ? "user" : !authorId || authorId === "platform" ? "system" : "member";
  const author = kind === "system" ? "平台" : kind === "user" ? "你" :
    members?.find(member => member.id === authorId)?.name || decision.author_name || "频道成员";
  const origin = [receipt.project_name ?? decision.project_name, receipt.channel_name ?? decision.channel_name].filter(Boolean).join(" / ");

  function update(next: typeof draft) {
    setDraft(next);
    writeLocal(localKey, next);
    card.current?.dispatchEvent(new Event(localKey, { bubbles: true }));
  }

  async function answer(outcome?: ReviewInput["outcome"], repair = false, permissionIndex?: number) {
    if (busy || receipt.status !== "open") return;
    const body: AnswerInput = pendingAnswer ?? { version: decision.version };
    if (!pending) {
      if (permissionIndex !== undefined) {
        if (!authorization || unavailable.has(permissionIndex) || !question.options?.[permissionIndex]) return;
        body.option_index = permissionIndex;
        if (text) body.text = text;
      } else if (review) {
        if (!outcome || !question.submission_id) return;
        body.review = { submission_id: question.submission_id, outcome, reason: text || undefined, repair };
      } else {
        if (!canAnswer) return;
        if (text && !experienceConfirmation) body.text = text;
        if (selectedOption) body.option_index = optionIndex;
        if (chosenMember) {
          body.member_id = chosenMember;
          body.permanent = draft.permanent;
        }
      }
    }
    await sendAnswer(body);
  }

  async function sendAnswer(body: AnswerInput) {
    if (busy || receipt.status !== "open" || invalid || !(deadline > Date.now())) return;
    if (decision.kind === "authorization" || question.action === "authorize_work") {
      const index = body.option_index;
      if (!authorization || index === undefined || !Number.isInteger(index) || unavailable.has(index) ||
          !question.options?.[index] || body.answers?.length || body.chat_source) {
        setFailure("授权需要明确选择当前可用的选项，请核对原申请。");
        return;
      }
    }
    setBusy(true);
    setFailure("");
    try {
      const result = await send<Decision>(path, { method: "POST", key: pending?.key, body });
      if (result.status !== "answered") {
        setFailure("服务尚未确认作答。");
        return;
      }
      if (body.chat_source) clearSentAnswer(path, body);
      localStorage.removeItem(localKey);
      setSaved(result);
      onAnswer(result);
    } catch (error) {
      setFailure(errorText(error));
      if (error instanceof ApiError && [403, 404, 409, 412].includes(error.status)) {
        if (cardKind === "question") setInvalid(true);
        onAnswer(undefined, "本次答复未生效，请核对最新事项和已答回执。" + errorText(error));
      }
    } finally { setBusy(false); }
  }

  const source = (origin || onOrigin) && <header className="decision-origin">
    {origin && <span><Icon name={decision.channel_id ? "hash" : "folder"} size={17} />{origin}</span>}
    {onOriginal && <button type="button" onClick={onOriginal}>查看原消息</button>}
    {onOrigin && <button type="button" onClick={onOrigin}>{decision.status === "answered" && decision.answer_message_id ? "查看原频道答复" : "打开来源频道"}</button>}
  </header>;
  const Card = inline ? "section" : "article";
  if (cardKind === "question" && !answered) return <Card className="decision-card question-card" ref={card} tabIndex={-1}>
    {!inline && source}
    {!inline && <div className="decision-author">
      <Avatar id={authorId || decision.id} kind={kind} size={24} />
      <MemberName id={authorId} distinguish>{author}</MemberName>
    </div>}
    <QuestionCard decision={receipt} inline={inline} draft={draft.question} update={question => update({ ...draft, question })}
      busy={busy} pending={pendingAnswer} invalid={invalid} expired={expired} submit={body => void sendAnswer(body)} />
    {failure && <p role="alert">{failure}</p>}
  </Card>;

  const details = authorization && !answered && <PermissionFacts decision={decision} members={members}
    selected={pendingAnswer?.option_index ?? (inline ? undefined : optionIndex)} />;
  const expiration = expired && !answered && <p role="status">申请已过期，请重新发起。</p>;
  const approvalCount = inline ? question.options?.filter((item, index) => item.effect !== "dismiss" && !unavailable.has(index)).length : 0;
  const taskWrite = !!question.requested_task?.workspace_write || question.policy_operation === "workspace_write";
  if (inline && authorization) return <section className="permission-request" role="group" aria-label="权限申请" ref={card}>
    {answered ? <p role="status">{receiptSummary(receipt)}</p> : <>
      <strong>权限申请</strong>
      {!approvalCount && <p>{question.text}</p>}
      {details}
      {text && <p>附言 · {text}</p>}
      {expiration}
      {!expired && receipt.status === "open" && (busy ? <p role="status">正在提交答复…</p> :
        pending ? <div className="decision-retry">
          <p>上次答复「{question.options?.[pendingAnswer?.option_index ?? -1]?.label}」尚未确认，重试会原样发送。</p>
          <button type="button" onClick={() => void answer()}>重试原答复</button>
        </div> :
        <div className="button-row">
          {question.options?.map((option, index) => unavailable.has(index) ? null :
            <button key={index} type="button" className={option.effect === "dismiss" ? undefined : "primary"}
              onClick={() => void answer(undefined, false, index)}>
              {permissionLabel(option, members, { single: approvalCount === 1, write: taskWrite })}
            </button>)}
        </div>)}
      {failure && <p role="alert">{failure}</p>}
    </>}
  </section>;

  const body = (
    <div className="decision-body">
      <div className="decision-author">
        <Avatar id={authorId || decision.id} kind={kind} size={36} />
        <MemberName id={kind === "member" ? authorId : undefined} distinguish>{author}</MemberName>
        <span>{labels[decision.kind]}</span>
        {decision.created_at && <time dateTime={decision.created_at}>{receiptTime.format(new Date(decision.created_at))}</time>}
      </div>
      {receipt.answers?.length ? <p className="question-answers">{receipt.answer_text}</p> : <h3>{question.text}</h3>}
      {experience && <dl>
        <dt>问题</dt><dd>{experience.problem}</dd>
        <dt>结论</dt><dd>{experience.decision}</dd>
        <dt>组件</dt><dd>{experience.component}</dd>
        {experience.applicable_version && <><dt>适用版本</dt><dd>{experience.applicable_version}</dd></>}
        {experience.conditions && <><dt>适用条件</dt><dd>{experience.conditions}</dd></>}
      </dl>}
      {review && !answered && <p className="decision-facts">接纳后将结束此任务。拒收时可选择发起修复。</p>}
      {details}
      {question.facts && <p className="decision-facts">{question.facts}</p>}
      {!authorization && question.requested_task && <dl>
        <dt>申请任务</dt><dd>{question.requested_task.title}</dd>
        {question.requested_task.description && <><dt>工作范围</dt><dd>{question.requested_task.description}</dd></>}
        {question.requested_task.acceptance && <><dt>补充要求</dt><dd>{question.requested_task.acceptance}</dd></>}
        {question.requested_task.workspace_write && <><dt>目录写入</dt><dd>申请目录写入</dd></>}
      </dl>}
      {!answered && !experienceConfirmation && <div className="decision-metadata">
        <span>事项版本 {decision.version}</span>
        {question.policy_revision !== undefined && <span>策略版本 {question.policy_revision}</span>}
        {decision.task_revision !== undefined && <span>任务版本 {decision.task_revision}</span>}
        <TechnicalFacts rows={[
          ["事项 ID", decision.id], ["项目 ID", decision.project_id], ["频道 ID", decision.channel_id],
          ["任务 ID", decision.task_id],
          ["目标成果版本", question.pin?.version_id], ["提交版本", question.submission_id],
        ]} />
      </div>}
      {review && decision.worktree && <>
        <button type="button" onClick={() => setReviewingWorktree(true)}>查看工作树变更</button>
        {reviewingWorktree && <Suspense fallback={<p role="status">正在打开差异…</p>}>
          <InboxWorktreeReview decision={decision} worktree={decision.worktree} request={send}
            onWrite={onAnswer} onClose={() => setReviewingWorktree(false)} />
        </Suspense>}
      </>}
      {expiration}
      {receipt.status === "open" && !expired && <form className="ws-form decision-form" onSubmit={event => { event.preventDefault(); void answer(); }}>
        {!review && !!question.options?.length && <fieldset><legend>选项</legend>
          {question.options.map((option, index) => unavailable.has(index) ? null : <label key={index} className="decision-option">
            <input type="radio" disabled={busy || !!pending} name="option" checked={optionIndex === index} onChange={() => update({ ...draft, option: String(index), member: "" })} />
            <span>{authorization ? permissionLabel(option, members) : option.label}{question.recommended === index && <strong>（建议）</strong>}
              {option.effect && !authorization && !experienceConfirmation && question.action !== "handover_task" &&
                <small>{effects[option.effect] ?? option.effect}</small>}</span>
          </label>)}
          {selectedOption && !pending && <button type="button" onClick={() => update({ ...draft, option: "" })}>取消选择</button>}
        </fieldset>}
        {handover && <div className="decision-handover">
          {!available && !choosing && decision.channel_id && <button type="button" onClick={() => setChoosing(true)}>从原频道选择成员</button>}
          {choosing && !available && !choices.error && <p role="status">正在读取频道成员…</p>}
          {choices.error && <p role="alert">{choices.error}</p>}
          {available && <label>改派给<select disabled={busy || !!pending} value={draft.member} onChange={event => update({ ...draft, member: event.target.value, option: "" })}><option value="">选择成员</option>{available.map(member => <option key={member.id} value={member.id}>{member.name || "未命名成员"}</option>)}</select></label>}
          {chosenMember && <label><input type="checkbox" disabled={busy || !!pending} checked={draft.permanent} onChange={event => update({ ...draft, permanent: event.target.checked })} /> 转为固定成员</label>}
        </div>}
        {!experienceConfirmation && <label>{review ? "验收意见" : "答复"}
          <textarea readOnly={busy || !!pending} value={pendingAnswer?.review?.reason ?? pendingAnswer?.text ?? draft.text}
            onChange={event => update({ ...draft, text: event.target.value })} rows={2} />
        </label>}
        {busy ? <p role="status">正在提交答复…</p> : pending ? <div className="decision-retry">
          <p>上次答复{pendingAnswer?.review && `「${reviewLabel(pendingAnswer.review)}」`}尚未确认，重试会原样发送。</p>
          <button className="primary">重试原答复</button>
        </div> : review ?
          <div className="button-row">
            <button className="decision-accept" type="button" disabled={!question.submission_id} onClick={() => void answer("accepted")}>{reviewLabels.accepted}</button>
            <button className="decision-reject" type="button" disabled={!question.submission_id} onClick={() => void answer("rejected")}>{reviewLabels.rejected}</button>
            <button type="button" disabled={!question.submission_id} onClick={() => void answer("rejected", true)}>{reviewLabels.repair}</button>
          </div> : <button disabled={!canAnswer}>提交答复</button>}
      </form>}
      {receipt.status === "withdrawn" && <p className="muted">事项已撤回</p>}
      {failure && <p role="alert">{failure}</p>}
    </div>
  );
  return <Card className="decision-card" ref={card} tabIndex={-1}>
    {!inline && source}
    {answered ? <details className="decision-receipt">
      <summary>
        <Icon name="check" size={18} />
        <span role="status">{receiptSummary(receipt)}</span>
        <Icon name="down" size={16} />
        {receipt.answered_at && <time dateTime={receipt.answered_at}>答复于 {receiptTime.format(new Date(receipt.answered_at))}</time>}
      </summary>
      {body}
    </details> : body}
  </Card>;
}

export function ChannelReceipts({ scope, revision, members, onOrigin, onAnswer }: {
  scope: Scope; revision: number; members?: Member[]; onOrigin: (decision: Decision) => void; onAnswer: Props["onAnswer"];
}) {
  const [open, setOpen] = useState(false);
  const receipts = usePage<Decision>({ members: [], request, revision }, open ? query(`${api}/me/pending-decisions`, {
    project_id: scope.project_id, channel_id: scope.channel_id, status: "answered",
  }) : "");
  return <details className="channel-receipts" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>本频道已答回执</summary>
    {open && <Data data={receipts.data} error={receipts.error}>
      {!receipts.data?.items.length && <p className="muted">暂无已答回执</p>}
      {receipts.data?.items.map(item => <DecisionCard key={item.id} decision={item} members={members}
        onOrigin={() => onOrigin(item)} onAnswer={onAnswer} />)}
      {receipts.controls}
    </Data>}
  </details>;
}

function InboxWorktreeReview({ decision, worktree, request, onWrite, onClose }: {
  decision: Decision; worktree: NonNullable<Decision["worktree"]>; request: ApiRequest; onWrite: () => void; onClose: () => void;
}) {
  const write = useWrite(request, onWrite);
  const endpoint = projectPath(decision.project_id) + "/attempts/" + encodeURIComponent(worktree.attempt_id);
  return <WorktreeReviewDialog endpoint={endpoint} running={false} expectedRevision={worktree.revision}
    context={{ request, revision: decision.version, members: [] }} write={write} onClose={onClose} />;
}

const tabs = { unread: "未读消息", mentions: "提及", pending: "待我处理", answered: "已答回执" };
const empty = { unread: "暂无未读消息", mentions: "暂无未读提及", pending: "暂无待决事项", answered: "暂无已答回执" };

type InboxProps = {
  items?: Decision[];
  count: number;
  waiting: ReadonlySet<string>;
  error?: string;
  revision: number;
  receiptRevision?: number;
  messageRevision: number;
  summary: InboxSummary;
  projects?: Project[];
  loading: boolean;
  messageError?: string;
  focused?: string;
  onOrigin: (decision: Decision) => void;
  onJump: (scope: Scope, message: string) => void;
  onAnswer: Props["onAnswer"];
  feedback?: ReactNode;
  onRead: () => void;
  onClose: () => void;
};

function InboxDecisions({ row, revision, target, onAnswer, onJump, onOrigin }: Pick<InboxProps, "revision" | "onAnswer" | "onJump" | "onOrigin"> & {
  row: InboxRow; target?: string;
}) {
  const needsMembers = row.decisions.some(item => item.status === "open" && item.kind === "authorization" && item.question.requested_task);
  const members = useCatalog<Member>(needsMembers && row.origin.channel_id ? `${channelPath(row.origin)}/members` : "", revision);
  return row.decisions.map(decision => <DecisionCard key={`${decision.id}:${decision.version}`} decision={decision}
    members={decision.kind === "authorization" ? members.data : undefined} focused={target === decision.id} onAnswer={onAnswer}
    onOriginal={decision.channel_id ? () => onJump(decision, decision.source_message_id) : undefined}
    onOrigin={decision.channel_id ? () => onOrigin(decision) : undefined} />);
}

export function InboxTrigger({ count, summary, open, onOpen }: {
  count: number; summary: InboxSummary; open: boolean; onOpen: () => void;
}) {
  const label = `未读消息 ${summary.unread} 条，待我处理 ${count} 项`;
  return <button type="button" className="notification-button inbox-trigger" aria-label="收件箱" title={label}
    aria-description={label} data-route="inbox" aria-haspopup="dialog" aria-expanded={open}
    onMouseDown={event => event.preventDefault()} onClick={onOpen}>
    <Icon name="inbox" size={18} />收件箱
    {summary.unread > 0 && <span className="inbox-unread" role="status" aria-live="off" aria-label={`未读消息：${summary.unread}`}>{summary.unread}</span>}
    {count > 0 && <span className="notification-count" role="status" aria-live="off" aria-label={`待我处理：${count}`}>{count}</span>}
  </button>;
}

function ChannelRow({ row, expanded, mark, onMark, children }: {
  row: InboxRow; expanded: boolean; mark?: ProjectMark;
  onMark?: () => void; children: ReactNode;
}) {
  const [open, setOpen] = useState(expanded);
  const container = useRef<HTMLDivElement>(null);
  const reveal = useRef(false);
  useLayoutEffect(() => {
    const node = container.current;
    if (!open || !reveal.current || !node || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => {
      if (!node.querySelector("article, [role=alert]")) return;
      observer.disconnect();
      node.scrollIntoView({ block: "nearest" });
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, [open]);
  const { project_name: project, channel_name: name } = row.origin;
  const label = [project, name].filter(Boolean).join(" / ");
  return <div className="inbox-channel" ref={container}>
    <div className="inbox-row">
      <button type="button" className="inbox-expand" aria-label={label} title={label} aria-expanded={open}
        aria-description={row.count ? `${row.count} 项` : "写入待确认"} onClick={() => { reveal.current = !open; setOpen(!open); }}>
        <span className="inbox-avatar" style={{ backgroundColor: mark?.color }}>{mark?.text ?? project?.slice(0, 2)}</span>
        <span className="inbox-headings">
          <span><Icon name={name ? "hash" : "folder"} size={16} /><strong>{name ?? project}</strong>
            {row.count ? <span className="notification-count">{row.count}</span> : <small>待确认</small>}
          </span>
          <small>{project}</small>
        </span>
        <Icon name="down" size={18} />
      </button>
      {onMark && <button type="button" className="icon-button inbox-mark" title="标为已读" aria-label={`标为已读 ${label}`} onClick={onMark}>
        <Icon name="check" size={18} />
      </button>}
    </div>
    {open && <div className="inbox-detail">{children}</div>}
  </div>;
}

export function Inbox({ items, count, waiting, error, revision, receiptRevision = revision, messageRevision, summary, projects, loading, messageError,
  focused, onOrigin, onJump, onAnswer, onRead, onClose, feedback }: InboxProps) {
  const [target, setTarget] = useState(focused);
  const [tab, setTab] = useState<InboxTab>(() => focused || items?.length || !summary.unread ? "pending" : "unread");
  const dialog = useRef<HTMLDialogElement>(null);
  const receipts = usePage<Decision>({ members: [], request, revision: receiptRevision }, tab === "answered" ? `${api}/me/pending-decisions?status=answered` : "");
  const decisions = tab === "answered" ? receipts.data?.items : items;
  const messages = tab === "unread" || tab === "mentions";
  const failure = messages ? messageError : tab === "answered" ? receipts.error : error;
  const sections = groupInbox(tab, summary, decisions ?? [], waiting);
  const marks = useMemo(() => projectMarks(projects ?? []), [projects]);
  const write = useWrite(request, onRead);
  const totals = { unread: summary.unread, mentions: summary.mentions, pending: count, answered: 0 };

  useLayoutEffect(() => {
    const node = dialog.current!;
    const prior = document.activeElement instanceof HTMLElement && document.activeElement !== document.body
      ? document.activeElement : document.querySelector<HTMLElement>('[data-route="inbox"]');
    node.showModal();
    node.querySelector<HTMLElement>('[aria-pressed="true"]')?.focus();
    return () => {
      node.close();
      if (prior?.isConnected) prior.focus({ preventScroll: true });
    };
  }, []);

  function markRead(channels: InboxChannel[]) {
    const body = { channels: channels.map(({ project_id, channel_id, through_message_id }) => ({ project_id, channel_id, through_message_id })) };
    void write.send(`${api}/me/inbox/read`, "POST", body, "已标为已读", error => {
      if (error instanceof ApiError && [403, 404, 409].includes(error.status)) onRead();
    });
  }

  return <dialog ref={dialog} className="inbox-popover" aria-label="收件箱"
    onCancel={event => { event.preventDefault(); onClose(); }}
    onClick={event => { if (event.target === event.currentTarget) onClose(); }}>
    <div className="inbox-panel">
      <header>
        <h1><Icon name="inbox" />收件箱</h1>
        {tab === "unread" && summary.unread > 0 && !failure && <button type="button" className="inbox-all" disabled={write.busy}
          onClick={() => markRead(summary.channels)}><Icon name="check" size={16} />全部已读</button>}
        <button type="button" className="icon-button" aria-label="关闭收件箱" title="关闭收件箱" onClick={onClose}><Icon name="close" size={18} /></button>
      </header>
      <div className="inbox-tabs" role="group" aria-label="收件箱分类">
        {(Object.keys(tabs) as InboxTab[]).map(value => <button type="button" key={value} aria-label={tabs[value]}
          aria-pressed={tab === value} onClick={() => setTab(value)}>
          {tabs[value]}{totals[value] > 0 && <span aria-hidden="true">{totals[value]}</span>}
        </button>)}
      </div>
      {feedback}
      <div className="inbox-scroll" key={tab} role="region" aria-label={tabs[tab]}>
        {messages && write.feedback}
        <Data data={messages ? !loading || undefined : decisions} error={failure}>
          {!failure && sections.size === 0 && <div className="inbox-empty"><Icon name="inbox" size={40} /><p>{empty[tab]}</p></div>}
          {!failure && Array.from(sections, ([project, section]) => <section key={project} className="inbox-project" aria-label={section.name}>
            <h2>{section.name}<span>{section.count}</span></h2>
            {Array.from(section.rows, ([path, row]) => {
              const channel = summary.byPath.get(path);
              const selected = row.decisions.some(item => item.id === target);
              return <ChannelRow key={path} row={row} mark={marks.get(project)}
                expanded={selected || (!messages && (decisions?.length ?? 0) <= 2) || (sections.size === 1 && section.rows.size === 1)}
                onMark={tab === "unread" && channel && !write.busy ? () => markRead([channel]) : undefined}>
                {messages ? <InboxMessages scope={row.origin} mentions={tab === "mentions"} revision={messageRevision} onJump={onJump}
                  decisions={items} onDecision={id => { setTarget(id); setTab("pending"); }} /> :
                  <InboxDecisions row={row} revision={revision} target={target} onAnswer={onAnswer} onJump={onJump} onOrigin={onOrigin} />}
              </ChannelRow>;
            })}
          </section>)}
          {tab === "answered" && receipts.controls}
        </Data>
      </div>
    </div>
  </dialog>;
}

const reminderKey = "aw:v1:decision-reminders";

export function useDecisionReminders(items: Decision[] | undefined, waiting: ReadonlySet<string>, inboxOpen: boolean, viewedChannel?: string) {
  const seen = useRef<Record<string, number> | undefined>(undefined);
  const [reminders, setReminders] = useState<ReadonlySet<string>>(new Set());
  useEffect(() => {
    if (!items) return;
    const previous = readLocal(reminderKey, seen.current);
    const snapshot = Object.fromEntries(items.map(item => [item.id, item.version]));
    seen.current = snapshot;
    try { writeLocal(reminderKey, snapshot); } catch {}
    setReminders(current => new Set(items.filter(item =>
      previous && !waiting.has(item.id) && !inboxOpen && (!viewedChannel || channelPath(item) !== viewedChannel) &&
      (current.has(item.id) || !Object.hasOwn(previous, item.id)),
    ).map(item => item.id)));
  }, [items, waiting, inboxOpen, viewedChannel]);
  return {
    items: items?.filter(item => reminders.has(item.id)) ?? [],
    dismiss: () => setReminders(new Set()),
  };
}
