import { useId, useLayoutEffect, useMemo, useRef } from "react";
import type { AnswerInput, Decision, DecisionQuestion, QuestionAnswer, Scope } from "../../api/types";
import { api, query } from "../../api/client";
import { useCatalog } from "../../api/queries";
import { formatDateTime } from "../../ui/format";
import { inlineDecisionKind } from "./inboxData";
import { canRetryAnswer, OriginalAnswer } from "./OriginalAnswer";
import { answerSummary } from "./answerSummary";
import "./question-card.css";

export function useQuestionReceipts(scope: Scope | undefined, revision: number) {
  const path = scope?.channel_id && query(api + "/me/pending-decisions", {
    project_id: scope.project_id, channel_id: scope.channel_id, status: "answered",
  });
  const receipts = useCatalog<Decision>(path || "", revision);
  const answers = useMemo(() => receipts.data?.filter(item => item.status === "answered" && inlineDecisionKind(item) &&
    item.project_id === scope?.project_id && item.channel_id === scope?.channel_id),
  [receipts.data, scope?.project_id, scope?.channel_id]);
  return { answers, hasReceipts: !!receipts.data?.length || !!receipts.error };
}

export type QuestionDraft = {
  index: number;
  direct: boolean;
  answers: QuestionAnswer[];
  text: string;
};

const recommendedLabel = /(?:\(Recommended\)|（推荐）|\(推荐\))$/u;

export function questionTitle(question: DecisionQuestion, index = 0) {
  const items = question.items;
  const generic = question.text === "请确认以下问题" || question.text === "请回答以下问题";
  if (question.action !== "native_reply" || question.permission || !generic || !items?.[index] || items.length < 2) return question.text;
  return items[index].text;
}

export function restoreQuestionDraft(question: DecisionQuestion, draft?: QuestionDraft): QuestionDraft {
  const saved = Array.isArray(draft?.answers) ? draft.answers : [];
  const answers = (question.items ?? []).map(item => {
    const match = saved.find(entry => entry?.question_id === item.id);
    const ids = Array.isArray(match?.option_ids) ? match.option_ids : [];
    const valid = item.options.filter(option => ids.includes(option.id)).map(option => option.id);
    return {
      question_id: item.id,
      option_ids: item.kind === "multiple" || valid.length <= 1 ? valid : [],
      text: typeof match?.text === "string" ? match.text : "",
    };
  });
  return {
    index: draft && Number.isInteger(draft.index) && answers[draft.index] ? draft.index : 0,
    direct: draft?.direct === true,
    text: typeof draft?.text === "string" ? draft.text : "",
    answers,
  };
}

type Props = {
  decision: Decision;
  inline?: boolean;
  waitingLabel?: string;
  draft?: QuestionDraft;
  update: (value: QuestionDraft) => void;
  submit: (body: AnswerInput) => void;
  busy: boolean;
  pending?: AnswerInput;
  invalid: boolean;
  expired: boolean;
};

