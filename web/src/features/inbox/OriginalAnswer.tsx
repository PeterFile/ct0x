import { t } from "../../i18n/schedules";
import type { AnswerInput, Decision, Member } from "../../api/types";
import { matchesDirectAnswer } from "../../api/answers";
import { Disclosure } from "../../ui/Accordion";
import { answerSummary } from "./answerSummary";
import { validHandover } from "./Handover";
import { Button } from "../../ui/Button";
import { choiceLabel, validOwnerChoice } from "./OwnerChoices";

export function canRetryAnswer(decision: Decision, input: AnswerInput, members?: Member[]) {
  if (decision.status !== "open" || input.version !== decision.version ||
      (decision.expires_at && !(Date.parse(decision.expires_at) > Date.now()))) return false;
  const { question } = decision;
  if (decision.relay === "direct_chat") return matchesDirectAnswer(decision, input) &&
    (!question.permission || !!question.facts?.trim());
  if (input.direct_source !== undefined) return false;
  if (decision.kind === "handover") return validHandover(decision, input, members);
  if (question.action === "choose_owner") return validOwnerChoice(decision, input, members) &&
    (input.text === undefined || typeof input.text === "string");
  if (input.permission !== undefined || question.permission) {
    return !!question.permission && question.action === "native_reply" && !!question.facts?.trim() &&
      (input.permission === "allow_once" || input.permission === "deny_once") &&
      !input.chat_source && !input.text && !input.answers && input.option_index === undefined && !input.member_id && !input.permanent;
  }
  if (input.text !== undefined && typeof input.text !== "string") return false;
  const source = input.chat_source;
  if (source) return decision.kind === "decision" && !!decision.owner_member_id && (!question.action || question.action === "native_reply") &&
    source.project_id === decision.project_id && source.channel_id === decision.channel_id && source.message_id === decision.source_message_id &&
    (!source.subarea_id || source.subarea_id === decision.subarea_id) && !!input.text?.trim() &&
    !input.answers && input.option_index === undefined && !input.member_id && !input.permanent;
  if (input.option_index !== undefined && (!Number.isInteger(input.option_index) || !question.options?.[input.option_index] ||
      decision.unavailable_option_indices?.includes(input.option_index))) return false;
  if (input.member_id && members?.some(member => member.id === input.member_id && member.status !== "active")) return false;
  if (input.answers !== undefined && (!Array.isArray(input.answers) || input.answers.some(answer => {
    if (!answer || (answer.text !== undefined && typeof answer.text !== "string")) return true;
    const item = question.items?.find(entry => entry.id === answer.question_id);
    return !item || (answer.option_ids !== undefined && (!Array.isArray(answer.option_ids) ||
      answer.option_ids.some(id => !item.options.some(option => option.id === id))));
  }))) return false;
  return !!(input.text?.trim() || input.answers?.length || input.option_index !== undefined || input.member_id);
}

export function OriginalAnswer({ decision, input, members, inChat, onRetry }: {
  decision: Decision;
  input: AnswerInput;
  members?: Member[];
  inChat?: boolean;
  onRetry?: () => void;
}) {
  const question = decision.question;
  const name = typeof input.member_id === "string" && (members?.find(m => m.id === input.member_id)?.name || input.member_id);
  const summary = answerSummary(input, question);
  const allowed = !!onRetry && canRetryAnswer(decision, input, members);
  const chat = input.chat_source && inChat;
  const selected = question.options?.[input.option_index ?? -1];
  return <div className="decision-retry">
    <div className="original-answer">
      {summary && <p>{summary}</p>}
      {name && question.action !== "choose_owner" && <p>{input.permanent ? t("交给 {0} 接手，并转为固定成员", name) : t("交给 {0} 接手", name)}</p>}
      {question.action === "choose_owner" && selected?.effect === "assign" && <p>{t("原选择会分派任务。")}</p>}
      {selected?.effect === "cancel" && <p>{t("原选择会取消任务。")}</p>}
    </div>
    {(question.options?.length || question.items?.length) ? <Disclosure label={t("查看原选项")}>
      {question.options?.map((option, index) => <p key={index}>{choiceLabel(question, index)}
        {option.effect && !(question.action === "choose_owner" && option.effect === "assign") &&
          !["handover", "dismiss", "cancel", "continue_work"].includes(option.effect) && option.effect !== option.label && " " + option.effect}
      </p>)}
      {question.items?.map(item => <div key={item.id}><strong>{item.text}</strong>
        {item.options.map(option => <p key={option.id}>{[option.label, option.impact, option.recommended_reason].filter(Boolean).join(" ")}</p>)}
      </div>)}
    </Disclosure> : null}
    <p role="status">{!allowed ? t("原答复已无法核实，请查看最新事项和已答回执。") :
      chat ? input.chat_source?.subarea_id ? t("原答复尚未确认，请回到子区输入框重试。") :
        t("原答复尚未确认，请回到频道输入框重试。") : t("上次答复尚未确认，重试会原样发送。")}</p>
    {allowed && !chat && <Button type="button" variant="primary" onClick={onRetry}>{t("重试原答复")}</Button>}
  </div>;
}
