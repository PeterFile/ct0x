import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { App } from "../../App";
import type { Member, Message, Scope } from "../../api/types";
import type { ApiRequest } from "./shared";

const scope: Scope = { project_id: "project", channel_id: "channel" };
const project = "/api/v1/projects/project";
const channel = project + "/channels/channel";
const path = project + "/project-experiences";
const list = path + "?channel_id=channel";
const receipts = "/api/v1/me/pending-decisions?status=answered&project_id=project&channel_id=channel&limit=100";
const empty = { items: [], next_cursor: "" };
const time = "2026-11-29T12:00:00Z";
const member: Member = { id: "worker", name: "接手成员", status: "active", project_id: "project",
  channel_id: "channel", created_at: time, join_kind: "manual" };
const source: Message = { ...scope, id: "original", sequence: 1, sender_id: "author", source_kind: "member", content: "旧版导出从这一行开始", created_at: time };
const confirmed: Message = { ...scope, id: "confirm", sequence: 3, sender_id: "user", source_kind: "local_user_chat", content: "确认继续用旧版导出", created_at: time };
const retirement: Message = { ...confirmed, id: "retire", sequence: 6, content: "决定停用旧导出器" };
const startNotice: Message = { ...confirmed, id: "start", sequence: 5, source_kind: "local_user_policy", content: "开始执行任务：核对导出" };
const approval: Message = { ...confirmed, id: "approval", sequence: 4, source_kind: "local_user_policy", reply_to_message_id: source.id, content: "同意保留旧版导出器" };
const retirementAnswer: Message = { ...approval, id: "retirement-answer", sequence: 7, reply_to_message_id: "retirement-question", content: "同意停用旧版导出器" };
const item = {
  id: "experience", project_id: "project", channel_id: "channel",
  problem: "导出问题", decision: "使用旧版导出器", component: "CSV", applicable_version: "v1",
  original_message_id: source.id, confirmation_message_id: confirmed.id, confirmed_at: time, selected_at: time,
};

function libraryRequest(routes: Record<string, unknown>) {
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    const route = routes[(options?.method ?? "GET") + " " + endpoint];
    return typeof route === "function" ? route(options) : route ?? empty;
  });
  return request;
}

function decisionReceipt(message: Message) {
  return {
    ...scope, id: `decision-${message.id}`, status: "answered", answer_message_id: message.id,
    source_message_id: message.reply_to_message_id, answer_text: message.content,
  };
}

