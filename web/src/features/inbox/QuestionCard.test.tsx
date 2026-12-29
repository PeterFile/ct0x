import { setLocale } from "../../i18n";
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

it("英文问答保留题干、选项和草稿，切回中文不发送内容", async () => {
  const send = vi.fn();
  const card = () => <DecisionCard decision={item} onAnswer={vi.fn()} request={send} />;
  await setLocale("en-US");
  try {
    const view = render(card());
    expect(screen.getByText("Question 1 of 3")).toBeVisible();
    expect(screen.getByText("纳入周末吗？")).toBeVisible();
    fireEvent.click(screen.getByRole("radio", { name: "是" }));
    change("Custom answer or additional details", "周六");
    expect(button("Next question")).toBeEnabled();
    await act(async () => { await setLocale("zh-CN"); });
    view.rerender(card());
    expect(screen.getByRole("radio", { name: "是" })).toBeChecked();
    expect(screen.getByRole("textbox", { name: "自定义或补充" })).toHaveValue("周六");
    expect(button("下一题")).toBeEnabled();
    expect(send).not.toHaveBeenCalled();
  } finally {
    await setLocale("zh-CN");
  }
});

it.each(["请确认以下问题", "请回答以下问题"])("原生多题用当前题干和题次替代%s，截止前来回切换不会提前提交", text => {
  const send = vi.fn();
  const expires = new Date(Date.now() + 600000).toISOString();
  const decision: Decision = { ...item, expires_at: expires, question: { ...item.question, text, action: "native_reply" } };
  render(<DecisionCard decision={decision} onAnswer={vi.fn()} request={send} />);
  const first = screen.getByRole("form", { name: "纳入周末吗？" });
  expect(first.querySelector("time")).toHaveAttribute("datetime", expires);
  expect(first).not.toHaveTextContent(text);
  expect(first.textContent?.split("纳入周末吗？")).toHaveLength(2);
  expect(screen.getByRole("radio", { name: "否" })).toHaveAccessibleDescription("推荐 现有记录只有工作日");
  expect(screen.getByRole("heading")).toHaveTextContent("第 1 题，共 3 题");
  fireEvent.click(screen.getByRole("radio", { name: "是" }));
  change("自定义或补充", "周六");
  click("下一题");
  expect(screen.getByRole("heading", { name: /第 2 题，共 3 题.*导出格式/ })).toHaveFocus();
  click("改为整题回复");
  expect(screen.getAllByRole("listitem")).toHaveLength(3);
  expect(screen.getByRole("heading", { name: "整题回复" })).toBeVisible();
  expect(screen.getByText("一次发送全部 3 题")).toBeVisible();
  expect(screen.getByRole("textbox", { name: "回复全部问题" })).toHaveValue("");
  click("逐题作答");
  click("上一题");
  expect(screen.getByRole("heading", { name: /纳入周末吗/ })).toHaveFocus();
  expect(screen.getByRole("radio", { name: "是" })).toBeChecked();
  expect(screen.getByRole("textbox", { name: "自定义或补充" })).toHaveValue("周六");
  expect(send).not.toHaveBeenCalled();
});

it("单题切换为直接回复只展示一份原话，普通确认不触发命令授权", () => {
  const send = vi.fn();
  const single = item.question.items![0];
  const decision: Decision = { ...item, question: { text: single.text, action: "native_reply", items: [single] } };
  render(<DecisionCard decision={decision} onAnswer={vi.fn()} request={send} />);
  fireEvent.click(screen.getByRole("radio", { name: "是" }));
  expect(button("确认答复")).toBeEnabled();
  expect(screen.queryByRole("button", { name: "仅允许本次" })).toBeNull();
  click("改为整题回复");
  expect(screen.getByRole("heading", { name: single.text })).toBeVisible();
  expect(screen.queryByRole("list")).toBeNull();
  expect(send).not.toHaveBeenCalled();
});

