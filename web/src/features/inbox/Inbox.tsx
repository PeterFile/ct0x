import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { ApiError, api, channelPath, errorText, pendingWrites, projectPath, readLocal, request, writeLocal, type ApiRequest } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { AnswerInput, Decision, Member, ReviewInput } from "../../api/types";
import { Data, TechnicalFacts, usePage, useWrite } from "../operations/shared";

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

function receiptSummary(decision: Decision) {
  const review = decision.answer_review;
  const option = decision.question.options?.[decision.answer_option_index ?? -1];
  const outcome = review ? reviewLabels[review.repair ? "repair" : review.outcome] : option?.label;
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
  const pending = pendingWrites().find(write => write.path === path && write.method === "POST");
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
  const origin = [receipt.project_name ?? decision.project_name, receipt.channel_name ?? decision.channel_name].filter(Boolean).join(" / ");

  function update(next: typeof draft) {
    setDraft(next);
    writeLocal(localKey, next);
  }

  async function answer(outcome?: ReviewInput["outcome"], repair = false) {
    if (busy || receipt.status !== "open") return;
    const body: AnswerInput = pending ? pending.body as AnswerInput : { version: decision.version };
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
    <header>
      <span className="muted">{labels[decision.kind]}</span>
      {origin && <span className="muted">{origin}</span>}
    </header>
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
    {!answered && !experienceConfirmation && <>
      {decision.task_revision !== undefined && <p className="muted">任务版本 {decision.task_revision}</p>}
      <TechnicalFacts rows={[
        ["事项 ID", decision.id], ["项目 ID", decision.project_id], ["频道 ID", decision.channel_id],
        ["任务 ID", decision.task_id], ["话题 ID", decision.thread_id],
        ["目标成果版本", question.pin?.version_id], ["提交版本", question.submission_id],
      ]} />
    </>}
    {onOrigin && <button onClick={onOrigin}>{decision.status === "answered" && decision.answer_message_id ? "查看原频道答复" : "打开来源频道"}</button>}
    {review && decision.worktree && <>
      <button type="button" onClick={() => setReviewingWorktree(true)}>查看工作树变更</button>
      {reviewingWorktree && <Suspense fallback={<p role="status">正在打开差异…</p>}>
        <InboxWorktreeReview decision={decision} worktree={decision.worktree} request={send}
          onWrite={onAnswer} onClose={() => setReviewingWorktree(false)} />
      </Suspense>}
    </>}
    {receipt.status === "open" && <form className="ws-form" onSubmit={event => { event.preventDefault(); void answer(); }}>
      {!review && !!question.options?.length && <fieldset><legend>选项</legend>
        {question.options.map((option, index) => unavailable.has(index) ? null : <label key={index} className="decision-option">
          <input type="radio" name="option" checked={optionIndex === index} onChange={() => update({ ...draft, option: String(index), member: "" })} />
          <span>{option.label}{question.recommended === index && <strong>（建议）</strong>}
            {option.effect && !authorization && !experienceConfirmation && question.action !== "handover_task" &&
              <small>{effects[option.effect] ?? option.effect}</small>}</span>
        </label>)}
        {selectedOption && <button type="button" onClick={() => update({ ...draft, option: "" })}>取消选择</button>}
      </fieldset>}
      {handover && <div className="button-row">
        {!available && !choosing && decision.channel_id && <button type="button" onClick={() => setChoosing(true)}>从原频道选择成员</button>}
        {choices.error && <p role="alert">{choices.error}</p>}
        {available && <label>改派给<select value={draft.member} onChange={event => update({ ...draft, member: event.target.value, option: "" })}><option value="">选择成员</option>{available.map(member => <option key={member.id} value={member.id}>{member.name || "未命名成员"}</option>)}</select></label>}
        {chosenMember && <label><input type="checkbox" checked={draft.permanent} onChange={event => update({ ...draft, permanent: event.target.checked })} /> 转为固定成员</label>}
      </div>}
      {!experienceConfirmation && <label>{review ? "验收意见" : "答复"}<textarea value={draft.text} onChange={event => update({ ...draft, text: event.target.value })} rows={2} /></label>}
      {pending ? <button disabled={busy}>重试原答复</button> : review ?
        <div className="button-row">
          <button type="button" disabled={busy || !question.submission_id} onClick={() => void answer("accepted")}>{reviewLabels.accepted}</button>
          <button type="button" disabled={busy || !question.submission_id} onClick={() => void answer("rejected")}>{reviewLabels.rejected}</button>
          <button type="button" disabled={busy || !question.submission_id} onClick={() => void answer("rejected", true)}>{reviewLabels.repair}</button>
        </div> : <button disabled={busy || !canAnswer}>提交答复</button>}
    </form>}
    {answered && <>
      <p>{receiptSummary(receipt)}</p>
      {receipt.answered_at && <time dateTime={receipt.answered_at}>{receiptTime.format(new Date(receipt.answered_at))}</time>}
    </>}
    {receipt.status === "withdrawn" && <p>事项已撤回</p>}
    {failure && <p role="alert">{failure}</p>}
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

export function Inbox({ items, error, revision, focused, onOrigin, onAnswer }: {
  items?: Decision[]; error?: string; revision: number; focused?: string;
  onOrigin: (decision: Decision) => void; onAnswer: () => void;
}) {
  const [answered, setAnswered] = useState(false);
  const receipts = usePage<Decision>({ members: [], request, revision }, answered ? `${api}/me/pending-decisions?status=answered` : "");
  const cards = (decisions?: Decision[]) => decisions?.map(decision =>
    <DecisionCard key={`${decision.id}:${decision.version}`} decision={decision} focused={focused === decision.id}
      onOrigin={decision.channel_id ? () => onOrigin(decision) : undefined} onAnswer={onAnswer} />);
  return <div className="workspace-page ws-stack">
    <h1>待我决定</h1>
    <div className="button-row inbox-tabs" aria-label="事项状态">
      <button aria-pressed={!answered} onClick={() => setAnswered(false)}>待处理</button>
      <button aria-pressed={answered} onClick={() => setAnswered(true)}>已答回执</button>
    </div>
    {answered ? <Data {...receipts}>
      {receipts.data?.items.length === 0 && <p className="muted">暂无已答回执</p>}
      {cards(receipts.data?.items)}
      {receipts.controls}
    </Data> : <Data data={items} error={error}>
      {items?.length === 0 && <p className="muted">暂无待决事项</p>}
      {cards(items)}
    </Data>}
  </div>;
}

const reminderKey = "aw:v1:decision-reminders";

export function useDecisionReminders(items: Decision[] | undefined, inboxOpen: boolean) {
  const seen = useRef<Record<string, number> | undefined>(undefined);
  const [reminders, setReminders] = useState<Record<string, number>>({});
  useEffect(() => {
    if (!items) return;
    const previous = seen.current ?? readLocal<Record<string, number> | undefined>(reminderKey, undefined);
    const snapshot = Object.fromEntries(items.map(item => [item.id, item.version]));
    seen.current = snapshot;
    try { writeLocal(reminderKey, snapshot); } catch {}
    setReminders(current => inboxOpen || !previous ? {} : Object.fromEntries(items.filter(item =>
      current[item.id] === item.version || previous[item.id] !== item.version,
    ).map(item => [item.id, item.version])));
  }, [items, inboxOpen]);
  return {
    items: items?.filter(item => reminders[item.id] === item.version) ?? [],
    dismiss: () => setReminders({}),
  };
}