it("从频道内可见原话选择经验来源，并跨页保留已选消息", async () => {
  const history = channel + "/history";
  const wrongProject = { ...confirmed, id: "wrong-project", content: "另一个项目的原话", project_id: "other-project" };
  const wrongChannel = { ...confirmed, id: "wrong-channel", content: "另一个频道的原话", channel_id: "other-channel" };
  const wrongAnswer = { ...approval, id: "wrong-answer", content: "回执指向另一条答复" };
  const wrongReply = { ...approval, id: "wrong-reply", content: "引用与回执不同" };
  const wrongText = { ...approval, id: "wrong-text", content: "正文与回执不同" };
  const wrongScope = { ...approval, id: "wrong-scope", content: "回执来自其他频道" };
  const request = libraryRequest({
    ["GET " + list]: empty,
    ["GET " + history]: { items: [startNotice, approval, confirmed, wrongProject, wrongChannel, wrongAnswer, wrongReply, wrongText, wrongScope], next_cursor: "3" },
    ["GET " + history + "?before=3"]: { ...empty, items: [source] },
    ["GET " + receipts]: { next_cursor: "older-receipts", items: [
      { ...decisionReceipt(wrongAnswer), answer_message_id: "other-answer" },
      { ...decisionReceipt(wrongReply), source_message_id: "other-question" },
      { ...decisionReceipt(wrongText), answer_text: "另一段正文" },
      { ...decisionReceipt(wrongScope), channel_id: "target" },
    ] },
    ["GET " + receipts + "&before=older-receipts"]: { ...empty, items: [decisionReceipt(approval)] },
    ["POST " + path]: { ...item, confirmation_message_id: approval.id },
  });
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request as ApiRequest} />);
  fireEvent.click(screen.getByRole("button", { name: "新建经验" }));
  fireEvent.change(screen.getByLabelText("问题"), { target: { value: item.problem } });
  fireEvent.change(screen.getByLabelText("确认的结论"), { target: { value: item.decision } });
  fireEvent.change(screen.getByLabelText("适用组件"), { target: { value: item.component } });
  fireEvent.change(screen.getByLabelText("适用版本"), { target: { value: item.applicable_version } });
  const original = screen.getByLabelText("原始消息");
  fireEvent.click(screen.getByRole("button", { name: "添加确认消息（选填）" }));
  const confirmation = screen.getByLabelText("确认消息");
  await within(confirmation).findByRole("option", { name: /确认继续用旧版导出/ });
  expect(within(confirmation).queryByRole("option", { name: /开始执行任务/ })).toBeNull();
  expect(within(original).queryByRole("option", { name: /开始执行任务/ })).toBeNull();
  confirmation.focus();
  await within(confirmation).findByRole("option", { name: /同意保留旧版导出器/ });
  for (const message of [wrongAnswer, wrongReply, wrongText, wrongScope]) {
    expect(within(confirmation).queryByRole("option", { name: `你 ${message.content}` })).toBeNull();
  }
  for (const message of [wrongProject, wrongChannel]) {
    expect.soft(within(original).queryByRole("option", { name: `你 ${message.content}` })).toBeNull();
    expect.soft(within(confirmation).queryByRole("option", { name: `你 ${message.content}` })).toBeNull();
  }
  expect(confirmation).toHaveFocus();
  fireEvent.change(confirmation, { target: { value: approval.id } });
  fireEvent.click(screen.getByRole("button", { name: "下一页消息" }));
  await within(original).findByRole("option", { name: /旧版导出从这一行开始/ });
  fireEvent.change(original, { target: { value: source.id } });
  expect(confirmation).toHaveValue(approval.id);
  fireEvent.click(screen.getByRole("button", { name: "保存项目经验" }));
  await screen.findByText("项目经验已保存。");
  expect(request).toHaveBeenCalledWith(path, { method: "POST", body: expect.objectContaining({
    channel_id: scope.channel_id, original_message_id: source.id, confirmation_message_id: approval.id,
  }) });
  expect(screen.queryByLabelText(/消息 ID|成果 ID|任务 ID/)).toBeNull();
});

it("按消息所在位置翻页，跨区选原话和确认时保留来源", async () => {
  const area = { ...scope, id: "archive", title: "旧版核对" };
  const original = { ...source, subarea_id: area.id };
  const another = { ...confirmed, id: "another", subarea_id: "other", content: "其他子区的决定" };
  const request = libraryRequest({
    ["GET " + channel + "/tasks?limit=100"]: { ...empty, items: [area, { ...area, id: "external", channel_id: "external", title: "其他频道" }] },
    ["GET " + channel + "/history"]: { ...empty, items: [confirmed, another] },
    ["GET " + channel + "/history?subarea_id=archive"]: { items: [another], next_cursor: "3" },
    ["GET " + channel + "/history?subarea_id=archive&before=3"]: { ...empty, items: [original] },
  });
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request as ApiRequest} />);
  fireEvent.click(screen.getByRole("button", { name: "新建经验" }));
  const location = screen.getByLabelText("消息位置");
  await within(location).findByRole("option", { name: /旧版核对/ });
  expect(within(location).queryByRole("option", { name: /其他频道/ })).toBeNull();
  const message = screen.getByLabelText("原始消息");
  fireEvent.click(screen.getByRole("button", { name: "添加确认消息（选填）" }));
  const confirmation = screen.getByLabelText("确认消息");
  await within(confirmation).findByRole("option", { name: /确认继续用旧版导出/ });
  expect(within(message).queryByRole("option", { name: /其他子区/ })).toBeNull();
  fireEvent.change(confirmation, { target: { value: confirmed.id } });
  fireEvent.change(location, { target: { value: area.id } });
  fireEvent.click(await screen.findByRole("button", { name: "下一页消息" }));
  await within(message).findByRole("option", { name: /旧版导出从这一行开始/ });
  fireEvent.change(message, { target: { value: original.id } });
  expect(confirmation).toHaveValue(confirmed.id);
  expect(confirmation).toHaveDisplayValue(/主频道.*确认继续用旧版导出/);
  fireEvent.change(location, { target: { value: "" } });
  expect(message).toHaveValue(original.id);
  expect(message).toHaveDisplayValue(/旧版核对.*旧版导出从这一行开始/);
  expect(screen.queryByRole("button", { name: "回到消息首页" })).toBeNull();
});