it.each(["（推荐）", "(推荐)", "(Recommended)"])("原选项带 %s 时保留标签、独立影响和推荐依据，不重复提示或自动选择", suffix => {
  const label = "追加一列" + suffix;
  const question: Decision["question"] = { action: "native_reply", text: "选择导出字段", items: [
    { id: "columns", text: "选择导出字段", kind: "multiple", options: [
      { id: "new", label, impact: "原列顺序保持不变", recommended_reason: "便于分组" },
      { id: "old", label: "仅导出原列" },
    ] },
  ] };
  const send = vi.fn();
  render(<DecisionCard decision={{ ...item, question }} onAnswer={vi.fn()} request={send} />);
  const choice = screen.getByRole("checkbox", { name: label });
  expect(choice).not.toBeChecked();
  expect(choice).toHaveAccessibleDescription("原列顺序保持不变 便于分组");
  expect(screen.getByText("便于分组")).toBeVisible();
  fireEvent.click(choice);
  click("改为整题回复");
  click("逐题作答");
  expect(screen.getByRole("checkbox", { name: label })).toBeChecked();
  expect(send).not.toHaveBeenCalled();
});

it("无可选字段的原生表单保留消息和直接答复框", () => {
  const decision: Decision = { ...item, question: { action: "native_reply", text: "请回答以下问题" } };
  render(<DecisionCard decision={decision} onAnswer={vi.fn()} />);
  expect(screen.getByRole("heading", { name: "请回答以下问题" })).toBeVisible();
  expect(screen.getByRole("textbox", { name: "回复全部问题" })).toBeEnabled();
  expect(screen.queryByRole("button", { name: "逐题作答" })).toBeNull();
});

it("保留自定的多题总标题和当前问题原文", () => {
  render(<DecisionCard decision={{ ...item, question: { ...item.question, action: "native_reply" } }} onAnswer={vi.fn()} />);
  expect(screen.getByRole("heading", { name: item.question.text })).toBeVisible();
  expect(screen.getByText("纳入周末吗？")).toBeVisible();
  expect(screen.getByText("第 1 题，共 3 题")).toBeVisible();
});

it("补充标签出现或收起时保留编辑焦点和选区，整题回复独立保留换行", () => {
  const send = vi.fn();
  render(<DecisionCard decision={item} onAnswer={vi.fn()} request={send} />);
  const note = screen.getByRole("textbox", { name: "自定义或补充" }) as HTMLTextAreaElement;
  act(() => { note.focus(); });
  fireEvent.change(note, { target: { value: "保留图注", selectionStart: 1, selectionEnd: 3 } });
  expect(screen.getByLabelText("其他答案或补充")).toHaveFocus();
  expect([note.selectionStart, note.selectionEnd]).toEqual([1, 3]);
  change("自定义或补充", "");
  expect(screen.queryByText("其他答案或补充")).toBeNull();
  expect(note).toHaveFocus();
  click("改为整题回复");
  change("回复全部问题", "编辑\n第二行");
  click("逐题作答");
  expect(screen.getByRole("textbox", { name: "自定义或补充" })).toHaveValue("");
  click("改为整题回复");
  expect(screen.getByRole("textbox", { name: "回复全部问题" })).toHaveValue("编辑\n第二行");
  expect(send).not.toHaveBeenCalled();
});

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
  click("改为整题回复");
  change("回复全部问题", "切换时保留两种草稿");
  click("逐题作答");
  click("上一题");
  click("下一题");
  click("确认答复");
  expect(send).toHaveBeenCalledTimes(1);
  expect(send.mock.calls[0][1].body).toEqual({ version: 3, answers: [
    { question_id: "when", option_ids: ["no"] },
    { question_id: "format", text: "改用表格" },
    { question_id: "fields", option_ids: ["name", "date"], text: "日期用本地时间" },
  ] });
  const summary = await screen.findByText("答复已保存 确认导出范围");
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
  fireEvent.click(first.getByRole("button", { name: "改为整题回复" }));
  const input = second.getByRole("textbox", { name: "回复全部问题" });
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "只看工作日" } });
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  fireEvent.compositionEnd(input);
  expect(send).not.toHaveBeenCalled();
  expect(first.getByRole("textbox", { name: "回复全部问题" })).toHaveValue("只看工作日");
  fireEvent.click(first.getByRole("button", { name: "确认答复" }));
  expect(send.mock.calls[0][1].body).toEqual({ version: 3, text: "只看工作日" });
  expect(await first.findByText("答复已保存 只看工作日")).toBeVisible();
  expect(second.getByText("答复已保存 只看工作日")).toBeVisible();
  expect(screen.queryByRole("button", { name: "确认答复" })).toBeNull();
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
  expect(screen.queryByRole("button", { name: "确认答复" })).toBeNull();
  send.mockRejectedValue(new ApiError(412, { code: "precondition_failed", message: "问题版本失效" }));
  view.rerender(<DecisionCard key="reopened" decision={item} request={send as ApiRequest} onAnswer={vi.fn()} />);
  click("改为整题回复");
  change("回复全部问题", "全部");
  click("确认答复");
  await screen.findByText(/问题版本失效/);
  expect(screen.queryByRole("button", { name: "确认答复" })).toBeNull();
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
  click("确认答复");
  fireEvent.click(await screen.findByRole("button", { name: "重试原答复" }));
  await screen.findByText("答复已保存 报告.txt");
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

