import { expect, it } from "vitest";
import type { Decision, MessageRoute } from "../../api/types";
import { decisionAction, routeText } from "./routeLabels";

const failed = (detail: string) => routeText({ status: "unavailable", detail }, undefined, false, false);
const resolved = (detail: string, extra: Partial<MessageRoute> = {}) =>
  routeText({ status: "resolved", detail, ...extra }, "小周", false, false);

it.each([
  ["频道消息目前无法安排", "当前无法安排这条频道消息。"],
  ["消息涉及的成员、任务或授权已变化，请重新安排", "成员、任务或授权已变化，请核对后重新安排。"],
  ["暂无成员可接话，请先添加成员或检查 Agent，再重新安排", "无人可接话。请添加成员或检查 Agent 后再重新安排。"],
  ["频道有同名成员，请用 @ 选择要回答的成员", "频道里有同名成员，请用 @ 选择接话人。"],
  ["指定成员当前不可用，请重新安排", "指定成员不可用，本次未安排。"],
  ["引用的成员当前不可用，请重新安排", "被引用的成员暂时无法接话。"],
  ["指定的接手成员当前不可用", "指定的接手人不可用，交接未完成。"],
  ["请用 @ 指定两位成员分别完成", "要分别完成，请在输入框用 @ 选两位成员。"],
  ["没有可用成员或人数超出本轮限额，请用 @ 指定成员", "请用 @ 指定可用成员。若人数超过本轮限额，请减少人数。"],
  ["指定的成员未能全部接话，请检查成员状态或重新安排", "有指定成员无法接话，本次分别答复未安排。请检查成员状态。"],
  ["指定成员当前不可用，原消息已保留", "指定成员不可用，原消息已保留。"],
  ["原负责人当前不可用，请检查成员和 Agent，或明确指定接手人", "原负责人不可用。请检查成员和 Agent，或明确指定接手人。"],
  ["服务刚才拒绝了本次安排", "安排未完成 服务刚才拒绝了本次安排"],
  ["", "安排未完成"],
])("原位说明服务已确认的失败，其他说明保留原文 %s", (source, text) => {
  expect(failed(source)).toEqual({ text });
});

it.each([
  ["模型路由暂不可用", "暂时无法自动选人。"],
  ["消息或候选超出模型路由范围", "自动选人无法处理这条消息或候选名单。"],
  ["模型路由多次中断，已重新核对可用成员", "自动选人多次中断，已重新检查可用成员。"],
  ["模型路由超时", "自动选人超时。"],
  ["所选模型不支持本次结构化选人，仍可由默认或指定成员接话", "所选模型不支持本次自动选人。可尝试默认成员或用 @ 指定成员。"],
  ["模型未返回有效路由", "没有得到有效的自动选人结果。"],
])("仅在实际有接话人时才折叠自动选人细节 %s", (source, explanation) => {
  expect(resolved(source, { queue_state: "queued" })).toEqual({ text: "小周 排队中", explanation });
  expect(resolved(source, { queue_state: "settled" })).toEqual({ text: "小周", explanation });
  expect(routeText({ status: "resolved", detail: source }, undefined, false, false)).toEqual({ text: explanation });
  expect(failed(source + "，暂无成员可接话，请先添加成员或检查 Agent，再重新安排")).toEqual({
    text: "无人可接话。请添加成员或检查 Agent 后再重新安排。" + explanation,
  });
});

it("范围变化、不可用的收件人和已处理的补充不会被安排详情替代或重复回执", () => {
  expect(resolved("消息的成员、任务或授权已变化，已重新核对可用成员", { queue_state: "queued" })).toEqual({
    text: "小周 排队中 原范围已变化或无法核实，已重新检查可用成员。",
  });
  expect(resolved("部分指定成员当前不可用")).toEqual({ text: "小周 部分指定成员不可用" });
  expect(resolved("已登记任务安排")).toEqual({ text: "已创建任务" });
  expect(resolved("任务已收到新的输入")).toEqual({ text: "任务已收到补充" });
  expect(resolved("任务已收到新的输入", { work_input_state: "queued" })).toEqual({ text: "补充已排队" });
  expect(resolved("任务已收到新的输入", { work_input_state: "received" })).toEqual({ text: "负责人已收到" });
  expect(resolved("任务已收到新的输入，部分指定成员当前不可用", { work_input_state: "processed", steer_state: "accepted" }))
    .toEqual({ text: "负责人已处理 部分指定成员不可用" });
});