it("只缩短已选消息的节选，保留原文空格换行并在改选后收起", async () => {
  const text = "原来约定的格式\n  继续按第一版导出，保留原话与空格。" + "关键信息".repeat(28);
  const request = libraryRequest({
    ["GET " + channel + "/history"]: { ...empty, items: [{ ...source, content: text }, confirmed] },
  });
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request as ApiRequest} />);
  fireEvent.click(screen.getByRole("button", { name: "新建经验" }));
  const original = screen.getByLabelText("原始消息");
  const choice = await within(original).findByRole("option", { name: /原来约定的格式/ });
  expect(choice.textContent!.length).toBeGreaterThan(110);
  fireEvent.change(original, { target: { value: source.id } });
  expect(choice.textContent!.length).toBeLessThan(40);
  fireEvent.click(screen.getByText("主频道 核对原文"));
  expect(document.querySelector(".experience-source-text")?.textContent).toBe(text);
  expect(original).toHaveValue(source.id);
  fireEvent.change(original, { target: { value: confirmed.id } });
  const next = screen.getByText(confirmed.content, { selector: "p" });
  expect(next).not.toBeVisible();
  fireEvent.click(screen.getByText("主频道 核对原文"));
  expect(next).toBeVisible();
});

it("选择停用决定和任务报告，按原编号打开报告并跳转到三条来源原话", async () => {
  const options = { task_id: "task", report_id: "report" };
  const report = { ...scope, id: "report", task_id: "task", report: "兼容报告", created_at: time };
  const retired = { ...item, retired_at: time, retirement: { retirement_message_id: retirementAnswer.id, replacement_version: "v2", ...options } };
  const task = channel + "/tasks/task";
  const movedIn = { ...retirement, id: "moved-in", content: "另一个频道的停用决定", channel_id: "target" };
  let saved = item;
  const request = libraryRequest({
    ["GET " + list]: () => ({ ...empty, items: [saved] }),
    ["GET " + channel + "/history"]: { ...empty, items: [source, startNotice, retirement, retirementAnswer, movedIn] },
    ["GET " + receipts]: { ...empty, items: [decisionReceipt(retirementAnswer)] },
    ["GET " + channel + "/tasks"]: { ...empty, items: [{ ...scope, id: "task", title: "兼容修复" }] },
    ["GET " + task + "/reports"]: { ...empty, items: [report,
      { ...report, id: "other", task_id: "foreign", report: "其他任务报告" },
      { ...report, id: "outside", channel_id: "outside", report: "其他频道报告" }] },
    ["GET " + task + "/reports/report"]: report,
    ["POST " + path + "/experience/retire"]: () => (saved = retired),
  });
  const onMessageJump = vi.fn();
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request as ApiRequest} {...{ onMessageJump }} />);
  fireEvent.click(await screen.findByRole("button", { name: /导出问题/ }));
  fireEvent.click(screen.getByText("停用经验", { selector: "summary" }));
  const decision = screen.getByLabelText("停用决定消息");
  await within(decision).findByRole("option", { name: /决定停用旧导出器/ });
  expect.soft(within(decision).queryByRole("option", { name: /另一个频道的停用决定/ })).toBeNull();
  expect(within(decision).queryByRole("option", { name: /开始执行任务/ })).toBeNull();
  expect(within(decision).queryByRole("option", { name: /旧版导出从这一行开始/ })).toBeNull();
  await within(decision).findByRole("option", { name: /同意停用旧版导出器/ });
  fireEvent.change(decision, { target: { value: retirementAnswer.id } });
  expect(decision).toHaveValue(retirementAnswer.id);
  fireEvent.change(screen.getByLabelText("替代版本（选填）"), { target: { value: " v2 " } });
  fireEvent.click(screen.getByText("关联任务与报告", { selector: "summary" }));
  await screen.findByRole("option", { name: "兼容修复" });
  fireEvent.change(screen.getByLabelText("来源任务"), { target: { value: "task" } });
  await screen.findByRole("option", { name: /兼容报告/ });
  expect(screen.queryByRole("option", { name: /其他任务报告|其他频道报告/ })).toBeNull();
  fireEvent.change(screen.getByLabelText("任务报告"), { target: { value: "report" } });
  fireEvent.click(screen.getByRole("button", { name: "确认停用经验" }));
  await screen.findByText("经验已停用，来源与原结论仍可查看。");
  expect(request).toHaveBeenCalledWith(path + "/experience/retire", { method: "POST", experienceChannel: scope.channel_id, body: {
    retirement_message_id: retirementAnswer.id, replacement_version: "v2", ...options,
  } });
  fireEvent.click(await screen.findByText("查看停用报告", { selector: "summary" }));
  await screen.findByText(report.report, { selector: "p" });
  expect(request.mock.calls.some(([url]) => /\/(submissions|reviews|artifacts)/.test(url))).toBe(false);
  fireEvent.click(screen.getByRole("button", { name: "查看原始消息" }));
  fireEvent.click(screen.getByRole("button", { name: "查看确认消息" }));
  fireEvent.click(await screen.findByRole("button", { name: "查看停用消息" }));
  expect(onMessageJump.mock.calls).toEqual([source.id, confirmed.id, retirementAnswer.id].map(message_id =>
    [{ project_id: "project", channel_id: "channel", message_id }]));
});

