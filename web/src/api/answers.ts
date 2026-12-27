import { validId } from "./directChats";
import type { AnswerInput, Decision, DirectChat, DirectDecision, QuestionAnswer } from "./types";

export const getAnswerPath = (id: string) => `/api/v1/me/decisions/${encodeURIComponent(id)}/answer`;

export type DirectAnswerOrigin = Pick<DirectDecision, "bot_id" | "project_id" | "author_turn_id">;

export function sameDirectOrigin(item: Decision | DirectAnswerOrigin, origin: DirectAnswerOrigin) {
  return "bot_id" in item && item.author_turn_id === origin.author_turn_id &&
    item.bot_id === origin.bot_id && item.project_id === origin.project_id;
}

function validPermission({ question }: DirectDecision) {
  if (!question.permission) return true;
  const choices = question.options;
  return question.permission === true && !question.items?.length && choices?.length === 2 &&
    choices[0]?.label === "拒绝本次" && choices[0].effect === "deny_once" && !choices[0].member_id &&
    choices[1]?.label === "仅允许本次" && choices[1].effect === "allow_once" && !choices[1].member_id;
}

function isDirectQuestion(item: Decision): item is DirectDecision {
  return item?.relay === "direct_chat" && item.kind === "decision" && item.question?.action === "native_reply" &&
    validId(item.id) && validId(item.direct_chat_id) && validId(item.bot_id) && validId(item.source_message_id) && validId(item.author_turn_id) &&
    validPermission(item) && Number.isSafeInteger(item.version) && item.version > 0 && !item.channel_id && !item.subarea_id && !item.task_id &&
    !item.author_member_id && !item.owner_member_id && typeof item.question.text === "string" && !!item.question.text.trim();
}

function hasReceipt(item: DirectDecision) {
  const state = item.native_reply_state;
  const progress = item.answer_progress === "saved" ? state === undefined || state === "sending" :
    (item.answer_progress === "received" || item.answer_progress === "resumed") && state === item.answer_progress;
  const index = item.answer_option_index;
  if (item.question.permission) {
    if (item.question.facts || item.answers?.length || index !== 0 && index !== 1 || item.answer_text !== item.question.options?.[index]?.label) return false;
  } else if (index !== undefined) return false;
  return validId(item.answer_id) && validId(item.answer_message_id) && item.answer_message_id !== item.source_message_id &&
    typeof item.answered_at === "string" && Number.isFinite(Date.parse(item.answered_at)) && progress &&
    typeof item.answer_text === "string" && !!item.answer_text.trim();
}

export function inQuestionChat(item: Decision, chat?: DirectChat): item is DirectDecision {
  return !!chat && isDirectQuestion(item) && item.direct_chat_id === chat.id &&
    item.bot_id === chat.bot_id && item.project_id === (chat.project_id ?? "") &&
    (item.status === "open" ? !chat.read_only : item.status === "withdrawn" || item.status === "answered" && hasReceipt(item));
}

export function sameAnswerSource(decision: Decision, input: AnswerInput) {
  const source = input.direct_source;
  if (decision.relay !== "direct_chat") return source === undefined;
  return isDirectQuestion(decision) && !input.chat_source && source?.direct_chat_id === decision.direct_chat_id &&
    source.message_id === decision.source_message_id;
}

export function validDirectAnswer(input: AnswerInput) {
  const source = input.direct_source;
  if (!validId(source?.direct_chat_id) || !validId(source?.message_id) || Object.keys(source).length !== 2 ||
      !Number.isSafeInteger(input.version) || input.version < 1 || Object.keys(input).length !== 3) return false;
  if (input.permission !== undefined) return input.permission === "allow_once" || input.permission === "deny_once";
  if (input.text !== undefined) return typeof input.text === "string" && !!input.text.trim();
  return Array.isArray(input.answers) && input.answers.length > 0 && input.answers.every(answer =>
    typeof answer?.question_id === "string" && !!answer.question_id && Object.keys(answer).every(key => ["question_id", "option_ids", "text"].includes(key)) &&
    (answer.text === undefined || typeof answer.text === "string") &&
    (answer.option_ids === undefined || Array.isArray(answer.option_ids) && answer.option_ids.every(id => typeof id === "string")) &&
    !!(answer.option_ids?.length || answer.text?.trim()));
}

function normalizedAnswers(item: DirectDecision, input: QuestionAnswer[]) {
  const items = item.question.items;
  if (!items?.length || items.length !== input.length) return;
  const lines: string[] = [];
  const answers: QuestionAnswer[] = [];
  for (const part of items) {
    const answer = input.find(value => value.question_id === part.id);
    if (!answer) return;
    const ids = answer.option_ids ?? [];
    const choices = part.options.filter(option => ids.includes(option.id));
    if (choices.length !== ids.length || part.kind !== "multiple" && ids.length > 1) return;
    const text = answer.text?.trim() || "";
    const labels = choices.map(option => option.label);
    if (text) labels.push(text);
    answers.push({ question_id: part.id, option_ids: choices.map(option => option.id), text });
    lines.push(part.text + " " + labels.join("，"));
  }
  return { answers, text: lines.join("\n") };
}

export function matchesDirectAnswer(item: DirectDecision, input: AnswerInput) {
  if (!sameAnswerSource(item, input) || item.version !== input.version || !validDirectAnswer(input)) return false;
  if (item.question.permission) return !!input.permission;
  return !!input.text || !!(input.answers && normalizedAnswers(item, input.answers));
}

function confirmedDirectAnswer(receipt: DirectDecision, input: AnswerInput) {
  if (!hasReceipt(receipt) || !matchesDirectAnswer(receipt, input)) return false;
  if (input.permission) return receipt.answer_option_index === (input.permission === "allow_once" ? 1 : 0);
  if (!input.answers) return !receipt.answers?.length && receipt.answer_text === input.text?.trim();
  const expected = normalizedAnswers(receipt, input.answers);
  return !!expected && receipt.answer_text === expected.text && expected.answers.length === receipt.answers?.length &&
    expected.answers.every((answer, index) => {
      const actual = receipt.answers?.[index];
      return actual?.question_id === answer.question_id && (actual.text ?? "") === answer.text &&
        JSON.stringify(actual.option_ids ?? []) === JSON.stringify(answer.option_ids);
    });
}

export function confirmedAnswer(url: string, input: AnswerInput, result: unknown, original?: Decision): result is Decision {
  const receipt = result as Decision | undefined;
  if (receipt?.status !== "answered" || !receipt.id || getAnswerPath(receipt.id) !== url || receipt.version !== input?.version) return false;
  if (input.direct_source || receipt.relay === "direct_chat") {
    if (!isDirectQuestion(receipt) || !confirmedDirectAnswer(receipt, input)) return false;
    return !original || isDirectQuestion(original) && sameAnswerSource(original, input) && receipt.id === original.id &&
      receipt.version === original.version && sameDirectOrigin(receipt, original) &&
      receipt.question.text === original.question.text && !!receipt.question.permission === !!original.question.permission &&
      JSON.stringify(receipt.question.items) === JSON.stringify(original.question.items);
  }
  const source = input.chat_source;
  return !source || receipt.project_id === source.project_id && receipt.channel_id === source.channel_id &&
    receipt.subarea_id === source.subarea_id && receipt.source_message_id === source.message_id;
}
