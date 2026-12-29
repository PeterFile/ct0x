import { t } from "../../i18n/schedules";
import { useId, useLayoutEffect, useMemo, useRef } from "react";
import type { AnswerInput, Decision, DecisionQuestion, QuestionAnswer, Scope } from "../../api/types";
import { api, query } from "../../api/client";
import { useCatalog } from "../../api/queries";
import { Button } from "../../ui/Button";
import { formatDateTime } from "../../ui/format";
import { Textarea } from "../../ui/Textarea";
import { inlineDecisionKind, questionTitle } from "./inboxData";
import { canRetryAnswer, OriginalAnswer } from "./OriginalAnswer";
import { answerSummary } from "./answerSummary";
import "./question-card.css";

export function useQuestionReceipts(scope: Scope | undefined, revision: number) {
  const path = scope?.channel_id && query(api + "/me/pending-decisions", {
    project_id: scope.project_id, channel_id: scope.channel_id, status: "answered",
  });
  const receipts = useCatalog<Decision>(path || "", revision);
  const answers = useMemo(() => receipts.data?.filter(item => item.relay !== "direct_chat" && item.status === "answered" && inlineDecisionKind(item) &&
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
  unavailable?: boolean;
  expired: boolean;
};

export function QuestionCard({ decision, inline, waitingLabel, draft = restoreQuestionDraft(decision.question), update, submit, busy, pending, invalid, expired, unavailable: readFailed }: Props) {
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
    <span>{t("截止")} <time dateTime={expires}>{formatDateTime(expires)}</time></span>;

  if (question.permission) {
    const unavailable = readFailed || !question.facts?.trim() || question.action !== "native_reply" || invalid || expired || decision.status !== "open";
    const retry = pending && canRetryAnswer(decision, pending);
    return <section className="question-form" aria-label={question.text}>
      <div className="question-heading"><h3 tabIndex={-1}>{question.text}</h3>{deadline}{waitingLabel && <span>{waitingLabel}</span>}</div>
      {unavailable ? <p role="status">{t("无法核实当前操作，请到工作区设置的「Agent 运行日志」核对。")}</p> : <>
        <code className="native-operation">{question.facts}</code>
        <p>{t("确认只对这一次操作有效。普通消息不会批准操作。")}</p>
        {busy ? <p role="status">{t("正在发送确认…")}</p> : pending ? <div className="decision-retry">
          <p role="status">{retry ? (pending.permission === "allow_once" ?
            t("已选「仅允许本次」，尚未收到确认回执。") : t("已选「拒绝本次」，尚未收到确认回执。")) :
            t("无法核实原选择，尚未收到确认回执。")}</p>
          {retry && <Button type="button" variant="primary" onClick={() => submit(pending)}>
            {pending.permission === "allow_once" ? t("重试仅允许本次") : t("重试拒绝本次")}
          </Button>}
        </div> : <div className="question-actions">
          <Button type="button" variant="secondary" onClick={() => submit({ version, permission: "deny_once" })}>{t("拒绝本次")}</Button>
          <Button type="button" variant="primary" onClick={() => submit({ version, permission: "allow_once" })}>{t("仅允许本次")}</Button>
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
      <p role="status">{expired ? t("问题已过期") : decision.status === "withdrawn" ? t("问题已撤回") : t("问题已失效")} {questionTitle(question, draft.index)}</p>
      {question.facts && <p>{question.facts}</p>}
      {pending ? <OriginalAnswer decision={decision} input={pending} /> : unsent && <p>{t("未发送　{0}", unsent)}</p>}
    </div>;
  }
  const answers = draft.answers.map(({ question_id, option_ids, text }) => ({
    question_id, ...(option_ids?.length && { option_ids }), ...(text?.trim() && { text: text.trim() }),
  }));
  const complete = answers.map(value => !!(value.option_ids?.length || value.text));
  const last = draft.index === items.length - 1;
  const disabled = readFailed || (direct ? !draft.text.trim() : !complete[draft.index]);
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
  const heading = grouped && (busy || pending) ? t("共 {0} 题", items.length) : grouped && direct ? t("整题回复") : current;
  const progress = items.length > 1 && !direct && !busy && !pending &&
    <span className="question-index">{t("第 {0} 题，共 {1} 题", draft.index + 1, items.length)}</span>;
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
    {busy ? <p role="status">{t("正在发送答复…")}</p> : pending ?
      <OriginalAnswer decision={decision} input={pending} inChat={inline} onRetry={readFailed ? undefined : () => submit(pending)} /> : <>
      {direct ? <>
        {items.length > 0 && (items.length !== 1 || item.text !== heading) &&
          <ol>{items.map(entry => <li key={entry.id}>{entry.text}</li>)}</ol>}
        <Textarea aria-label={t("回复全部问题")} placeholder={t("写下你的答复…")} autoGrow={false} rows={3} value={draft.text}
          onValueChange={text => update({ ...draft, text })} />
      </> : <fieldset key={item.id} aria-label={item.text}>
        <legend>{item.text !== heading && item.text} <span>{multiple ? t("可多选") : t("单选")}</span></legend>
        {item.options.map((option, index) => <label className="decision-option" key={option.id}>
          <input type={multiple ? "checkbox" : "radio"} name="choice" aria-label={option.label}
            aria-describedby={[option.impact && details + index, option.recommended_reason && details + index + "-reason"].filter(Boolean).join(" ") || undefined}
            checked={ids.includes(option.id)} onChange={event => choose(option.id, event.target.checked)} />
          <span>{option.label}<span>{option.impact && <small id={details + index}>{option.impact}</small>}
            {option.recommended_reason && <strong id={details + index + "-reason"}>
              {!recommendedLabel.test(option.label) && t("推荐 ")}{option.recommended_reason}
            </strong>}
          </span></span>
        </label>)}
        <Textarea className="answer-note" label={answer?.text && t("其他答案或补充")} aria-label={t("自定义或补充")}
          placeholder={t("其他答案或补充")} autoGrow={false} rows={1} value={answer?.text ?? ""} onValueChange={text => setAnswer({ text })} />
        {!multiple && !!ids.length && <Button type="button" variant="link" className="question-link" onClick={() => setAnswer({ option_ids: [] })}>{t("清除选择")}</Button>}
      </fieldset>}
      <div className="question-actions">
        {items.length > 0 && <Button type="button" variant="link" className="question-link"
          onClick={() => update({ ...draft, direct: !direct })}>{direct ? t("逐题作答") : t("改为整题回复")}</Button>}
        {!direct && draft.index > 0 && <Button type="button" variant="secondary" onClick={() => move(draft.index - 1)}>{t("上一题")}</Button>}
        {items.length > 1 && (last || direct) && <small>{t("一次发送全部 {0} 题", items.length)}</small>}
        <Button type="submit" disabled={disabled} variant="primary">{!direct && !last ? t("下一题") : t("确认答复")}</Button>
      </div>
    </>}
  </form>;
}