it("首次展开停用再读决定，保留替代版本和已选消息，早于依据时说明重选规则", async () => {
  const history = channel + "/history";
  const request = libraryRequest({
    ["GET " + list]: { ...empty, items: [{ ...item, confirmation_message_id: undefined }] },
    ["GET " + history]: { ...empty, items: [confirmed, retirement] },
    ["POST " + path + "/experience/retire"]: () => Promise.reject({ status: 412, problem: { message: "决定早于原始消息" } }),
  });
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /导出问题/ }));
  expect(request.mock.calls.some(([url]) => url === history)).toBe(false);
  const toggle = screen.getByText("停用经验", { selector: "summary" });
  fireEvent.click(toggle);
  expect(screen.getByText("将停用「导出问题」（v1）。来源与原结论仍可查看。")).toBeVisible();
  expect(screen.getByText("停用决定须晚于原始消息。")).toBeVisible();
  const message = screen.getByLabelText("停用决定消息");
  expect(message).toBeRequired();
  await within(message).findByRole("option", { name: /确认继续/ });
  expect(message).toHaveValue("");
  fireEvent.change(message, { target: { value: confirmed.id } });
  const version = screen.getByLabelText("替代版本（选填）");
  fireEvent.change(version, { target: { value: "v2" } });
  fireEvent.click(toggle);
  fireEvent.click(toggle);
  expect(version).toHaveValue("v2");
  expect(message).toHaveValue(confirmed.id);
  fireEvent.click(screen.getByRole("button", { name: "确认停用经验" }));
  expect(await screen.findByText("未停用。请核对决定消息是否晚于原始消息。")).toBeVisible();
  expect(screen.queryByText("已停用")).toBeNull();
  expect(version).toHaveValue("v2");
  fireEvent.change(message, { target: { value: retirement.id } });
  expect(screen.queryByText(/^未停用。/)).toBeNull();
  expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toHaveLength(1);
});