it("待确认的答复没有进度回执，已发给运行器也不代表接收或恢复", async () => {
  const unconfirmed = { ...item, answer_progress: "resumed" as const };
  const send = vi.fn().mockResolvedValue(unconfirmed);
  const view = render(<DecisionCard decision={item} request={send} onAnswer={vi.fn()} />);
  click("改为整题回复");
  change("回复全部问题", "仅工作日");
  click("确认答复");
  await screen.findByRole("alert");
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.getByRole("textbox", { name: "回复全部问题" })).toHaveValue("仅工作日");
  for (const [stage, label] of [["saved", "答复已保存"], ["received", "答复已接收"], ["resumed", "工作已恢复"]] as const) {
    view.rerender(<DecisionCard decision={{ ...receipt, answer_progress: stage }} onAnswer={vi.fn()} />);
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent(label + " 只看工作日");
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
  expect(await screen.findByText("答复已保存 仅允许本次")).toBeVisible();
  view.rerender(<DecisionCard key="expired" decision={{ ...question, question: { ...question.question, facts: undefined } }}
    onAnswer={vi.fn()} request={send} />);
  expect(screen.queryByRole("button", { name: "仅允许本次" })).toBeNull();
  view.rerender(<DecisionCard key="incomplete" decision={{ ...question, owner_member_id: "author",
    question: { ...question.question, action: undefined } }} onAnswer={vi.fn()} request={send} />);
  expect(screen.getByText(/无法核实当前操作/)).toBeVisible();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.queryByRole("button", { name: /允许|拒绝|提交/ })).toBeNull();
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
  await screen.findByText("答复已保存 拒绝本次");
  expect(writes).toHaveLength(2);
  expect(JSON.parse(String(writes[0].body))).toEqual({ version: 3, permission: "deny_once" });
  expect(writes[1].body).toEqual(writes[0].body);
  expect(new Headers(writes[1].headers).get("Idempotency-Key")).toEqual(new Headers(writes[0].headers).get("Idempotency-Key"));
});

