import type { BotModel, ExecutorSwitchInput, ExecutorSwitchReceipt } from "./types";

export function validModel(model?: BotModel): model is BotModel {
  return typeof model?.provider_id === "string" && !!model.provider_id.trim() &&
    (model.model === undefined || typeof model.model === "string") &&
    (model.thinking_level === undefined || typeof model.thinking_level === "string");
}

export function sameModel(a: BotModel, b: BotModel) {
  return a.provider_id === b.provider_id && (a.model ?? "") === (b.model ?? "") &&
    (a.thinking_level ?? "") === (b.thinking_level ?? "");
}

const expected = { wait: "waiting", force: "stopping", cancel: "cancelled" } as const;

export function matchesExecutorSwitch(input: ExecutorSwitchInput, receipt: ExecutorSwitchReceipt) {
  return !!input?.turn_id && typeof receipt?.id === "string" && !!receipt.id.trim() &&
    receipt.turn_id === input.turn_id && receipt.status === expected[input.action] && validModel(receipt.target) &&
    (input.target ? sameModel(input.target, receipt.target) : receipt.id === input.switch_id);
}