it("确认与收录独立可查，来源报告和停用报告各自核对任务范围和失败重读", async () => {
  const retired = { ...item, decision: "保持顺序\n保留脚注", task_id: "original", report_id: "one", conditions: "仅供旧版使用",
    retired_at: time, retirement: { task_id: "retired", report_id: "two", retirement_message_id: "retire", replacement_version: "v2" } };
  const report = { ...scope, id: "one", task_id: "original", report: "报告全文\n保留换行。", author_id: member.id, created_at: time };
  const retiredReport = { ...scope, id: "two", task_id: "retired", report: "另一次停用报告", author_id: "user", created_at: time };
  let reads = 0;
  const request = libraryRequest({
    ["GET " + list]: { ...empty, items: [retired] },
    ["GET " + channel + "/tasks/original/reports/one"]: () => ++reads === 1 ? { ...report, task_id: "wrong" } : report,
    ["GET " + channel + "/tasks/retired/reports/two"]: retiredReport,
  });
  render(<OperationsPanel section="experiences" scope={scope} members={[member]} revision={0} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /导出问题/ }));
  const detail = within(screen.getByRole("region", { name: "经验详情" }));
  expect(detail.getByRole("heading", { name: /导出问题.*已停用/ })).toBeVisible();
  expect(detail.getByText("保持顺序 保留脚注").textContent).toBe(retired.decision);
  expect(detail.getByText("适用或失效条件")).toBeVisible();
  expect(detail.getByText("确认时间")).toBeVisible();
  expect(detail.getByText("收录时间")).not.toBeVisible();
  expect(detail.queryByRole("button", { name: "查看确认消息" })).toBeNull();
  expect(detail.queryByText("停用经验")).toBeNull();
  expect(detail.getByText("发送经验给成员")).toBeVisible();
  fireEvent.click(detail.getByText("收录时间与技术标识"));
  expect(detail.getByText("收录时间")).toBeVisible();
  expect(detail.getByText("停用消息 ID").nextElementSibling).toHaveTextContent("retire");
  expect(reads).toBe(0);
  const trigger = detail.getByText("查看来源报告");
  fireEvent.click(trigger);
  fireEvent.click(detail.getByText("查看停用报告"));
  expect(await detail.findByRole("alert")).toHaveTextContent("来源报告读取失败");
  expect(detail.queryByText(/报告全文/)).toBeNull();
  expect(await detail.findByText(retiredReport.report)).toBeVisible();
  fireEvent.click(detail.getByRole("button", { name: "重新读取来源报告" }));
  expect((await detail.findByText(/报告全文/)).textContent).toBe(report.report);
  expect(within(trigger.closest("details")!).getByText("接手成员")).toBeVisible();
  const retirementPanel = detail.getByText("查看停用报告").closest("details")!;
  expect(within(retirementPanel).getByText("你")).toBeVisible();
  fireEvent.click(trigger);
  expect(detail.queryByText(/报告全文/)).toBeNull();
  fireEvent.click(trigger);
  expect((await detail.findByText(/报告全文/)).textContent).toBe(report.report);
  fireEvent.click(trigger);
  expect(detail.getByText(retiredReport.report)).toBeVisible();
  expect(reads).toBe(3);
  expect(request.mock.calls.filter(([url]) => url.endsWith("/reports/two"))).toHaveLength(1);
});

