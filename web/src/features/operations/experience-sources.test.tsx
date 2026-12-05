import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { App } from "../../App";
import type { Member, Message, Scope } from "../../api/types";
import type { ApiRequest } from "./shared";

const scope: Scope = { project_id: "project", channel_id: "channel", thread_id: "source" };
const project = "/api/v1/projects/project";
const channel = project + "/channels/channel";
const path = project + "/project-experiences";
const list = path + "?channel_id=channel";
const receipts = "/api/v1/me/pending-decisions?status=answered&project_id=project&channel_id=channel&thread_id=source&limit=100";
const empty = { items: [], next_cursor: "" };
const time = "2026-11-29T12:00:00Z";
const member = { id: "worker", name: "接手成员", status: "active" } as Member;
const source: Message = { ...scope, id: "original", sequence: 1, sender_id: "author", source_kind: "member", content: "旧版导出从这一行开始", created_at: time };
const confirmed: Message = { ...scope, id: "confirm", sequence: 3, sender_id: "user", source_kind: "local_user_chat", content: "确认继续用旧版导出", created_at: time };
const retirement: Message = { ...confirmed, id: "retire", sequence: 6, content: "决定停用旧导出器" };
const startNotice: Message = { ...confirmed, id: "start", sequence: 5, source_kind: "local_user_policy", content: "开始执行任务：核对导出" };
const approval: Message = { ...confirmed, id: "approval", sequence: 4, source_kind: "local_user_policy", reply_to_message_id: source.id, content: "同意保留旧版导出器" };
const retirementAnswer: Message = { ...approval, id: "retirement-answer", sequence: 7, reply_to_message_id: "retirement-question", content: "同意停用旧版导出器" };
const item = {
  id: "experience", project_id: "project", channel_id: "channel", thread_id: "source",
  problem: "导出问题", decision: "使用旧版导出器", component: "CSV", applicable_version: "v1",
  original_message_id: source.id, confirmation_message_id: confirmed.id, confirmed_at: time, selected_at: time,
};
const threads = [{ id: "source", title: "导出复盘" }, { id: "target", title: "接手话题" }];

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

it("从话题和可见原话选择经验来源，并跨页保留已选消息", async () => {
  const history = channel + "/history?thread_id=source";
  const movedIn = { ...confirmed, id: "moved-in", content: "从其他话题归入的消息", thread_id: "target", effective_thread_id: "source" };
  const movedOut = { ...confirmed, id: "moved", content: "归入其他话题的确认", effective_thread_id: "target" };
  const wrongAnswer = { ...approval, id: "wrong-answer", content: "回执指向另一条答复" };
  const wrongReply = { ...approval, id: "wrong-reply", content: "引用与回执不同" };
  const wrongText = { ...approval, id: "wrong-text", content: "正文与回执不同" };
  const wrongScope = { ...approval, id: "wrong-scope", content: "回执来自其他话题" };
  const request = libraryRequest({
    ["GET " + list]: empty,
    ["GET " + channel + "/threads"]: { ...empty, items: threads },
    ["GET " + history]: { items: [startNotice, approval, confirmed, movedIn, movedOut, wrongAnswer, wrongReply, wrongText, wrongScope], next_cursor: "3" },
    ["GET " + history + "&before=3"]: { ...empty, items: [source] },
    ["GET " + receipts]: { next_cursor: "older-receipts", items: [
      { ...decisionReceipt(wrongAnswer), answer_message_id: "other-answer" },
      { ...decisionReceipt(wrongReply), source_message_id: "other-question" },
      { ...decisionReceipt(wrongText), answer_text: "另一段正文" },
      { ...decisionReceipt(wrongScope), thread_id: "target" },
    ] },
    ["GET " + receipts + "&before=older-receipts"]: { ...empty, items: [decisionReceipt(approval)] },
    ["POST " + path]: { ...item, confirmation_message_id: approval.id },
  });
  render(<OperationsPanel section="experiences" scope={{ ...scope, thread_id: undefined }} members={[]} revision={0} request={request as ApiRequest} />);
  await screen.findByRole("option", { name: "导出复盘" });
  fireEvent.change(screen.getByLabelText("来源话题"), { target: { value: "source" } });
  fireEvent.change(screen.getByLabelText("问题"), { target: { value: item.problem } });
  fireEvent.change(screen.getByLabelText("确认的结论"), { target: { value: item.decision } });
  fireEvent.change(screen.getByLabelText("适用组件"), { target: { value: item.component } });
  fireEvent.change(screen.getByLabelText("适用版本"), { target: { value: item.applicable_version } });
  const original = screen.getByLabelText("原始消息");
  const confirmation = screen.getByLabelText("确认消息");
  await within(confirmation).findByRole("option", { name: /确认继续用旧版导出/ });
  expect(within(confirmation).queryByRole("option", { name: /开始执行任务/ })).toBeNull();
  expect(within(original).queryByRole("option", { name: /开始执行任务/ })).toBeNull();
  confirmation.focus();
  await within(confirmation).findByRole("option", { name: /同意保留旧版导出器/ });
  for (const message of [wrongAnswer, wrongReply, wrongText, wrongScope]) {
    expect(within(confirmation).queryByRole("option", { name: `你 · ${message.content}` })).toBeNull();
  }
  for (const message of [movedIn, movedOut]) {
    expect.soft(within(original).queryByRole("option", { name: `你 · ${message.content}` })).toBeNull();
    expect.soft(within(confirmation).queryByRole("option", { name: `你 · ${message.content}` })).toBeNull();
  }
  expect(confirmation).toHaveFocus();
  fireEvent.change(confirmation, { target: { value: approval.id } });
  fireEvent.click(screen.getByRole("button", { name: "下一页" }));
  await within(original).findByRole("option", { name: /旧版导出从这一行开始/ });
  fireEvent.change(original, { target: { value: source.id } });
  expect(confirmation).toHaveValue(approval.id);
  fireEvent.click(screen.getByRole("button", { name: "保存项目经验" }));
  await screen.findByText("项目经验已保存。");
  expect(request).toHaveBeenCalledWith(path, { method: "POST", body: expect.objectContaining({
    channel_id: scope.channel_id, thread_id: "source", original_message_id: source.id, confirmation_message_id: approval.id,
  }) });
  expect(screen.queryByLabelText(/消息 ID|话题 ID|成果 ID|任务 ID/)).toBeNull();
});

