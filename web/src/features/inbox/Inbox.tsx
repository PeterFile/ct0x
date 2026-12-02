import { useEffect, useRef, useState } from "react";
import { ApiError, api, channelPath, errorText, pendingWrites, readLocal, request, writeLocal } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { AnswerInput, Decision, Member, ReviewInput } from "../../api/types";

const labels: Record<Decision["kind"], string> = { decision: "业务决定", authorization: "授权", unblock: "解除阻塞", clarification: "澄清", handover: "任务交接" };
const initial = { text: "", option: "", member: "", permanent: false };
const getAnswerPath = (id: string) => `${api}/me/decisions/${encodeURIComponent(id)}/answer`;

type Props = {
  decision: Decision;
  members?: Member[];
  focused?: boolean;
  onOrigin?: () => void;
  onAnswer: () => void;
};

export function DecisionCard({ decision, members, focused, onOrigin, onAnswer }: Props) {
  const localKey = `aw:v1:answer:${decision.id}:${decision.version}`;
  const [draft, setDraft] = useState(() => readLocal(localKey, initial));
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [choosing, setChoosing] = useState(false);
  const card = useRef<HTMLElement>(null);
  useEffect(() => {
    if (focused) card.current?.focus();
  }, [focused]);
  const choices = useCatalog<Member>(choosing && !members && decision.channel_id ? `${channelPath(decision)}/members` : "", decision.version);
  const available = (members ?? choices.data)?.filter(member => member.status === "active");
  const path = getAnswerPath(decision.id);
  const pending = pendingWrites().find(write => write.path === path && write.method === "POST");
  const question = decision.question;
  const handover = decision.kind === "handover";
  const review = question.action === "review_submission";
  const optedMember = draft.option === "" ? undefined : question.options?.[Number(draft.option)]?.member_id;

  function update(next: typeof draft) {
    setDraft(next);
    writeLocal(localKey, next);
  }

  async function answer(outcome?: ReviewInput["outcome"], repair = false) {
    if (busy) return;
    const body: AnswerInput = pending ? pending.body as AnswerInput : { version: decision.version };
    if (!pending) {
      const text = draft.text.trim() || undefined;
      const option_index = draft.option === "" ? undefined : Number(draft.option);
      if (review) {
        if (!outcome || !question.submission_id) return;
        body.review = { submission_id: question.submission_id, outcome, reason: text, repair };
      } else {
        if (text) body.text = text;
        if (option_index !== undefined) body.option_index = option_index;
        if (handover && (draft.member || optedMember)) {
          body.member_id = draft.member || optedMember;
          body.permanent = draft.permanent;
        }
        if (!body.text && body.option_index === undefined && !body.member_id) return;
      }
    }
    setBusy(true);
    setFailure("");
    try {
      const result = await request<Decision>(path, { method: "POST", key: pending?.key, body });
      localStorage.removeItem(localKey);
      onAnswer();
      if (result.status !== "answered") setFailure("服务尚未确认作答。");
    } catch (error) {
      setFailure(errorText(error));
      if (error instanceof ApiError && [403, 404, 409, 412].includes(error.status)) onAnswer();
    } finally { setBusy(false); }
  }

  return <article className="decision-card" ref={card} tabIndex={-1}>
    <header>
      <span className="muted">{labels[decision.kind]}</span>
      <span className="muted">{[decision.project_name || decision.project_id, decision.channel_name || decision.channel_id].filter(Boolean).join(" / ")}</span>
    </header>
    <h3>{question.text}</h3>
    {question.facts && <p className="decision-facts">{question.facts}</p>}
    {question.requested_task && <dl>
      <dt>申请任务</dt><dd>{question.requested_task.title}</dd>
      {question.requested_task.description && <><dt>工作范围</dt><dd>{question.requested_task.description}</dd></>}
      <dt>验收条件</dt><dd>{question.requested_task.acceptance}</dd>
      {question.requested_task.workspace_write && <><dt>目录写入</dt><dd>申请目录写入</dd></>}
    </dl>}
    {decision.task_id && <p className="muted">任务 {decision.task_id}{decision.task_revision !== undefined ? ` · 版本 ${decision.task_revision}` : ""}</p>}
    {decision.thread_id && !decision.task_id && <p className="muted">话题 {decision.thread_id}</p>}
    {question.pin && <p className="muted">目标成果版本 {question.pin.version_id}</p>}
    {question.submission_id && <p className="muted">提交版本 {question.submission_id}</p>}
    {onOrigin && <button onClick={onOrigin}>打开来源频道</button>}
    {(decision.status === "open" || pending) && <form className="ws-form" onSubmit={event => { event.preventDefault(); void answer(); }}>
      {!review && !!question.options?.length && <fieldset><legend>选项</legend>
        {question.options.map((option, index) => <label key={index} className="decision-option">
          <input type="radio" name="option" checked={draft.option === String(index)} onChange={() => update({ ...draft, option: String(index), member: "" })} />
          <span>{option.label}{question.recommended === index && <strong>（建议）</strong>}
            {option.effect && question.action !== "authorize_work" && question.action !== "handover_task" && <small>{option.effect}</small>}</span>
        </label>)}
        {draft.option !== "" && <button type="button" onClick={() => update({ ...draft, option: "" })}>取消选择</button>}
      </fieldset>}
      {handover && <div className="button-row">
        {!available && !choosing && decision.channel_id && <button type="button" onClick={() => setChoosing(true)}>从原频道选择成员</button>}
        {choices.error && <p role="alert">{choices.error}</p>}
        {available && <label>改派给<select value={draft.member} onChange={event => update({ ...draft, member: event.target.value, option: "" })}><option value="">选择成员</option>{available.map(member => <option key={member.id} value={member.id}>{member.name ?? member.id}</option>)}</select></label>}
        {(draft.member || optedMember) && <label><input type="checkbox" checked={draft.permanent} onChange={event => update({ ...draft, permanent: event.target.checked })} /> 转为固定成员</label>}
      </div>}
      <label>{review ? "验收意见" : "答复"}<textarea value={draft.text} onChange={event => update({ ...draft, text: event.target.value })} rows={2} /></label>
      {pending ? <button disabled={busy}>重试原答复</button> : review ?
        <div className="button-row">
          <button type="button" disabled={busy || !question.submission_id} onClick={() => void answer("accepted")}>接纳提交</button>
          <button type="button" disabled={busy || !question.submission_id} onClick={() => void answer("rejected")}>拒收</button>
          <button type="button" disabled={busy || !question.submission_id} onClick={() => void answer("rejected", true)}>拒收并发起修复</button>
        </div> : <button disabled={busy || !(draft.text.trim() || draft.option || draft.member)}>提交答复</button>}
    </form>}
    {decision.status === "answered" && <p>答复已保存{decision.answer_text ? ` · ${decision.answer_text}` : ""}</p>}
    {decision.status === "withdrawn" && <p>事项已撤回</p>}
    {failure && <p role="alert">{failure}</p>}
  </article>;
}

export function Inbox({ items, error, onOrigin, onAnswer }: {
  items?: Decision[]; error?: string; onOrigin: (decision: Decision) => void; onAnswer: () => void;
}) {
  return <div className="workspace-page ws-stack">
    <h1>待我决定</h1>
    {error && <p role="alert">{error}</p>}
    {items?.length === 0 && <p className="muted">暂无待决事项</p>}
    {items?.map(decision => <DecisionCard key={`${decision.id}:${decision.version}`} decision={decision} onOrigin={decision.channel_id ? () => onOrigin(decision) : undefined} onAnswer={onAnswer} />)}
  </div>;
}
