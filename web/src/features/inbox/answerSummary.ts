import { t } from "../../i18n/schedules";
import type { AnswerInput, Decision } from "../../api/types";
import { choiceLabel } from "./OwnerChoices";

export function answerSummary(input: AnswerInput, question?: Decision["question"]) {
  const lines: string[] = [];
  if (input.permission === "allow_once" || input.permission === "deny_once") lines.push(input.permission === "allow_once" ? t("仅允许本次") : t("拒绝本次"));
  if (typeof input.option_index === "number") {
    lines.push((question && choiceLabel(question, input.option_index)) ?? t("原选项 {0}", input.option_index + 1));
  }
  if (Array.isArray(input.answers)) {
    for (const answer of input.answers) {
      const item = question?.items?.find(entry => entry.id === answer?.question_id);
      const labels = Array.isArray(answer?.option_ids) ? answer.option_ids.map(id =>
        item?.options.find(option => option.id === id)?.label ?? id) : [];
      lines.push([item?.text ?? answer?.question_id, labels.join(t("、")), answer?.text].filter(Boolean).join(" "));
    }
  }
  if (typeof input.text === "string" && input.text) lines.push(input.text);
  return lines.join("\n");
}