it("选择停用决定、已接纳提交和钉选成果版本，并跳转到三条来源原话", async () => {
  const options = { task_id: "task", review_id: "review", submission_id: "submission",
    artifact: { artifact_id: "artifact", version_id: "v2" } };
  const retired = { ...item, retired_at: time, retirement: { retirement_message_id: retirementAnswer.id, replacement_version: "v2", ...options } };
  const task = channel + "/tasks/task";
  const movedIn = { ...retirement, id: "moved-in", content: "另一个话题的停用决定", thread_id: "target", effective_thread_id: "source" };
  let saved = item;
  const request = libraryRequest({
    ["GET " + list]: () => ({ ...empty, items: [saved] }),
    ["GET " + channel + "/history?thread_id=source"]: { ...empty, items: [source, startNotice, retirement, retirementAnswer, movedIn] },
    ["GET " + receipts]: { ...empty, items: [decisionReceipt(retirementAnswer)] },
    ["GET " + channel + "/tasks?thread_id=source"]: { ...empty, items: [{ id: "task", title: "兼容修复" }] },
    ["GET " + task + "/submissions?thread_id=source"]: { ...empty, items: [{ id: "submission", summary: "修复提交", artifacts: [options.artifact], created_at: time }] },
    ["GET " + task + "/reviews?thread_id=source"]: { ...empty, items: [{ id: "review", submission_id: "submission", outcome: "accepted", reviewed_by: "user", created_at: time }] },
    ["GET " + channel + "/artifacts"]: { ...empty, items: [{ id: "artifact", name: "兼容报告" }] },
    ["GET " + channel + "/artifacts/artifact/versions"]: { ...empty, items: [{ id: "v2", applied: true, created_at: time }] },
    ["POST " + path + "/experience/retire"]: () => (saved = retired),
  });
  const onMessageJump = vi.fn();
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request as ApiRequest} {...{ onMessageJump }} />);
  fireEvent.click(await screen.findByRole("button", { name: /导出问题/ }));
  fireEvent.click(screen.getByText("停用经验", { selector: "summary" }));
  const decision = screen.getByLabelText("停用决定消息");
  await within(decision).findByRole("option", { name: /决定停用旧导出器/ });
  expect.soft(within(decision).queryByRole("option", { name: /另一个话题的停用决定/ })).toBeNull();
  expect(within(decision).queryByRole("option", { name: /开始执行任务/ })).toBeNull();
  expect(within(decision).queryByRole("option", { name: /旧版导出从这一行开始/ })).toBeNull();
  await within(decision).findByRole("option", { name: /同意停用旧版导出器/ });
  fireEvent.change(decision, { target: { value: retirementAnswer.id } });
  expect(decision).toHaveValue(retirementAnswer.id);
  fireEvent.change(screen.getByLabelText("替代版本"), { target: { value: "v2" } });
  fireEvent.click(screen.getByText("关联任务与成果证据", { selector: "summary" }));
  await screen.findByRole("option", { name: "兼容修复" });
  fireEvent.change(screen.getByLabelText("来源任务"), { target: { value: "task" } });
  await screen.findByRole("option", { name: /修复提交/ });
  fireEvent.change(screen.getByLabelText("已接纳提交"), { target: { value: "review" } });
  await screen.findByRole("option", { name: "兼容报告" });
  fireEvent.change(screen.getByLabelText("来源成果"), { target: { value: "artifact" } });
  await screen.findByRole("option", { name: /版本.*2026/ });
  fireEvent.change(screen.getByLabelText("成果版本"), { target: { value: "v2" } });
  fireEvent.click(screen.getByRole("button", { name: "确认停用经验" }));
  await screen.findByText("经验已停用，来源与原结论仍可查看。");
  expect(request).toHaveBeenCalledWith(path + "/experience/retire", { method: "POST", body: {
    retirement_message_id: retirementAnswer.id, replacement_version: "v2", ...options,
  } });
  fireEvent.click(screen.getByRole("button", { name: "查看原始消息" }));
  fireEvent.click(screen.getByRole("button", { name: "查看确认消息" }));
  fireEvent.click(await screen.findByRole("button", { name: "查看停用消息" }));
  expect(onMessageJump.mock.calls).toEqual([source.id, confirmed.id, retirementAnswer.id].map(message_id =>
    [{ project_id: "project", channel_id: "channel", message_id }]));
});

