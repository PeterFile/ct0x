import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { ApiError, api, channelPath, errorText, pendingWrites, projectPath, readLocal, request, writeLocal, type ApiRequest, type Write } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { AnswerInput, Decision, Member, ReviewInput } from "../../api/types";
import { Data, TechnicalFacts, usePage, useWrite } from "../operations/shared";
import "./inbox.css";

const labels: Record<Decision["kind"], string> = { decision: "业务决定", authorization: "授权", unblock: "解除阻塞", clarification: "澄清", handover: "任务交接" };
const effects: Record<string, string> = {
  authorize: "授权本次", authorize_permanent: "持续授权", dismiss: "继续讨论", cancel: "取消任务", handover: "任务交接",
  continue_work: "继续工作", rebind_dependency: "改绑依赖", review_submission: "验收提交",
};
const reviewLabels = { accepted: "接纳提交", rejected: "拒收", repair: "拒收并发起修复" };
const initial = { text: "", option: "", member: "", permanent: false };
const getAnswerPath = (id: string) => `${api}/me/decisions/${encodeURIComponent(id)}/answer`;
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
  const note = review?.reason || decision.answer_text;
  return ["答复已保存", outcome, note === outcome ? undefined : note].filter(Boolean).join(" · ");
}

type Props = {
  decision: Decision;
  members?: Member[];
  focused?: boolean;
  onOrigin?: () => void;
  onAnswer: (receipt?: Decision) => void;
  request?: ApiRequest;
};