it("更换来源任务清空所选报告，纯文字任务能单独关联", async () => {
  const request = libraryRequest({
    ["GET " + list]: empty,
    ["GET " + channel + "/history"]: { ...empty, items: [source, confirmed] },
    ["GET " + channel + "/tasks"]: { ...empty, items: [
      { ...scope, id: "text-task", title: "纯文字修复" },
      { ...scope, id: "task", title: "兼容修复" },
    ] },
    ["GET " + channel + "/tasks/task/reports"]: { ...empty, items: [
      { ...scope, id: "report", task_id: "task", report: "兼容报告", created_at: time },
    ] },
    ["POST " + path]: { ...item, task_id: "text-task" },
  });
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request as ApiRequest} />);
  fireEvent.click(screen.getByRole("button", { name: "新建经验" }));
  fireEvent.change(screen.getByLabelText("问题"), { target: { value: item.problem } });
  fireEvent.change(screen.getByLabelText("确认的结论"), { target: { value: item.decision } });
  fireEvent.change(screen.getByLabelText("适用组件"), { target: { value: item.component } });
  fireEvent.change(screen.getByLabelText("适用版本"), { target: { value: item.applicable_version } });
  await screen.findByRole("option", { name: /旧版导出从这一行开始/ });
  fireEvent.change(screen.getByLabelText("原始消息"), { target: { value: source.id } });
  fireEvent.click(screen.getByText("关联任务与报告", { selector: "summary" }));
  await screen.findByRole("option", { name: "兼容修复" });
  fireEvent.change(screen.getByLabelText("来源任务"), { target: { value: "task" } });
  await screen.findByRole("option", { name: /兼容报告/ });
  fireEvent.change(screen.getByLabelText("任务报告"), { target: { value: "report" } });
  fireEvent.change(screen.getByLabelText("来源任务"), { target: { value: "text-task" } });
  await screen.findByText("此页没有任务报告，可以只关联任务。");
  expect(screen.getByLabelText("任务报告")).toHaveValue("");
  fireEvent.click(screen.getByRole("button", { name: "保存项目经验" }));
  await screen.findByText("项目经验已保存。");
  expect(request).toHaveBeenCalledWith(path, { method: "POST", body: expect.objectContaining({
    original_message_id: source.id, task_id: "text-task", report_id: undefined,
  }) });
});

it("只允许向来源频道的成员分享经验", async () => {
  const share = path + "/experience/share";
  const jump = vi.fn();
  const remember = vi.fn();
  const message = { ...startNotice, id: "share", content: "请查看本次分享的项目经验，核对适用范围和出处。" };
  const request = libraryRequest({
    ["GET " + list]: { ...empty, items: [item] },
    ["POST " + share]: { message, deliveries: [{ ...scope, id: "delivery", message_id: message.id, recipient_member_id: member.id, state: "queued" }] },
  });
  render(<OperationsPanel section="experiences" scope={scope} taskChannelName="验收" members={[member]} revision={0}
    request={request as ApiRequest} onMessageJump={jump} onShare={remember} />);
  fireEvent.click(await screen.findByRole("button", { name: /导出问题/ }));
  const toggle = screen.getByText("发送经验给成员", { selector: "summary" });
  fireEvent.click(toggle);
  expect(screen.queryByLabelText("接收频道")).toBeNull();
  expect(screen.getByText("#验收")).toBeVisible();
  await screen.findByRole("option", { name: "接手成员" });
  fireEvent.change(screen.getByLabelText("接收成员"), { target: { value: "worker" } });
  fireEvent.click(toggle);
  expect(screen.getByLabelText("接收成员")).not.toBeVisible();
  expect(request.mock.calls.some(([url]) => url === share)).toBe(false);
  fireEvent.click(toggle);
  expect(screen.getByLabelText("接收成员")).toHaveValue("worker");
  fireEvent.click(screen.getByRole("button", { name: "发送此经验" }));
  expect(await screen.findByText("所选经验已排队投递。")).toHaveTextContent("「导出问题」 #验收 → 接手成员");
  expect(request).toHaveBeenCalledWith(share, { method: "POST", body: { channel_id: "channel", recipient_member_id: "worker" } });
  expect(remember).toHaveBeenCalledExactlyOnceWith({ id: "experience", keyword: "", before: undefined,
    message, problem: item.problem, recipient: member.name });
  fireEvent.click(await screen.findByRole("button", { name: "查看投递给接手成员的通知" }));
  expect(jump).toHaveBeenCalledExactlyOnceWith({ ...scope, message_id: message.id });
});

