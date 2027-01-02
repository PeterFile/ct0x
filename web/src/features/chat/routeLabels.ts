import { createElement, Fragment, type ReactElement } from "react";
import { t } from "../../i18n/chat";
import type { Decision, MessageRoute } from "../../api/types";
import { ownerPrompt } from "../inbox/OwnerChoices";

const noRecipient = "暂无成员可接话，请先添加成员或检查 Agent，再重新安排";
const missingSome = "部分指定成员当前不可用";
const inputRecorded = "任务已收到新的输入";
const scopeChanged = "消息的成员、任务或授权已变化，已重新核对可用成员";

const failures = new Map([
  ["频道消息目前无法安排", () => t("当前无法安排这条频道消息。")],
  ["消息涉及的成员、任务或授权已变化，请重新安排", () => t("成员、任务或授权已变化，请核对后重新安排。")],
  [noRecipient, () => t("无人可接话。请添加成员或检查 Agent 后再重新安排。")],
  ["频道有同名成员，请用 @ 选择要回答的成员", () => t("频道里有同名成员，请用 @ 选择接话人。")],
  ["指定成员当前不可用，请重新安排", () => t("指定成员不可用，本次未安排。")],
  ["引用的成员当前不可用，请重新安排", () => t("被引用的成员暂时无法接话。")],
  ["指定的接手成员当前不可用", () => t("指定的接手人不可用，交接未完成。")],
  ["请用 @ 指定两位成员分别完成", () => t("要分别完成，请在输入框用 @ 选两位成员。")],
  ["没有可用成员或人数超出本轮限额，请用 @ 指定成员", () => t("请用 @ 指定可用成员。若人数超过本轮限额，请减少人数。")],
  ["指定的成员未能全部接话，请检查成员状态或重新安排", () => t("有指定成员无法接话，本次分别答复未安排。请检查成员状态。")],
  ["指定成员当前不可用，原消息已保留", () => t("指定成员不可用，原消息已保留。")],
  ["原负责人当前不可用，请检查成员和 Agent，或明确指定接手人", () => t("原负责人不可用。请检查成员和 Agent，或明确指定接手人。")],
]);

const selection = new Map([
  ["模型路由暂不可用", () => t("暂时无法自动选人。")],
  ["消息或候选超出模型路由范围", () => t("自动选人无法处理这条消息或候选名单。")],
  ["模型路由多次中断，已重新核对可用成员", () => t("自动选人多次中断，已重新检查可用成员。")],
  [scopeChanged, () => t("原范围已变化或无法核实，已重新检查可用成员。")],
  ["模型路由超时", () => t("自动选人超时。")],
  ["所选模型不支持本次结构化选人，仍可由默认或指定成员接话", () => t("所选模型不支持本次自动选人。可尝试默认成员或用 @ 指定成员。")],
  ["模型未返回有效路由", () => t("没有得到有效的自动选人结果。")],
]);

const pending = new Map([
  ["请选择一位可接手的频道成员", () => t("待答 请选择一位接手人")],
  ["请指名要接手的频道成员", () => t("待答 请指名接手人")],
  ["请指名一位要接手的成员", () => t("待答 请另指名一位接手人")],
  ["请查看任务安排的待决事项", () => t("待你决定 查看任务交接")],
  ["请确认交接安排", () => t("待你决定 查看交接安排")],
  ["请查看续办任务的待决事项", () => t("待你决定 查看续办要求")],
  ["请确认需要续办哪个任务", () => t("待答 请确认要续办哪个任务")],
]);

export function decisionAction(route: MessageRoute | undefined, decision: Decision) {
  if (route?.status !== "clarification" || decision.status !== "open") return;
  const detail = route.detail?.trim() ?? "";
  const title = ownerPrompt(decision.question).trim();
  if (detail === "请查看任务准备的待决事项") return title ? t("创建任务前待答 ") + title : t("创建任务前待答");
  if ((detail === "请查看任务安排的待决事项" || detail === "请确认交接安排") && decision.kind !== "handover") return;
  if (pending.has(detail)) return pending.get(detail)?.();
  if (title && (!detail || detail === decision.question.text.trim() || detail === "等待用户决定")) return t("待答 ") + title;
}