export function DecisionCard({ decision, members, focused, onOrigin, onAnswer, request: send = request }: Props) {
  const localKey = `aw:v1:answer:${decision.id}:${decision.version}`;
  const [draft, setDraft] = useState(() => readLocal(localKey, initial));
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [choosing, setChoosing] = useState(false);
  const [saved, setSaved] = useState<Decision>();
  const [reviewingWorktree, setReviewingWorktree] = useState(false);
  const card = useRef<HTMLElement>(null);
  useEffect(() => {
    if (focused) card.current?.focus();
  }, [focused]);
  const choices = useCatalog<Member>(choosing && !members && decision.channel_id ? `${channelPath(decision)}/members` : "", decision.version);
  const available = (members ?? choices.data)?.filter(member => member.status === "active");
  const path = getAnswerPath(decision.id);
  const pending = pendingDecisionAnswer(decision, pendingWrites());
  const pendingAnswer = pending?.body as AnswerInput | undefined;
  const receipt = saved ?? decision;
  const question = decision.question;
  const handover = decision.kind === "handover";
  const review = question.action === "review_submission";
  const authorization = question.action === "authorize_work";
  const experienceConfirmation = question.action === "confirm_experience";
  const experience = experienceConfirmation ? question.experience?.candidate : undefined;
  const unavailable = new Set(decision.unavailable_option_indices);
  const optionIndex = draft.option === "" ? -1 : Number(draft.option);
  const selectedOption = unavailable.has(optionIndex) ? undefined : question.options?.[optionIndex];
  const chosenMember = handover ? draft.member || selectedOption?.member_id : undefined;
  const text = draft.text.trim();
  const canAnswer = authorization || experienceConfirmation ? !!selectedOption : !!(text || selectedOption || chosenMember);
  const answered = receipt.status === "answered";
  const author = members?.find(member => member.id === decision.author_member_id);
  const origin = [receipt.project_name ?? decision.project_name, receipt.channel_name ?? decision.channel_name].filter(Boolean).join(" / ");

  function update(next: typeof draft) {
    setDraft(next);
    writeLocal(localKey, next);
  }

  async function answer(outcome?: ReviewInput["outcome"], repair = false) {
    if (busy || receipt.status !== "open") return;
    const body: AnswerInput = pendingAnswer ?? { version: decision.version };
    if (!pending) {
      if (review) {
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
    setBusy(true);
    setFailure("");
    try {
      const result = await send<Decision>(path, { method: "POST", key: pending?.key, body });
      if (result.status !== "answered") {
        setFailure("服务尚未确认作答。");
        return;
      }
      localStorage.removeItem(localKey);
      setSaved(result);
      onAnswer(result);
    } catch (error) {
      setFailure(errorText(error));
      if (error instanceof ApiError && [403, 404, 409, 412].includes(error.status)) onAnswer();
    } finally { setBusy(false); }
  }

  return <article className="decision-card" ref={card} tabIndex={-1}>
    {(origin || onOrigin) && <header className="decision-origin">
      {origin && <span><Icon name={decision.channel_id ? "hash" : "folder"} size={17} />{origin}</span>}
      {onOrigin && <button type="button" onClick={onOrigin}>{decision.status === "answered" && decision.answer_message_id ? "查看原频道答复" : "打开来源频道"}</button>}
    </header>}
    <div className="decision-body">
      <div className="decision-author">
        <Avatar id={decision.author_member_id || decision.id} kind={decision.author_member_id ? "member" : "system"} size={36} />
        {author?.name && <MemberName id={author.id} distinguish>{author.name}</MemberName>}
        <span>{labels[decision.kind]}</span>
        {decision.created_at && <time dateTime={decision.created_at}>{receiptTime.format(new Date(decision.created_at))}</time>}
      </div>
      <h3>{question.text}</h3>
      {experience && <dl>
        <dt>问题</dt><dd>{experience.problem}</dd>
        <dt>结论</dt><dd>{experience.decision}</dd>
        <dt>组件</dt><dd>{experience.component}</dd>
        {experience.applicable_version && <><dt>适用版本</dt><dd>{experience.applicable_version}</dd></>}
        {experience.conditions && <><dt>适用条件</dt><dd>{experience.conditions}</dd></>}
      </dl>}
      {question.facts && <p className="decision-facts">{question.facts}</p>}
      {question.requested_task && <dl>
        <dt>申请任务</dt><dd>{question.requested_task.title}</dd>
        {question.requested_task.description && <><dt>工作范围</dt><dd>{question.requested_task.description}</dd></>}
        <dt>验收条件</dt><dd>{question.requested_task.acceptance}</dd>
        {question.requested_task.workspace_write && <><dt>目录写入</dt><dd>申请目录写入</dd></>}
      </dl>}
      {!answered && !experienceConfirmation && <div className="decision-metadata">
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
      {receipt.status === "open" && <form className="ws-form decision-form" onSubmit={event => { event.preventDefault(); void answer(); }}>
        {!review && !!question.options?.length && <fieldset><legend>选项</legend>
          {question.options.map((option, index) => unavailable.has(index) ? null : <label key={index} className="decision-option">
            <input type="radio" disabled={busy || !!pending} name="option" checked={optionIndex === index} onChange={() => update({ ...draft, option: String(index), member: "" })} />
            <span>{option.label}{question.recommended === index && <strong>（建议）</strong>}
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
      {answered && <div className="decision-receipt" role="status">
        <Icon name="check" size={18} />
        <p>{receiptSummary(receipt)}</p>
        {receipt.answered_at && <time dateTime={receipt.answered_at}>{receiptTime.format(new Date(receipt.answered_at))}</time>}
      </div>}
      {receipt.status === "withdrawn" && <p className="muted">事项已撤回</p>}
      {failure && <p role="alert">{failure}</p>}
    </div>
  </article>;
}

function InboxWorktreeReview({ decision, worktree, request, onWrite, onClose }: {
  decision: Decision; worktree: NonNullable<Decision["worktree"]>; request: ApiRequest; onWrite: () => void; onClose: () => void;
}) {
  const write = useWrite(request, onWrite);
  const endpoint = projectPath(decision.project_id) + "/attempts/" + encodeURIComponent(worktree.attempt_id);
  return <WorktreeReviewDialog endpoint={endpoint} running={false} expectedRevision={worktree.revision}
    context={{ request, revision: decision.version, members: [] }} write={write} onClose={onClose} />;
}

export function Inbox({ items, count = items?.length, error, revision, focused, onOrigin, onAnswer }: {
  items?: Decision[]; count?: number; error?: string; revision: number; focused?: string;
  onOrigin: (decision: Decision) => void; onAnswer: () => void;
}) {
  const [answered, setAnswered] = useState(false);
  const receipts = usePage<Decision>({ members: [], request, revision }, answered ? `${api}/me/pending-decisions?status=answered` : "");
  const cards = (decisions?: Decision[]) => decisions?.map(decision =>
    <DecisionCard key={`${decision.id}:${decision.version}`} decision={decision} focused={focused === decision.id}
      onOrigin={decision.channel_id ? () => onOrigin(decision) : undefined} onAnswer={onAnswer} />);
  return <div className="workspace-page ws-stack decision-inbox">
    <header className="page-heading">
      <h1><Icon name="inbox" size={24} />待我处理</h1>
      <div className="button-row inbox-tabs" role="group" aria-label="事项状态">
        <button aria-pressed={!answered} onClick={() => setAnswered(false)}>待处理{!!count && <span aria-hidden="true">{count}</span>}</button>
        <button aria-pressed={answered} onClick={() => setAnswered(true)}>已答回执</button>
      </div>
    </header>
    {answered ? <Data {...receipts}>
      {receipts.data?.items.length === 0 && <div className="inbox-empty"><Icon name="inbox" size={40} /><p>暂无已答回执</p></div>}
      {cards(receipts.data?.items)}
      {receipts.controls}
    </Data> : <Data data={items} error={error}>
      {items?.length === 0 && <div className="inbox-empty"><Icon name="decisions" size={40} /><p>暂无待决事项</p></div>}
      {cards(items)}
    </Data>}
  </div>;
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