it("失效的分享对象不能转交给同名成员，停用和归档的边界独立", async () => {
  const request = libraryRequest({ ["GET " + list]: { ...empty, items: [{ ...item, retired_at: time }] } });
  const other = { ...member, id: "other" };
  const panel = (members: Member[], readOnly = false) => <OperationsPanel section="experiences" scope={scope} members={members}
    revision={0} request={request as ApiRequest} readOnly={readOnly} />;
  const { rerender } = render(panel([member, other]));
  fireEvent.click(await screen.findByRole("button", { name: /导出问题/ }));
  fireEvent.click(screen.getByText("发送经验给成员", { selector: "summary" }));
  expect(screen.getByText(/这条经验已停用/)).toBeVisible();
  const select = screen.getByLabelText("接收成员");
  const send = screen.getByRole("button", { name: "发送此经验" });
  expect(within(select).getByRole("option", { name: /接手成员 worker/ })).toBeVisible();
  fireEvent.change(select, { target: { value: member.id } });
  for (const change of [{ task_id: "task" }, { status: "left" as const }, { channel_id: "another" }, { project_id: "different" }]) {
    rerender(panel([{ ...member, ...change }, other]));
    expect(within(select).getByRole("option", { name: "原选择不可用" })).toBeDisabled();
    expect(screen.getByText(/原接收成员已不可用/)).toBeVisible();
    expect(send).toBeDisabled();
    fireEvent.submit(send.closest("form")!);
  }
  fireEvent.change(select, { target: { value: other.id } });
  expect(send).toBeEnabled();
  rerender(panel([other], true));
  expect(select).toBeDisabled();
  expect(send).toBeDisabled();
  expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toEqual([]);
});

it("从经验面板跳回聊天并定位未加载的来源消息", async () => {
  localStorage.clear();
  const origin = { ...source, project_id: "project", channel_id: "channel", sequence: 1 };
  const fetcher = vi.fn(async (endpoint: string) => {
    const { pathname, searchParams } = new URL(endpoint, "http://localhost");
    if (pathname === "/api/v1/me/inbox") return Response.json([]);
    if (pathname === "/api/v1/projects") return Response.json({ items: [{ id: "project", name: "导出项目" }] });
    const sourceChannel = { id: "channel", project_id: "project", name: "导出频道" };
    if (pathname === project + "/channels") return Response.json({ items: [sourceChannel] });
    if (pathname === "/api/v1/conversations") return Response.json({ bots: [], items: [{ channel: sourceChannel, pinned: false }] });
    if (pathname === path) return Response.json({ items: [item] });
    if (pathname === channel + "/history" && searchParams.get("message_id") === source.id) return Response.json({ items: [origin] });
    return Response.json(empty);
  });
  vi.stubGlobal("fetch", fetcher);
  try {
    render(<App />);
    fireEvent.click(await screen.findByRole("button", { name: "项目" }));
    expect(await screen.findByRole("button", { name: "导出项目" })).toHaveAttribute("aria-expanded", "true");
    fireEvent.click(await screen.findByRole("button", { name: "导出频道" }));
    fireEvent.click(await screen.findByRole("button", { name: "频道侧栏" }));
    fireEvent.click(await screen.findByRole("button", { name: "项目经验" }));
    fireEvent.click(await screen.findByRole("button", { name: /导出问题/ }));
    fireEvent.click(screen.getByRole("button", { name: "查看原始消息" }));
    const original = await screen.findByText(source.content);
    expect(original.closest("article")).toHaveAttribute("data-located", "true");
    expect(screen.queryByRole("region", { name: "经验详情" })).toBeNull();
  } finally {
    vi.unstubAllGlobals();
    localStorage.clear();
  }
});