it("负责人已接收的补充不把取消重复唤醒显示为投递停止", () => {
  expect(resolved("任务已收到新的输入", { work_input_state: "received", queue_state: "suppressed" }).text)
    .toBe("负责人已收到");
  expect(resolved("任务已收到新的输入，部分指定成员当前不可用", { work_input_state: "processed", queue_state: "suppressed" }).text)
    .toBe("负责人已处理 部分指定成员不可用");
  expect(resolved("", { work_input_state: "queued", queue_state: "suppressed" }).text).toBe("有投递已停止");
});

it.each([
  ["请选择一位可接手的频道成员", "待答 请选择一位接手人"],
  ["请指名要接手的频道成员", "待答 请指名接手人"],
  ["请指名一位要接手的成员", "待答 请另指名一位接手人"],
  ["请查看任务安排的待决事项", "待你决定 查看任务交接"],
  ["请确认交接安排", "待你决定 查看交接安排"],
  ["请查看任务准备的待决事项", "创建任务前待答 选哪份来源？"],
  ["选哪份来源？", "待答 选哪份来源？"],
  ["请确认需要续办哪个任务", "待答 请确认要续办哪个任务"],
])("待答说明并到可核对的原有入口 %s", (detail, name) => {
  const route = { status: "clarification" as const, detail };
  const question = { status: "open", kind: name.includes("交接") ? "handover" : "clarification", question: { text: "选哪份来源？" } } as Decision;
  const action = decisionAction(route, question);
  expect(action).toBe(name);
  expect(routeText(route, undefined, true, false, action)).toEqual({ text: "" });
  expect(routeText(route, undefined, false, false)).toEqual({ text: "等待用户决定 " + detail });
  expect(decisionAction(route, { ...question, status: "withdrawn" })).toBeUndefined();
});

it("插话未接受时只有入队回执才能显示已排队", () => {
  expect(routeText({ status: "unavailable", steer_state: "rejected" }, undefined, false, false).text).toBe("插话未送达");
  expect(resolved("", { queue_state: "suppressed", steer_state: "rejected" }).text).toBe("插话未送达，后续投递已停止");
  expect(resolved("", { queue_state: "suppressed" }).text).toBe("有投递已停止");
});

it.each([
  ["queued", "queued", "已排到下一轮"],
  ["processing", "queued", "插话未送达，正在转交后续消息"],
  ["awaiting_reconciliation", "queued", "插话未送达，后续投递待核对"],
  ["suppressed", "suppressed", "插话未送达，后续投递已停止"],
  ["settled", "delivered", "插话未送达，成员已收到后续消息"],
  ["settled", "failed", "插话未送达，后续投递失败"],
] as const)("插话回落按队列 %s 和投递结果 %s 显示当前进度", (queue_state, status, expected) => {
  const route: MessageRoute = { status: "resolved", steer_state: "rejected", queue_state,
    delivery_outcomes: [{ recipient_member_id: "worker", status }] };
  expect(routeText(route, "验收", false, false).text).toBe(expected);
});

it("插话回落没有对应的排队证据时不显示已排队", () => {
  expect(resolved("", { steer_state: "rejected" }).text).toBe("插话未送达");
  expect(resolved("", { steer_state: "rejected", queue_state: "settled" }).text).toBe("插话未送达，后续投递结果待核对");
  expect(resolved("", { steer_state: "accepted", delivery_outcomes: [{ recipient_member_id: "worker", status: "steered" }] }).text)
    .toBe("已补充到当前轮");
  expect(routeText({ status: "pending", steer_state: "unknown" }, "验收", false, false).text).toBe("等待确认");
});
