import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision } from "../../api/types";
import { ApiError, type ApiRequest } from "../../api/client";
import { DecisionCard } from "./Inbox";

const item: Decision = {
  id: "d", project_id: "p", channel_id: "c", task_id: "t", task_revision: 4, author_member_id: "author", source_message_id: "m",
  version: 3, status: "open", relay: "task_owner", kind: "decision", created_at: "2026-12-01T00:00:00Z",
  question: { text: "确认导出范围", items: [
    { id: "when", text: "纳入周末吗？", kind: "yes_no", options: [
      { id: "yes", label: "是", impact: "补查两天" }, { id: "no", label: "否", recommended_reason: "现有记录只有工作日" },
    ] },
    { id: "format", text: "导出格式", kind: "single", options: [{ id: "c", label: "CSV" }, { id: "j", label: "JSON" }] },
    { id: "fields", text: "保留哪些列？", kind: "multiple", options: [{ id: "name", label: "名称" }, { id: "date", label: "日期" }] },
  ] },
};
const receipt = { ...item, status: "answered" as const, answer_text: "只看工作日", answer_id: "receipt" };
const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const change = (name: string, value: string) => fireEvent.change(screen.getByRole("textbox", { name }), { target: { value } });
afterEach(() => { localStorage.clear(); vi.unstubAllGlobals(); vi.useRealTimers(); });

it("按题保留选项和补充，重开、切换作答方式和回看不丢草稿", async () => {
  const send = vi.fn().mockResolvedValue({
    ...receipt, answer_text: "周末 否\n格式 改用表格\n列 名称、日期，日期用本地时间",
    answers: [
      { question_id: "when", option_ids: ["no"] },
      { question_id: "format", text: "改用表格" },
      { question_id: "fields", option_ids: ["name", "date"], text: "日期用本地时间" },
    ],
  });
  const card = <DecisionCard decision={item} onAnswer={vi.fn()} request={send} />;
  const view = render(card);
  expect(screen.getByText("补查两天")).toBeVisible();
  expect(screen.getByText(/现有记录只有工作日/)).toBeVisible();
  expect(button("下一题")).toBeDisabled();
  fireEvent.click(screen.getByRole("radio", { name: "否" }));
  click("下一题");
  fireEvent.click(screen.getByRole("radio", { name: "CSV" }));
  click("清除选择");
  change("自定义或补充", "改用表格");
  view.unmount();
  render(card);
  expect(screen.getByRole("textbox", { name: "自定义或补充" })).toHaveValue("改用表格");
  click("下一题");
  fireEvent.click(screen.getByRole("checkbox", { name: "日期" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "名称" }));
  change("自定义或补充", "日期用本地时间");
  click("直接回复");
  change("回复全部问题", "切换时保留两种草稿");
  click("逐题作答");
  click("上一题");
  click("下一题");
  click("提交答复");
  expect(send).toHaveBeenCalledTimes(1);
  expect(send.mock.calls[0][1].body).toEqual({ version: 3, answers: [
    { question_id: "when", option_ids: ["no"] },
    { question_id: "format", text: "改用表格" },
    { question_id: "fields", option_ids: ["name", "date"], text: "日期用本地时间" },
  ] });
  const summary = await screen.findByText("答复已保存 · 确认导出范围");
  expect(summary.closest("details")).not.toHaveAttribute("open");
  fireEvent.click(summary);
  expect(screen.getByText(/名称、日期，日期用本地时间/)).toBeVisible();
  expect(localStorage.getItem("aw:v1:answer:d:3")).toBeNull();
});

