import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision } from "../../api/types";
import { DecisionCard } from "./Inbox";

const statement = "核实原始数据。\n目标摘要：整理周报";
const owner: Decision = {
  project_id: "p", channel_id: "c", id: "question", version: 3, source_message_id: "source",
  author_member_id: "user", status: "open", relay: "origin_channel", kind: "clarification", created_at: "2026-12-21T00:00:00Z",
  question: { action: "choose_owner", text: "由谁负责这个子区？", facts: statement,
    requested_task: { title: "整理周报", description: statement, requirement: "按周一分组。" },
    options: [
      { label: "小林", member_id: "one-member", effect: "assign" },
      { label: "小林", member_id: "two-member", effect: "assign" },
      { label: "继续讨论", effect: "dismiss" },
    ],
  },
};
const dismiss = owner.question.options![2];
const submit = () => screen.getByRole("button", { name: "提交答复" });
const text = () => screen.getByRole("textbox");
const choice = (name: string | RegExp) => screen.getByRole("radio", { name });
const type = (value: string) => fireEvent.change(text(), { target: { value } });
afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("只对成员说明分派后果，用原始下标作答，同名选择在收到回执前可核对", async () => {
  let release!: (response: Response) => void;
  const response = new Promise<Response>(resolve => { release = resolve; });
  const send = vi.fn((_path: string, _init: RequestInit) => response);
  vi.stubGlobal("fetch", send);
  const answer = vi.fn();
  render(<DecisionCard decision={owner} onAnswer={answer} />);
  expect(screen.getAllByText(/核实原始数据/)).toHaveLength(1);
  expect(screen.getByText("按周一分组。")).toBeVisible();
  expect(screen.getAllByText("选中成员并提交后将分派任务。")).toHaveLength(1);
  const second = choice(/小林 · two-member/);
  expect(second).toHaveAccessibleDescription("选中成员并提交后将分派任务。");
  expect(choice("继续讨论")).not.toHaveAccessibleDescription();
  expect(screen.queryByText("assign")).toBeNull();
  type("请附来源");
  expect(submit()).toBeDisabled();
  fireEvent.click(second);
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(submit());
  expect(choice(/two-member/)).toBeDisabled();
  expect(choice(/two-member/)).toBeChecked();
  expect(answer).not.toHaveBeenCalled();
  expect(send).toHaveBeenCalledOnce();
  expect(JSON.parse(String(send.mock.calls[0][1].body))).toEqual({ version: 3, option_index: 1, text: "请附来源" });
  await act(async () => release(Response.json({ ...owner, status: "answered", answer_id: "answer", answer_option_index: 1,
    answer_text: "请附来源", answer_progress: "saved" })));
  expect(await screen.findByText("答复已保存 · 小林 · two-member · 请附来源")).toBeVisible();
  expect(screen.queryByRole("radio")).toBeNull();
  expect(answer).toHaveBeenCalledOnce();
});

it("没有候选时只提供继续讨论，不代选，不把补充文字当作分派", async () => {
  const decision: Decision = { ...owner, question: { ...owner.question, text: "没有可用的负责人，请检查成员和 Agent。", options: [dismiss] } };
  const send = vi.fn(async (_path: string, _init: RequestInit) =>
    Response.json({ ...decision, status: "answered", answer_id: "answer", answer_option_index: 0, answer_text: "继续讨论" }));
  vi.stubGlobal("fetch", send);
  render(<DecisionCard decision={decision} onAnswer={vi.fn()} />);
  expect(screen.getByRole("heading")).toHaveTextContent("没有可用的负责人，请检查频道成员和 Agent。");
  expect(screen.getAllByText("继续讨论")).toHaveLength(1);
  expect(screen.queryByText(/分派任务/)).toBeNull();
  expect(choice("继续讨论")).not.toBeChecked();
  fireEvent.click(choice("继续讨论"));
  fireEvent.click(screen.getByRole("button", { name: "清除选择" }));
  expect(submit()).toBeDisabled();
  fireEvent.click(choice("继续讨论"));
  fireEvent.click(submit());
  expect(await screen.findByText("答复已保存 · 继续讨论")).toBeVisible();
  expect(JSON.parse(String(send.mock.calls[0][1].body))).toEqual({ version: 3, option_index: 0 });
});