it("停用经验在纯文字任务不提供无成果提交，关联成果证据时要求替代版本与成果版本齐全", async () => {
  const retired = { ...item, retired_at: time, retirement: { retirement_message_id: retirementAnswer.id } };
  const textTask = channel + "/tasks/text-task";
  const artTask = channel + "/tasks/art-task";
  let saved = item;
  const request = libraryRequest({
    ["GET " + list]: () => ({ ...empty, items: [saved] }),
    ["GET " + channel + "/history?thread_id=source"]: { ...empty, items: [source, retirement, retirementAnswer] },
    ["GET " + receipts]: { ...empty, items: [decisionReceipt(retirementAnswer)] },
    ["GET " + channel + "/tasks?thread_id=source"]: { ...empty, items: [
      { id: "text-task", title: "纯文字修复" },
      { id: "art-task", title: "带成果修复" },
    ] },
    ["GET " + textTask + "/submissions?thread_id=source"]: { ...empty, items: [{ id: "text-sub", summary: "纯文字结论提交", artifacts: [], created_at: time }] },
    ["GET " + textTask + "/reviews?thread_id=source"]: { ...empty, items: [{ id: "text-review", submission_id: "text-sub", outcome: "accepted", reviewed_by: "user", created_at: time }] },
    ["GET " + artTask + "/submissions?thread_id=source"]: { ...empty, items: [{ id: "art-sub", summary: "带成果结论提交", artifacts: [{ artifact_id: "artifact", version_id: "v2" }], created_at: time }] },
    ["GET " + artTask + "/reviews?thread_id=source"]: { ...empty, items: [{ id: "art-review", submission_id: "art-sub", outcome: "accepted", reviewed_by: "user", created_at: time }] },
    ["GET " + channel + "/artifacts"]: { ...empty, items: [{ id: "artifact", name: "兼容报告" }] },
    ["GET " + channel + "/artifacts/artifact/versions"]: { ...empty, items: [{ id: "v2", applied: true, created_at: time }] },
    ["POST " + path + "/experience/retire"]: () => (saved = retired),
  });
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /导出问题/ }));
  fireEvent.click(screen.getByText("停用经验", { selector: "summary" }));
  const decision = screen.getByLabelText("停用决定消息");
  await within(decision).findByRole("option", { name: /同意停用旧版导出器/ });
  fireEvent.change(decision, { target: { value: retirementAnswer.id } });
  fireEvent.click(screen.getByText("关联任务与成果证据", { selector: "summary" }));
  await screen.findByRole("option", { name: "纯文字修复" });

  fireEvent.change(screen.getByLabelText("来源任务"), { target: { value: "text-task" } });
  await screen.findByText("此任务没有带成果版本的已接纳提交，停用时可不关联任务证据。");
  expect(within(screen.getByLabelText("已接纳提交")).queryByRole("option", { name: /纯文字结论提交/ })).toBeNull();

  const submit = screen.getByRole("button", { name: "确认停用经验" });
  const form = submit.closest("form");
  expect(form).not.toBeNull();
  expect(form?.checkValidity()).toBe(false);

  fireEvent.change(screen.getByLabelText("来源任务"), { target: { value: "art-task" } });
  await screen.findByRole("option", { name: /带成果结论提交/ });
  fireEvent.change(screen.getByLabelText("已接纳提交"), { target: { value: "art-review" } });
  expect(form?.checkValidity()).toBe(false);
  await screen.findByRole("option", { name: "兼容报告" });
  fireEvent.change(screen.getByLabelText("来源成果"), { target: { value: "artifact" } });
  await screen.findByRole("option", { name: /版本.*2026/ });
  fireEvent.change(screen.getByLabelText("成果版本"), { target: { value: "v2" } });
  expect(form?.checkValidity()).toBe(false);
  fireEvent.change(screen.getByLabelText("替代版本"), { target: { value: "v2" } });
  expect(form?.checkValidity()).toBe(true);

  fireEvent.change(screen.getByLabelText("替代版本"), { target: { value: "" } });
  fireEvent.change(screen.getByLabelText("来源任务"), { target: { value: "" } });
  expect(form?.checkValidity()).toBe(true);
  fireEvent.click(submit);
  await screen.findByText("经验已停用，来源与原结论仍可查看。");
  expect(request).toHaveBeenCalledWith(path + "/experience/retire", { method: "POST", body: {
    retirement_message_id: retirementAnswer.id, replacement_version: undefined,
    review_id: undefined, submission_id: undefined, task_id: undefined, artifact: undefined,
  } });
});