it("同一版本在多个入口同步，中文输入法确认不提交，换版不沿用", async () => {
  const send = vi.fn().mockResolvedValue(receipt);
  const card = <DecisionCard decision={item} onAnswer={vi.fn()} request={send} />;
  const view = render(<>{card}{card}</>);
  const [first, second] = screen.getAllByRole("article").map(node => within(node));
  fireEvent.click(first.getByRole("button", { name: "直接回复" }));
  const input = second.getByRole("textbox", { name: "回复全部问题" });
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "只看工作日" } });
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  fireEvent.compositionEnd(input);
  expect(send).not.toHaveBeenCalled();
  expect(first.getByRole("textbox", { name: "回复全部问题" })).toHaveValue("只看工作日");
  fireEvent.click(first.getByRole("button", { name: "提交答复" }));
  expect(send.mock.calls[0][1].body).toEqual({ version: 3, text: "只看工作日" });
  await screen.findByText("答复已保存 · 只看工作日");
  view.rerender(<DecisionCard key="new" decision={{ ...item, version: 4 }} onAnswer={vi.fn()} />);
  expect(button("下一题")).toBeDisabled();
});

it("截止时收回按钮，不能提交已撤销或服务器拒绝的旧问题", async () => {
  vi.useFakeTimers();
  const send = vi.fn();
  const view = render(<DecisionCard decision={{ ...item, expires_at: new Date(Date.now() + 500).toISOString() }} request={send} onAnswer={vi.fn()} />);
  act(() => vi.advanceTimersByTime(501));
  expect(screen.getByText(/问题已过期/)).toBeVisible();
  expect(screen.queryByRole("radio")).toBeNull();
  vi.useRealTimers();
  view.rerender(<DecisionCard decision={{ ...item, status: "withdrawn" }} onAnswer={vi.fn()} />);
  expect(screen.queryByRole("button", { name: "提交答复" })).toBeNull();
  send.mockRejectedValue(new ApiError(412, { code: "precondition_failed", message: "问题版本失效" }));
  view.rerender(<DecisionCard key="reopened" decision={item} request={send as ApiRequest} onAnswer={vi.fn()} />);
  click("直接回复");
  change("回复全部问题", "全部");
  click("提交答复");
  await screen.findByText(/问题版本失效/);
  expect(screen.queryByRole("button", { name: "提交答复" })).toBeNull();
});

it("原生文字问题直接作答，网络中断只能按原键重试", async () => {
  const question: Decision = { ...item, question: { text: "写入哪个文件？", action: "native_reply" } };
  const writes: RequestInit[] = [];
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    writes.push(init);
    if (writes.length === 1) throw new TypeError("断线");
    return Response.json({ ...receipt, question: question.question, answer_text: "报告.txt" });
  });
  render(<DecisionCard decision={question} onAnswer={vi.fn()} />);
  change("回复全部问题", "报告.txt");
  click("提交答复");
  fireEvent.click(await screen.findByRole("button", { name: "重试原答复" }));
  await screen.findByText("答复已保存 · 报告.txt");
  expect(writes).toHaveLength(2);
  expect(writes[1].body).toEqual(writes[0].body);
  expect(new Headers(writes[1].headers).get("Idempotency-Key")).toEqual(new Headers(writes[0].headers).get("Idempotency-Key"));
});

it("读取损坏的本地草稿时只保留当前问题有效的选项和文字", () => {
  const key = "aw:v1:answer:d:3";
  localStorage.setItem(key, JSON.stringify({ question: {
    index: 99, text: 52, direct: "true",
    answers: [null, { question_id: "old", text: "旧" },
      { question_id: "when", option_ids: ["old", "no"], text: "工作日优先" },
      { question_id: "format", option_ids: "c", text: {} }],
  } }));
  const view = render(<DecisionCard decision={item} onAnswer={vi.fn()} />);
  expect(screen.getByRole("radio", { name: "否" })).toBeChecked();
  expect(screen.getByRole("textbox", { name: "自定义或补充" })).toHaveValue("工作日优先");
  click("下一题");
  expect(button("下一题")).toBeDisabled();
  view.unmount();
  localStorage.setItem(key, JSON.stringify({ question: { answers: {}, direct: true, text: "保留中文" } }));
  render(<DecisionCard decision={item} onAnswer={vi.fn()} />);
  expect(screen.getByRole("textbox", { name: "回复全部问题" })).toHaveValue("保留中文");
});