it.each([["拒绝本次", "deny_once", 0], ["仅允许本次", "allow_once", 1]] as const)("私聊%s只对原问题生效，待确认记录不保存操作内容", async (label, permission, index) => {
  const decision: Decision = {
    id: "dq_permission", direct_chat_id: "chat", direct_chat_title: "月报", bot_id: "bot", project_id: "",
    kind: "decision", relay: "direct_chat", version: 2, author_member_id: "", source_message_id: "m", author_turn_id: "turn",
    status: "open", created_at: item.created_at, question: { action: "native_reply", permission: true,
      text: "执行本次操作？", facts: "生成核对清单", options: [
        { label: "拒绝本次", effect: "deny_once" }, { label: "仅允许本次", effect: "allow_once" },
      ] },
  };
  const confirmed = {
    ...decision, status: "answered", question: { ...decision.question, facts: undefined },
    answer_id: "answer", answer_message_id: "reply", answer_progress: "saved", answered_at: item.created_at,
    answer_option_index: index, answer_text: label,
  };
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...confirmed, author_turn_id: "another" }))
    .mockResolvedValueOnce(Response.json(confirmed));
  vi.stubGlobal("fetch", send);
  const view = render(<DecisionCard decision={decision} onAnswer={vi.fn()} />);
  click(label);
  await screen.findByRole("button", { name: "重试" + label });
  expect(localStorage.getItem("aw:v1:writes")).not.toContain("生成核对清单");
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)[0].answerOrigin).toEqual({ bot_id: "bot", project_id: "", author_turn_id: "turn" });
  view.rerender(<DecisionCard decision={decision} onAnswer={vi.fn()} unavailable />);
  expect(screen.queryByText("生成核对清单")).toBeNull();
  expect(screen.queryByRole("button", { name: /允许|拒绝/ })).toBeNull();
  view.rerender(<DecisionCard decision={decision} onAnswer={vi.fn()} />);
  expect(send).toHaveBeenCalledTimes(1);
  click("重试" + label);
  await screen.findByText("答复已保存 " + label);
  expect(send).toHaveBeenCalledTimes(2);
  for (const [url, init] of send.mock.calls) {
    expect(url).toBe("/api/v1/me/decisions/dq_permission/answer");
    expect(JSON.parse(init.body)).toEqual({ version: 2, direct_source: { direct_chat_id: "chat", message_id: "m" }, permission });
  }
  expect(localStorage.getItem("aw:v1:writes")).toBe("[]");
});

it.each([{ permission: "unknown" }, { permission: "allow_once", text: "不会放行" }, {}])("单次操作的原选择不完整时没有重发按钮 %j", body => {
  const question: Decision = { ...item, question: { action: "native_reply", permission: true,
    text: "CLI 请求确认本次操作", facts: "运行测试" } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([{
    path: "/api/v1/me/decisions/d/answer", method: "POST", body: { version: 3, ...body }, key: "same",
  }]));
  const request = vi.fn();
  render(<DecisionCard decision={question} request={request} onAnswer={vi.fn()} />);
  expect(screen.getByText(/无法核实原选择/)).toBeVisible();
  expect(screen.getByText("运行测试")).toBeVisible();
  expect(screen.queryByRole("button", { name: /允许|拒绝|重试/ })).toBeNull();
  expect(request).not.toHaveBeenCalled();
});

it("问题过期后保留逐题选择、补充和整题草稿，原答复不会再发", () => {
  vi.useFakeTimers();
  const request = vi.fn();
  render(<DecisionCard decision={{ ...item, expires_at: new Date(Date.now() + 5000).toISOString() }}
    request={request} onAnswer={vi.fn()} />);
  fireEvent.click(screen.getByRole("radio", { name: "否" }));
  change("自定义或补充", "按工作日");
  click("改为整题回复");
  change("回复全部问题", "使用自然周");
  act(() => vi.advanceTimersByTime(5100));
  expect(screen.getByText(/问题已过期/)).toBeVisible();
  expect(screen.getByText(/纳入周末吗？ 否 按工作日\s+使用自然周/)).toBeVisible();
  expect(screen.queryByRole("button", { name: /提交|重试/ })).toBeNull();
  expect(request).not.toHaveBeenCalled();
});

it("未确认的分题原答复不会因表单隐式提交而重发", async () => {
  const body = { version: 3, answers: [
    { question_id: "when", option_ids: ["yes"] }, { question_id: "format", text: "表格" },
    { question_id: "fields", option_ids: ["name", "date"] },
  ] };
  const path = "/api/v1/me/decisions/d/answer";
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ path, method: "POST", body, key: "same" }]));
  const request = vi.fn().mockResolvedValue(receipt);
  render(<DecisionCard decision={item} request={request} onAnswer={vi.fn()} />);
  expect(screen.getByText(/纳入周末吗？ 是\s+导出格式 表格\s+保留哪些列？ 名称、日期/)).toBeVisible();
  fireEvent.submit(screen.getByRole("form"));
  expect(request).not.toHaveBeenCalled();
  click("重试原答复");
  await screen.findByText("答复已保存 只看工作日");
  expect(request).toHaveBeenCalledExactlyOnceWith(path, { method: "POST", key: "same", body });
});
