import type { AnswerInput, Decision, Member } from "../../api/types";
import { answerSummary } from "./answerSummary";

export function canRetryAnswer(decision: Decision, input: AnswerInput, members?: Member[]) {
  if (decision.status !== "open" || input.version !== decision.version ||
      (decision.expires_at && !(Date.parse(decision.expires_at) > Date.now()))) return false;
  const { question } = decision;
  if (input.permission || question.permission) {
    return !!question.permission && !!question.facts && (input.permission === "allow_once" || input.permission === "deny_once");
  }
  const source = input.chat_source;
  if (source && (source.project_id !== decision.project_id || source.channel_id !== decision.channel_id ||
      source.subarea_id !== decision.subarea_id || source.message_id !== decision.source_message_id)) return false;
  if (input.option_index !== undefined && (!question.options?.[input.option_index] ||
      decision.unavailable_option_indices?.includes(input.option_index))) return false;
  if (input.member_id && members?.some(member => member.id === input.member_id && member.status !== "active")) return false;
  if (input.answers?.some(answer => {
    const item = question.items?.find(entry => entry.id === answer.question_id);
    return !item || answer.option_ids?.some(id => !item.options.some(option => option.id === id));
  })) return false;
  return !!(input.text?.trim() || input.answers?.length || input.option_index !== undefined || input.member_id);
}

export function OriginalAnswer({ decision, input, members, inChat, onRetry }: {
  decision: Decision;
  input: AnswerInput;
  members?: Member[];
  inChat?: boolean;
  onRetry: () => void;
}) {
  const question = decision.question;
  const name = members?.find(m => m.id === input.member_id)?.name || input.member_id;
  const summary = answerSummary(input, question);
  const allowed = canRetryAnswer(decision, input, members);
  const chat = input.chat_source && inChat;
  const selected = question.options?.[input.option_index ?? -1];
  return <div className="decision-retry">
    <div className="original-answer">
      {summary && <p>{summary}</p>}
      {name && <p>交给 {name} 接手{input.permanent && "，并转为固定成员"}</p>}
      {selected?.effect === "cancel" && <p>原选择会取消任务。</p>}
    </div>
    {(question.options?.length || question.items?.length) ? <details>
      <summary>查看原选项</summary>
      {question.options?.map((option, index) => <p key={index}>{option.label}
        {option.effect && !["handover", "dismiss", "cancel", "continue_work"].includes(option.effect) && option.effect !== option.label && " · " + option.effect}
      </p>)}
      {question.items?.map(item => <div key={item.id}><strong>{item.text}</strong>
        {item.options.map(option => <p key={option.id}>{[option.label, option.impact, option.recommended_reason].filter(Boolean).join(" · ")}</p>)}
      </div>)}
    </details> : null}
    <p role="status">{!allowed ? "原答复已无法核实，请查看最新事项和已答回执。" :
      chat ? `原答复尚未确认，请回到${decision.subarea_id ? "子区" : "频道"}输入框重试。` : "上次答复尚未确认，重试会原样发送。"}</p>
    {allowed && !chat && <button type="button" className="primary" onClick={onRetry}>重试原答复</button>}
  </div>;
}