it("将选中的经验明确发送给同一频道另一话题的接收成员", async () => {
  const share = path + "/experience/share";
  const request = libraryRequest({
    ["GET " + list]: { ...empty, items: [item] },
    ["GET " + channel + "/threads"]: { ...empty, items: threads },
    ["POST " + share]: { message: { id: "share" }, deliveries: [] },
  });
  render(<OperationsPanel section="experiences" scope={scope} members={[member]} revision={0} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /导出问题/ }));
  fireEvent.click(screen.getByText("发送给其他话题", { selector: "summary" }));
  await screen.findByRole("option", { name: "接手话题" });
  fireEvent.change(screen.getByLabelText("接收话题"), { target: { value: "target" } });
  fireEvent.change(screen.getByLabelText("接收成员"), { target: { value: "worker" } });
  fireEvent.click(screen.getByRole("button", { name: "发送此经验" }));
  await screen.findByText("所选经验已排队投递。");
  expect(request).toHaveBeenCalledWith(share, { method: "POST", body: { thread_id: "target", recipient_member_id: "worker" } });
});

it("从经验面板跳回聊天并定位未加载的来源消息", async () => {
  localStorage.clear();
  const origin = { ...source, project_id: "project", channel_id: "channel", sequence: 1 };
  const fetcher = vi.fn(async (endpoint: string) => {
    const { pathname, searchParams } = new URL(endpoint, "http://localhost");
    if (pathname === "/api/v1/projects") return Response.json({ items: [{ id: "project", name: "导出项目" }] });
    if (pathname === project + "/channels") return Response.json({ items: [{ id: "channel", name: "导出频道" }] });
    if (pathname === path) return Response.json({ items: [item] });
    if (pathname === channel + "/history" && searchParams.get("message_id") === source.id) return Response.json({ items: [origin] });
    return Response.json(empty);
  });
  vi.stubGlobal("fetch", fetcher);
  try {
    render(<App />);
    fireEvent.click(await screen.findByRole("button", { name: "导出项目" }));
    fireEvent.click(await screen.findByRole("button", { name: "导出频道" }));
    fireEvent.click(await screen.findByText("更多", { selector: "summary" }));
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