it("答复核验与子区目录分别重读，保留普通聊天且不把失败报成空页", async () => {
  let rejectAnswer!: (error: Error) => void;
  let offline = true;
  const waiting = new Promise((_, reject) => { rejectAnswer = reject; });
  const request = libraryRequest({
    ["GET " + channel + "/tasks?limit=100"]: () => offline ? Promise.reject(new Error("offline")) : empty,
    ["GET " + channel + "/history"]: { ...empty, items: [source, confirmed, approval] },
    ["GET " + receipts]: () => offline ? waiting : { ...empty, items: [decisionReceipt(approval)] },
  });
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request as ApiRequest} />);
  fireEvent.click(screen.getByRole("button", { name: "新建经验" }));
  expect(screen.queryByLabelText("确认消息")).toBeNull();
  expect(await screen.findByText("正在核验本人答复…")).toBeVisible();
  expect(await screen.findByText(/子区选项可能不全/)).toBeVisible();
  const original = screen.getByLabelText("原始消息");
  fireEvent.change(original, { target: { value: source.id } });
  fireEvent.click(screen.getByRole("button", { name: "添加确认消息（选填）" }));
  const confirmation = screen.getByLabelText("确认消息");
  expect(confirmation).toHaveFocus();
  expect(within(confirmation).queryByRole("option", { name: /同意保留/ })).toBeNull();
  expect(within(confirmation).getByRole("option", { name: /确认继续/ })).toBeVisible();
  rejectAnswer(new Error("offline"));
  expect(await screen.findByText(/无法核验本人答复/)).toBeVisible();
  expect(screen.getAllByRole("alert")).toHaveLength(2);
  expect(screen.getByRole("button", { name: "重新读取消息位置" }).closest("[role=alert]")).toHaveTextContent("子区选项可能不全");
  expect(screen.getByRole("button", { name: "重新核验本人答复" }).closest("[role=alert]")).toHaveTextContent("无法核验本人答复");
  expect(screen.queryByText(/此页没有可选/)).toBeNull();
  expect(original).toHaveValue(source.id);
  offline = false;
  fireEvent.click(screen.getByRole("button", { name: "重新核验本人答复" }));
  expect(await within(confirmation).findByRole("option", { name: /同意保留/ })).toBeVisible();
  expect(screen.getByText(/子区选项可能不全/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重新读取消息位置" }));
  await waitFor(() => expect(screen.queryByText(/子区选项可能不全/)).toBeNull());
  expect(request.mock.calls.filter(([endpoint]) => endpoint === receipts)).toHaveLength(2);
  expect(request.mock.calls.filter(([endpoint]) => endpoint === channel + "/history")).toHaveLength(1);
  expect(request.mock.calls.every(([, options]) => !options?.method || options.method === "GET")).toBe(true);
});

it("过早的确认不能提交，改选同一条本人消息可用，后来核验失败不复用旧回执", async () => {
  let offline = false;
  const request = libraryRequest({
    ["GET " + channel + "/history"]: { ...empty, items: [confirmed, approval, retirement] },
    ["GET " + receipts]: () => offline ? Promise.reject(new Error("offline")) : { ...empty, items: [decisionReceipt(approval)] },
  });
  const props = { section: "experiences" as const, scope, members: [], request: request as ApiRequest };
  const { rerender } = render(<OperationsPanel {...props} revision={0} />);
  fireEvent.click(screen.getByRole("button", { name: "新建经验" }));
  const original = screen.getByLabelText("原始消息");
  await within(original).findByRole("option", { name: /同意保留/ });
  fireEvent.change(original, { target: { value: approval.id } });
  fireEvent.click(screen.getByRole("button", { name: "添加确认消息（选填）" }));
  const confirmation = screen.getByLabelText("确认消息");
  fireEvent.change(confirmation, { target: { value: confirmed.id } });
  expect(screen.getByText("确认消息不能早于原始消息。")).toBeVisible();
  expect(confirmation).toBeInvalid();
  fireEvent.change(confirmation, { target: { value: approval.id } });
  expect(confirmation).toBeValid();
  fireEvent.change(confirmation, { target: { value: "" } });
  expect(confirmation).toHaveValue("");
  offline = true;
  rerender(<OperationsPanel {...props} revision={1} />);
  expect(await screen.findByText(/无法核验本人答复/)).toBeVisible();
  expect(original).toHaveValue(approval.id);
  expect(original).toBeInvalid();
  expect(within(confirmation).queryByRole("option", { name: /同意保留/ })).toBeNull();
  await within(original).findByRole("option", { name: /确认继续/ });
  fireEvent.change(original, { target: { value: confirmed.id } });
  expect(original).toBeValid();
  expect(request.mock.calls.every(([, options]) => !options?.method)).toBe(true);
});