it("已选成员暂不可用时保留补充说明，仍能重选，整个事项失效时不再提交", async () => {
  const message = "原成员暂时无法接单，请重新选择负责人";
  const submitter = vi.fn()
    .mockResolvedValueOnce(Response.json({ error: { message, code: "precondition_failed" } }, { status: 412 }))
    .mockResolvedValueOnce(Response.json({ error: { message: "版本已改变", code: "precondition_failed" } }, { status: 412 }));
  vi.stubGlobal("fetch", submitter);
  const answer = vi.fn();
  const { rerender } = render(<DecisionCard decision={owner} onAnswer={answer} />);
  fireEvent.click(choice(/one-member/));
  type("保留补充");
  fireEvent.click(submit());
  const failure = await screen.findByRole("alert");
  expect(failure).toHaveTextContent(message);
  expect(screen.getByRole("group", { name: owner.question.text })).toContainElement(failure);
  expect(choice(/one-member/)).not.toBeChecked();
  expect(text()).toHaveValue("保留补充");
  expect(submit()).toBeDisabled();
  fireEvent.click(choice(/two-member/));
  rerender(<DecisionCard decision={{ ...owner, unavailable_option_indices: [1] }} onAnswer={answer} />);
  expect(screen.getByRole("alert")).toHaveTextContent("原选择已不可用");
  expect(submit()).toBeDisabled();
  fireEvent.click(choice("继续讨论"));
  fireEvent.click(submit());
  expect(await screen.findByText("问题已失效，请核对最新事项。")).toBeVisible();
  expect(screen.queryByRole("radio")).toBeNull();
  expect(screen.getByText(/未提交.*保留补充/)).toBeVisible();
});

it("未确认的分派请求在原选项中保留身份，资格变化后不能重试", () => {
  localStorage.setItem("aw:v1:writes", JSON.stringify([{
    path: "/api/v1/me/decisions/question/answer", method: "POST", key: "original", body: { version: 3, option_index: 0 },
  }]));
  const { rerender } = render(<DecisionCard decision={owner} onAnswer={vi.fn()} />);
  expect(screen.getByRole("button", { name: "重试原答复" })).toBeVisible();
  expect(screen.getByText("原选择会分派任务。")).toBeVisible();
  fireEvent.click(screen.getByText("查看原选项"));
  expect(document.body).not.toHaveTextContent("assign");
  expect(within(screen.getByText("查看原选项").closest("details")!).getByText(/two-member/)).toBeVisible();
  rerender(<DecisionCard decision={{ ...owner, unavailable_option_indices: [0] }} onAnswer={vi.fn()} />);
  expect(screen.queryByRole("button", { name: "重试原答复" })).toBeNull();
  expect(screen.getByText(/原答复已无法核实/)).toBeVisible();
});

it("同一题的错误成员回执不能清掉待确认记录，重试使用同一请求", async () => {
  const receipt = { ...owner, answer_id: "answer", status: "answered", answer_option_index: 1, answer_text: "请附来源" };
  const send = vi.fn()
    .mockResolvedValueOnce(Response.json({ ...receipt, question: { ...owner.question,
      options: [dismiss, { ...owner.question.options![1], member_id: "other" }] } }))
    .mockResolvedValueOnce(Response.json(receipt));
  vi.stubGlobal("fetch", send);
  const answer = vi.fn();
  render(<DecisionCard decision={owner} onAnswer={answer} />);
  type("请附来源");
  fireEvent.click(choice(/two-member/));
  fireEvent.click(submit());
  const retry = await screen.findByRole("button", { name: "重试原答复" });
  expect(answer).not.toHaveBeenCalled();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.getByText(/two-member.*请附来源/)).toBeVisible();
  fireEvent.click(retry);
  expect(await screen.findByText(/答复已保存.*two-member/)).toBeVisible();
  expect(send).toHaveBeenCalledTimes(2);
  expect(send.mock.calls[1][1].headers["Idempotency-Key"]).toBe(send.mock.calls[0][1].headers["Idempotency-Key"]);
  expect(send.mock.calls[1][1].body).toBe(send.mock.calls[0][1].body);
  expect(answer).toHaveBeenCalledOnce();
});
