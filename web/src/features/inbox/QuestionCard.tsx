import { useEffect, useId, useMemo, useRef, useState } from "react";
import type { AnswerInput, Decision, DecisionQuestion, QuestionAnswer, Scope } from "../../api/types";
import { api, query, type ApiRequest } from "../../api/client";
import { useCatalog } from "../../api/queries";
import { Icon } from "../../Icon";
import "./question-card.css";

export function isQuestion(decision: Decision) {
  return decision.kind === "decision" && (!!decision.question.items?.length || decision.question.action === "native_reply");
}

export function useQuestionReceipts(scope: Scope | undefined, revision: number, request?: ApiRequest) {
  const path = scope?.channel_id && query(api + "/me/pending-decisions", {
    project_id: scope.project_id, channel_id: scope.channel_id, status: "answered",
  });
  const receipts = useCatalog<Decision>(path || "", revision, request);
  return useMemo(() => receipts.data?.filter(item => item.status === "answered" && isQuestion(item) &&
    item.project_id === scope?.project_id && item.channel_id === scope?.channel_id),
  [receipts.data, scope?.project_id, scope?.channel_id]);
}

export type QuestionDraft = {
  index: number;
  direct: boolean;
  answers: QuestionAnswer[];
  text: string;
};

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
  draft?: QuestionDraft;
  update: (value: QuestionDraft) => void;
  submit: (body: AnswerInput) => void;
  busy: boolean;
  pending?: AnswerInput;
  receiptLabel: string;
  invalid: boolean;
};

export function QuestionCard({ decision, draft = restoreQuestionDraft(decision.question), update, submit, busy, pending, receiptLabel, invalid }: Props) {
  const { question, version } = decision;
  const items = question.items ?? [];
  const direct = draft.direct || !items.length;
  const item = items[draft.index];
  const answer = draft.answers[draft.index];
  const ids = answer?.option_ids ?? [];
  const multiple = item?.kind === "multiple";
  const deadline = decision.expires_at ? Date.parse(decision.expires_at) : Infinity;
  const [now, setNow] = useState(Date.now);
  const details = useId();
  const title = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    if (!Number.isFinite(deadline) || deadline <= now || decision.status !== "open") return;
    const timer = setTimeout(() => setNow(Date.now()), Math.min(deadline - Date.now(), 2147483647));
    return () => clearTimeout(timer);
  }, [deadline, now, decision.status]);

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
    update({ ...draft, index });
    title.current?.focus();
  }

  if (decision.status === "answered") return <details className="question-receipt">
    <summary><Icon name="check" size={16} /><span>{receiptLabel}</span><strong>{question.text}</strong><Icon name="down" size={16} /></summary>
    <p>{decision.answer_text}</p>
  </details>;
  if (decision.status !== "open" || invalid || !(deadline > now)) {
    return <p className="muted">{!(deadline > now) ? "问题已过期" : "问题已失效"} · {question.text}</p>;
  }
  const answers = draft.answers.map(({ question_id, option_ids, text }) => ({
    question_id, ...(option_ids?.length && { option_ids }), ...(text?.trim() && { text: text.trim() }),
  }));
  const complete = answers.map(value => !!(value.option_ids?.length || value.text));
  const last = draft.index === items.length - 1;
  const disabled = direct ? !draft.text.trim() : !complete[draft.index];
  function send() {
    if (busy || !(deadline > Date.now())) return;
    if (pending) return submit(pending);
    if (disabled) return;
    if (direct) return submit({ version, text: draft.text.trim() });
    if (!last) return move(draft.index + 1);
    const missing = complete.indexOf(false);
    if (missing >= 0) return move(missing);
    submit({ version, answers });
  }
  return <form className="question-form" aria-label={question.text}
    onSubmit={event => { event.preventDefault(); send(); }}>
    <div className="question-heading">
      <h3 ref={title} tabIndex={-1}>{question.text}</h3>
      {items.length > 1 && !direct && <span>第 {draft.index + 1} / {items.length} 题</span>}
    </div>
    {question.facts && <p>{question.facts}</p>}
    {busy ? <p role="status">正在提交答复…</p> : pending ? <div className="decision-retry">
      <p>上次答复尚未确认，重试会原样发送。</p>
      <button className="primary">重试原答复</button>
    </div> : <>
      {direct ? <>
        {items.length > 0 && <ol>{items.map(entry => <li key={entry.id}>{entry.text}</li>)}</ol>}
        <textarea aria-label="回复全部问题" placeholder="写下你的答复…" rows={3} value={draft.text}
          onChange={event => update({ ...draft, text: event.target.value })} />
      </> : <fieldset key={item.id}>
        <legend>{item.text !== question.text && item.text} <span>{multiple ? "可多选" : "单选"}</span></legend>
        {item.options.map((option, index) => <label className="decision-option" key={option.id}>
          <input type={multiple ? "checkbox" : "radio"} name="choice" aria-label={option.label}
            aria-describedby={option.impact || option.recommended_reason ? details + index : undefined}
            checked={ids.includes(option.id)} onChange={event => choose(option.id, event.target.checked)} />
          <span>{option.label}<span id={details + index}>{option.impact && <small>{option.impact}</small>}
            {option.recommended_reason && <strong>推荐 · {option.recommended_reason}</strong>}</span></span>
        </label>)}
        <textarea aria-label="自定义或补充" placeholder="写下其他答案或补充说明…" rows={1} value={answer?.text ?? ""}
          onChange={event => setAnswer({ text: event.target.value })} />
        {!multiple && !!ids.length && <button type="button" className="question-link" onClick={() => setAnswer({ option_ids: [] })}>清除选择</button>}
      </fieldset>}
      <div className="question-actions">
        {items.length > 0 && <button type="button" className="question-link"
          onClick={() => update({ ...draft, direct: !direct })}>{direct ? "逐题作答" : "直接回复"}</button>}
        {!direct && draft.index > 0 && <button type="button" onClick={() => move(draft.index - 1)}>上一题</button>}
        <button disabled={disabled} className="primary">{!direct && !last ? "下一题" : "提交答复"}</button>
      </div>
    </>}
  </form>;
}