export function QuestionCard({ decision, inline, waitingLabel, draft = restoreQuestionDraft(decision.question), update, submit, busy, pending, invalid, expired }: Props) {
  const { question, version } = decision;
  const items = question.items ?? [];
  const direct = draft.direct || !items.length;
  const item = items[draft.index];
  const answer = draft.answers[draft.index];
  const ids = answer?.option_ids ?? [];
  const multiple = item?.kind === "multiple";
  const details = useId();
  const title = useRef<HTMLHeadingElement>(null);
  const moving = useRef(false);
  useLayoutEffect(() => {
    if (moving.current) title.current?.focus();
    moving.current = false;
  }, [draft.index]);
  const expires = decision.expires_at;
  const deadline = expires && Number.isFinite(Date.parse(expires)) &&
    <span>截止 <time dateTime={expires}>{formatDateTime(expires)}</time></span>;

  if (question.permission) {
    const unavailable = !question.facts?.trim() || question.action !== "native_reply" || invalid || expired || decision.status !== "open";
    const retry = pending && canRetryAnswer(decision, pending);
    return <section className="question-form" aria-label={question.text}>
      <div className="question-heading"><h3 tabIndex={-1}>{question.text}</h3>{deadline}{waitingLabel && <span>{waitingLabel}</span>}</div>
      {unavailable ? <p role="status">无法核实当前操作，请到工作区设置的「Agent 运行日志」核对。</p> : <>
        <code className="native-operation">{question.facts}</code>
        <p>确认只对这一次操作有效。普通消息不会批准操作。</p>
        {busy ? <p role="status">正在发送确认…</p> : pending ? <div className="decision-retry">
          <p role="status">{retry ? (pending.permission === "allow_once" ? "已选「仅允许本次」，" : "已选「拒绝本次」，") : "无法核实原选择，"}尚未收到确认回执。</p>
          {retry && <button type="button" className="primary" onClick={() => submit(pending)}>
            {pending.permission === "allow_once" ? "重试仅允许本次" : "重试拒绝本次"}
          </button>}
        </div> : <div className="question-actions">
          <button type="button" className="button-secondary" onClick={() => submit({ version, permission: "deny_once" })}>拒绝本次</button>
          <button type="button" className="primary" onClick={() => submit({ version, permission: "allow_once" })}>仅允许本次</button>
        </div>}
      </>}
    </section>;
  }

  function setAnswer(fields: Partial<QuestionAnswer>) {
    const answers = [...draft.answers];
    answers[draft.index] = { ...answer, ...fields };
    update({ ...draft, answers });
  }

  function choose(id: string, checked: boolean) {
    const selected = item.options.filter(option => option.id === id ? checked : multiple && ids.includes(option.id));
    setAnswer({ option_ids: selected.map(option => option.id) });
  }

  function move(index: number) {
    moving.current = true;
    update({ ...draft, index });
  }

  if (decision.status !== "open" || invalid || expired) {
    const unsent = answerSummary({ version, text: draft.text, answers: draft.answers.filter(value => value.text || value.option_ids?.length) }, question);
    return <div className="question-form">
      <p role="status">{expired ? "问题已过期" : "问题已失效"} · {questionTitle(question, draft.index)}</p>
      {question.facts && <p>{question.facts}</p>}
      {pending ? <OriginalAnswer decision={decision} input={pending} /> : unsent && <p>未提交　{unsent}</p>}
    </div>;
  }
  const answers = draft.answers.map(({ question_id, option_ids, text }) => ({
    question_id, ...(option_ids?.length && { option_ids }), ...(text?.trim() && { text: text.trim() }),
  }));
  const complete = answers.map(value => !!(value.option_ids?.length || value.text));
  const last = draft.index === items.length - 1;
  const disabled = direct ? !draft.text.trim() : !complete[draft.index];
  function send() {
    if (busy || pending || disabled) return;
    if (direct) return submit({ version, text: draft.text.trim() });
    if (!last) return move(draft.index + 1);
    const missing = complete.indexOf(false);
    if (missing >= 0) return move(missing);
    submit({ version, answers });
  }
  const current = questionTitle(question, draft.index);
  const grouped = current !== question.text;
  const heading = grouped && (busy || pending) ? `共 ${items.length} 题` : grouped && direct ? "整题回复" : current;
  const progress = items.length > 1 && !direct && !busy && !pending &&
    <span className="question-index">第 {draft.index + 1} 题，共 {items.length} 题</span>;
  return <form className="question-form" aria-label={heading}
    onSubmit={event => { event.preventDefault(); send(); }}>
    <div className="question-heading">
      <h3 ref={title} tabIndex={-1}>
        {grouped && progress}
        {heading}
      </h3>
      {!grouped && progress}
      {deadline}
      {waitingLabel && <span>{waitingLabel}</span>}
    </div>
    {question.facts && <p>{question.facts}</p>}
    {busy ? <p role="status">正在提交答复…</p> : pending ?
      <OriginalAnswer decision={decision} input={pending} inChat={inline} onRetry={() => submit(pending)} /> : <>
      {direct ? <>
        {items.length > 0 && (items.length !== 1 || item.text !== heading) &&
          <ol>{items.map(entry => <li key={entry.id}>{entry.text}</li>)}</ol>}
        <textarea aria-label="回复全部问题" placeholder="写下你的答复…" rows={3} value={draft.text}
          onChange={event => update({ ...draft, text: event.target.value })} />
      </> : <fieldset key={item.id} aria-label={item.text}>
        <legend>{item.text !== heading && item.text} <span>{multiple ? "可多选" : "单选"}</span></legend>
        {item.options.map((option, index) => <label className="decision-option" key={option.id}>
          <input type={multiple ? "checkbox" : "radio"} name="choice" aria-label={option.label}
            aria-describedby={[option.impact && details + index, option.recommended_reason && details + index + "-reason"].filter(Boolean).join(" ") || undefined}
            checked={ids.includes(option.id)} onChange={event => choose(option.id, event.target.checked)} />
          <span>{option.label}<span>{option.impact && <small id={details + index}>{option.impact}</small>}
            {option.recommended_reason && <strong id={details + index + "-reason"}>
              {!recommendedLabel.test(option.label) && "推荐 · "}{option.recommended_reason}
            </strong>}
          </span></span>
        </label>)}
        <label className="answer-note">{answer?.text && <span>其他答案或补充</span>}
          <textarea aria-label="自定义或补充" placeholder="其他答案或补充" rows={1} value={answer?.text ?? ""}
            onChange={event => setAnswer({ text: event.target.value })} />
        </label>
        {!multiple && !!ids.length && <button type="button" className="button-link question-link" onClick={() => setAnswer({ option_ids: [] })}>清除选择</button>}
      </fieldset>}
      <div className="question-actions">
        {items.length > 0 && <button type="button" className="button-link question-link"
          onClick={() => update({ ...draft, direct: !direct })}>{direct ? "逐题作答" : "改为整题回复"}</button>}
        {!direct && draft.index > 0 && <button type="button" className="button-secondary" onClick={() => move(draft.index - 1)}>上一题</button>}
        {items.length > 1 && (last || direct) && <small>一次提交全部 {items.length} 题</small>}
        <button disabled={disabled} className="primary">{!direct && !last ? "下一题" : "提交答复"}</button>
      </div>
    </>}
  </form>;
}