it("权限申请不会进入多题直答，断线重试也不能只凭文字授权", async () => {
  const permission: Decision = { ...item, kind: "authorization", question: {
    ...item.question, action: "authorize_work", options: [{ label: "允许本次", effect: "authorize" }],
  } };
  const send = vi.fn().mockResolvedValue({ ...permission, status: "answered" });
  localStorage.setItem("aw:v1:writes", JSON.stringify([{
    method: "POST", path: "/api/v1/me/decisions/d/answer", key: "pending", body: { version: 3, text: "同意" },
  }]));
  render(<DecisionCard inline decision={permission} onAnswer={vi.fn()} request={send} />);
  expect(screen.getByRole("group", { name: "权限申请" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "直接回复" })).toBeNull();
  click("重试原答复");
  expect(send).not.toHaveBeenCalled();
  expect(await screen.findByRole("alert")).toHaveTextContent("授权需要明确选择");
});

it("待确认的答复没有进度回执，已发给运行器也不代表接收或恢复", async () => {
  const unconfirmed = { ...item, answer_progress: "resumed" as const };
  const send = vi.fn().mockResolvedValue(unconfirmed);
  const view = render(<DecisionCard decision={item} request={send} onAnswer={vi.fn()} />);
  click("直接回复");
  change("回复全部问题", "仅工作日");
  click("提交答复");
  await screen.findByRole("alert");
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.getByRole("textbox", { name: "回复全部问题" })).toHaveValue("仅工作日");
  for (const [stage, label] of [["saved", "答复已保存"], ["received", "答复已接收"], ["resumed", "工作已恢复"]] as const) {
    view.rerender(<DecisionCard decision={{ ...receipt, answer_progress: stage }} onAnswer={vi.fn()} />);
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent(label + " · 只看工作日");
    if (stage === "saved") fireEvent.click(status);
    expect(screen.getByText(item.question.text)).toBeVisible();
  }
});

it("CLI 确认仅提交明确的单次操作，不接受普通答复或未知请求", async () => {
  const question: Decision = { ...item, question: { action: "native_reply", permission: true,
    text: "CLI 请求确认本次操作", facts: "执行 cp source.txt result.txt" } };
  const send = vi.fn().mockResolvedValue({ ...receipt, question: question.question, answer_text: "仅允许本次" });
  const view = render(<DecisionCard decision={question} onAnswer={vi.fn()} request={send} />);
  expect(screen.getByText("执行 cp source.txt result.txt")).toBeVisible();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(button("拒绝本次")).toBeEnabled();
  expect(send).not.toHaveBeenCalled();
  click("仅允许本次");
  expect(send).toHaveBeenCalledOnce();
  expect(send.mock.calls[0][1].body).toEqual({ version: 3, permission: "allow_once" });
  expect(await screen.findByText("答复已保存 · 仅允许本次")).toBeVisible();
  view.rerender(<DecisionCard key="expired" decision={{ ...question, question: { ...question.question, facts: undefined } }}
    onAnswer={vi.fn()} request={send} />);
  expect(screen.queryByRole("button", { name: "仅允许本次" })).toBeNull();
});

it("拒绝原生操作后断线，重试只重送原来的拒绝", async () => {
  const question: Decision = { ...item, question: { action: "native_reply", permission: true,
    text: "CLI 请求确认本次操作", facts: "运行测试" } };
  const writes: RequestInit[] = [];
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    writes.push(init);
    if (writes.length === 1) throw new TypeError("断线");
    return Response.json({ ...receipt, question: question.question, answer_text: "拒绝本次" });
  });
  render(<DecisionCard decision={question} onAnswer={vi.fn()} />);
  click("拒绝本次");
  fireEvent.click(await screen.findByRole("button", { name: "重试拒绝本次" }));
  await screen.findByText("答复已保存 · 拒绝本次");
  expect(writes).toHaveLength(2);
  expect(JSON.parse(String(writes[0].body))).toEqual({ version: 3, permission: "deny_once" });
  expect(writes[1].body).toEqual(writes[0].body);
  expect(new Headers(writes[1].headers).get("Idempotency-Key")).toEqual(new Headers(writes[0].headers).get("Idempotency-Key"));
});
