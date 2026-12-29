import { t } from "../../i18n/schedules";
import { useId } from "react";
import type { AnswerInput, Decision, DecisionQuestion, Member } from "../../api/types";

export function ownerPrompt(question: DecisionQuestion) {
  if (question.action === "choose_owner" && question.text === "没有可用的负责人，请检查成员和 Agent。" &&
      !question.options?.some(option => option.effect === "assign")) return t("没有可用的负责人，请检查频道成员和 Agent。");
  return question.text;
}

export function choiceLabel(question: DecisionQuestion, index: number) {
  const option = question.options?.[index];
  if (!option || question.action !== "choose_owner" || !option.member_id) return option?.label;
  const matches = question.options?.filter(item => item.label === option.label) ?? [];
  if (matches.length < 2) return option.label;
  const id = option.member_id;
  const short = id.slice(-6);
  return option.label + " " + (matches.some(other => other !== option && other.member_id?.endsWith(short)) ? id : short);
}

export function validOwnerChoice(decision: Decision, input: AnswerInput, members?: Member[]) {
  const index = input.option_index;
  if (index === undefined || !Number.isInteger(index) || decision.unavailable_option_indices?.includes(index) ||
      input.chat_source || input.answers || input.permission || input.permanent) return false;
  const option = decision.question.options?.[index];
  if (option?.effect === "dismiss") return !input.member_id;
  return option?.effect === "assign" && !!option.member_id && (!input.member_id || input.member_id === option.member_id) &&
    !members?.some(member => member.id === option.member_id && member.status !== "active");
}

export function RequestedWork({ question }: { question: DecisionQuestion }) {
  const task = question.requested_task;
  const lines = [...new Set([question.facts, task?.description, task?.requirement].filter(text => text && text !== task?.title))];
  const summary = task?.title && lines.some(text => text?.split("\n").includes("目标摘要：" + task.title));
  if (!task?.title && !lines.length) return null;
  return <div className="owner-context">
    {task?.title && !summary && <p><span>{t("拟办工作")}</span> {task.title}</p>}
    {lines.map((text, index) => <p key={index} className="decision-facts">{text}</p>)}
  </div>;
}

export function OwnerChoices({ decision, members, selected, onSelect, failure }: {
  decision: Decision; members?: Member[]; selected: number; onSelect?: (index: number) => void; failure?: string;
}) {
  const hint = useId();
  const question = decision.question;
  const choices = question.options?.flatMap((option, index) =>
    validOwnerChoice(decision, { option_index: index, version: decision.version }, members) ? [{ option, index }] : []) ?? [];
  const hasWorker = choices.some(({ option }) => option.effect === "assign");
  const stale = selected >= 0 && !choices.some(choice => choice.index === selected);
  return <fieldset disabled={!onSelect} aria-label={ownerPrompt(question)} className="owner-choices">
    <legend className="sr-only">{t("负责人或继续讨论")}</legend>
    {failure ? <p role="alert">{failure}</p> : stale ? <p role="alert">{t("原选择已不可用，请重新选择。")}</p> :
      !hasWorker && question.options?.some(option => option.effect === "assign") &&
      <p role="alert">{t("原候选成员已不可用，请核对频道成员和 Agent。")}</p>}
    {hasWorker && <p id={hint}>{t("选定成员并发送答复后，将分派任务。")}</p>}
    {choices.map(({ option, index }) => <label key={index} className="decision-option">
      <input type="radio" name="option" checked={selected === index} aria-describedby={option.effect === "assign" ? hint : undefined}
        onChange={() => onSelect?.(index)} />
      <span>{choiceLabel(question, index)}{question.recommended === index && <strong>{t("（建议）")}</strong>}
        {option.effect === "dismiss" && option.label !== "继续讨论" && <small>{t("继续讨论")}</small>}
      </span>
    </label>)}
  </fieldset>;
}