const steerLabels = {
  pending: "正在补充到当前轮",
  sending: "正在补充到当前轮",
  accepted: "已补充到当前轮",
  unknown: "等待确认",
} as const;

type Label = string | ReactElement;

function join(...parts: (Label | undefined)[]) {
  const labels = [...new Set(parts.filter(Boolean))];
  if (labels.every(label => typeof label === "string")) return labels.join(" ");
  return createElement(Fragment, null, ...labels.flatMap((label, index) => index ? [" ", label] : [label]));
}

function rejectedSteer(route: MessageRoute) {
  const outcome = route.delivery_outcomes?.[0]?.status;
  if (outcome === "suppressed" || route.queue_state === "suppressed") return t("插话未送达，后续投递已停止");
  if (outcome === "failed") return t("插话未送达，后续投递失败");
  if (outcome === "delivered") return t("插话未送达，成员已收到后续消息");
  if (route.status === "unavailable") return t("插话未送达");
  if (route.queue_state === "awaiting_reconciliation") return t("插话未送达，后续投递待核对");
  if (route.queue_state === "settled") return t("插话未送达，后续投递结果待核对");
  if (route.queue_state === "processing") return t("插话未送达，正在转交后续消息");
  if (route.queue_state === "queued" || outcome === "queued") return t("已排到下一轮");
  return t("插话未送达");
}

export function routeDelivery(route: MessageRoute) {
  const { queue_state: queue, delivery_outcomes: outcomes, recipient_member_ids: recipients } = route;
  const received = (route.work_input_state === "processed" || route.work_input_state === "received") &&
    queue === "suppressed" && route.status === "resolved" && route.steer_state !== "rejected";
  const ownerOnly = received && recipients?.length === 1 && outcomes?.length === 1 &&
    outcomes[0].status === "suppressed" && outcomes[0].recipient_member_id === recipients[0];
  return {
    queue: received ? undefined : queue,
    outcomes: ownerOnly ? undefined : outcomes?.filter(item => item.status !== "delivered"),
  };
}

export function routeText(route: MessageRoute, names: Label | undefined, hasDecision: boolean, recovery: boolean, action?: string) {
  const detail = route.detail?.trim() ?? "";
  if (route.steer_state === "rejected") return { text: join(rejectedSteer(route), detail) };
  const input = route.work_input_state && { queued: t("补充已排队"), received: t("负责人已收到"), processed: t("负责人已处理") }[route.work_input_state];
  const primary = input || route.steer_state && t(steerLabels[route.steer_state]);
  if (route.status === "unavailable") {
    const suffix = "，" + noRecipient;
    if (detail.endsWith(suffix)) {
      const cause = detail.slice(0, -suffix.length);
      return { text: join(primary, t("无人可接话。请添加成员或检查 Agent 后再重新安排。{0}", selection.get(cause)?.() ?? cause)) };
    }
    return { text: join(primary, failures.get(detail)?.() ?? join(primary ? undefined : t("安排未完成"), detail)) };
  }
  if (route.status === "clarification") {
    const note = action || hasDecision && detail === "等待用户决定" ? undefined :
      detail === "等待用户决定" ? t("等待用户决定") : detail;
    return { text: join(primary || (!hasDecision ? t("等待用户决定") : undefined), note) };
  }
  const { queue } = routeDelivery(route);
  if (queue === "suppressed") return { text: t("有投递已停止") };
  const queued = queue === "queued";
  const review = queue === "awaiting_reconciliation" && !recovery;
  const label = primary || (queued ? join(names, t("排队中")) : review ? t("等待确认结果") : undefined);
  if (route.status === "resolved") {
    if (detail === inputRecorded || detail === inputRecorded + "，" + missingSome) {
      return { text: join(input || t("任务已收到补充"), input ? undefined : label, detail === inputRecorded ? undefined : t("部分指定成员不可用")) };
    }
    if (detail === "已登记任务安排") return { text: join(t("已创建任务"), label) };
    const reason = selection.get(detail)?.();
    if (reason || detail === missingSome) {
      const result = !queued && !primary ? join(names, label) : label;
      if (reason && names && detail !== scopeChanged) return { text: result, explanation: reason };
      return { text: join(result, reason ?? t("部分指定成员不可用")) };
    }
  }
  return { text: join(label, detail) };
}
