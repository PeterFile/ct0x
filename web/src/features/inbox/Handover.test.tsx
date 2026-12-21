import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision, Member, Task } from "../../api/types";
import { DecisionCard } from "./Inbox";
import { validHandover } from "./Handover";

const scope = { project_id: "p", channel_id: "c" };
const now = "2026-12-01T00:00:00Z";
const task: Task = { ...scope, id: "t", status: "running", revision: 4, created_at: now, title: "核对统计口径" };
const active: Decision = {
  ...scope, id: "q", task_id: "t", task_revision: 4, assignment_id: "assigned", kind: "handover", status: "open",
  author_member_id: "user", owner_member_id: "a", source_message_id: "source", relay: "task_owner", version: 2, created_at: now,
  question: { text: "确认由 小周 接手核对统计口径", action: "handover_task", facts: "请小周接手。",
    options: [{ label: "确认接手", effect: "handover", member_id: "b" }, { label: "保持当前负责人", effect: "dismiss" }] },
};
const departed: Decision = { ...active, id: "leave", author_member_id: "platform",
  question: { action: "handover_task", text: "选择新负责人或取消任务",
    options: [{ label: "转交协调员", member_id: "b", effect: "handover" }, { label: "取消任务", effect: "cancel" }] } };
const member = (id: string, name: string, fields?: Partial<Member>): Member => ({
  ...scope, id, name, role: "整理", status: "active", lifecycle: "temporary", join_kind: "manual", created_at: now, ...fields,
});
const members = [member("a", "小林"), member("b", "小周"), member("d", "小雨", { task_id: "t" }),
  member("e", "小夏", { lifecycle: "permanent" }), member("f", "小顾", { status: "left" }),
  member("g", "小郭", { task_id: "other" }), member("h", "小李", { channel_id: "elsewhere" })];
const submit = () => screen.getByRole("button", { name: "提交答复" });
const select = (name: RegExp) => fireEvent.click(screen.getByRole("radio", { name }));
const checkbox = () => screen.getByRole("checkbox", { name: /转为固定成员/ });
const note = (value: string) => fireEvent.change(screen.getByRole("textbox"), { target: { value } });
afterEach(() => { localStorage.clear(); vi.unstubAllGlobals(); });

it("在任交接只有指定接手人和保持现任，说明不能代替选择，改选不会发出转固定请求", async () => {
  const send = vi.fn().mockResolvedValue({ ...active, status: "answered", answer_option_index: 1, answer_text: "先不更换" });
  render(<DecisionCard decision={active} task={task} members={members} request={send} onAnswer={vi.fn()} />);
  expect(screen.getByRole("heading", { name: "确认由 小周 接手「核对统计口径」？" })).toBeVisible();
  expect(screen.getByText("现任负责人 小林")).toBeVisible();
  expect(screen.getByText("请小周接手。")).toBeVisible();
  expect(screen.queryByRole("combobox")).toBeNull();
  expect(screen.queryByText(/取消任务/)).toBeNull();
  expect(screen.getAllByRole("radio")).toHaveLength(2);
  note("先不更换");
  expect(submit()).toBeDisabled();
  select(/确认接手/);
  fireEvent.click(checkbox());
  expect(screen.getByText(/交给小周接手并转为固定成员/)).toBeVisible();
  select(/保持当前负责人/);
  expect(screen.queryByRole("checkbox")).toBeNull();
  fireEvent.click(submit());
  await screen.findByText(/答复已保存/);
  expect(send.mock.calls[0][1].body).toEqual({ version: 2, option_index: 1, text: "先不更换" });
});

it("离任改派按频道和任务限制名单，改变接手人后必须重新勾选，取消操作始终单列", async () => {
  const send = vi.fn().mockResolvedValue({ ...departed, status: "answered", answer_text: "继续原要求" });
  render(<DecisionCard decision={departed} members={members} task={task} request={send} onAnswer={vi.fn()} />);
  expect(screen.getByRole("heading", { name: "负责人已退出。请选择新负责人或取消「核对统计口径」。" })).toBeVisible();
  expect(screen.getAllByRole("option").map(row => row.textContent)).toEqual(["选择成员", "小周", "小雨", "小夏"]);
  expect(submit()).toBeDisabled();
  expect(screen.getByRole("radio", { name: /取消任务/ })).not.toBeChecked();
  select(/转交协调员/);
  fireEvent.click(checkbox());
  const choose = (value: string) => fireEvent.change(screen.getByRole("combobox"), { target: { value } });
  choose("d");
  expect(checkbox()).not.toBeChecked();
  expect(screen.getByRole("radio", { name: /转交协调员/ })).not.toBeChecked();
  choose("e");
  expect(screen.queryByRole("checkbox")).toBeNull();
  select(/取消任务/);
  expect(screen.getByRole("combobox")).toHaveValue("");
  expect(screen.getByRole("button", { name: "确认取消任务" })).toBeEnabled();
  expect(screen.getByText("提交后将终止这项任务。")).toBeVisible();
  note("继续原要求");
  fireEvent.click(screen.getByRole("button", { name: "清除选择" }));
  expect(submit()).toBeDisabled();
  expect(screen.getByRole("textbox")).toHaveValue("继续原要求");
  choose("d");
  fireEvent.click(checkbox());
  fireEvent.click(submit());
  await screen.findByText(/答复已保存/);
  expect(send.mock.calls[0][1].body).toEqual({ version: 2, member_id: "d", permanent: true, text: "继续原要求" });
});

it("离任选人列表失败可重读，预设在读取失败期间仍可操作", async () => {
  const send = vi.fn().mockRejectedValueOnce(new Error("离线")).mockResolvedValueOnce({ items: members });
  render(<DecisionCard decision={departed} request={send} onAnswer={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "从原频道选择成员" }));
  const retry = await screen.findByRole("button", { name: "重新读取频道成员" });
  expect(screen.getByRole("alert")).toHaveTextContent(/原频道成员读取失败/);
  expect(screen.getByRole("radio", { name: /取消任务/ })).not.toBeChecked();
  fireEvent.click(retry);
  await screen.findByRole("combobox");
  expect(send.mock.calls.map(call => call[0])).toEqual(Array(2).fill("/api/v1/projects/p/channels/c/members?limit=100"));
});

it("交接重试拒绝串人、失效选项、越区、文字替代和错误的转固定请求", () => {
  const accept = { version: 2, option_index: 0, member_id: "b", permanent: true };
  expect(validHandover(active, accept, members)).toBe(true);
  expect(validHandover(active, { ...accept, member_id: "d" }, members)).toBe(false);
  expect(validHandover(active, { version: 2, member_id: "d" }, members)).toBe(false);
  expect(validHandover(departed, { version: 2, text: "另选" }, members)).toBe(false);
  expect(validHandover(departed, { version: 2, member_id: "h" }, members)).toBe(false);
  expect(validHandover(departed, { version: 2, member_id: "e", permanent: true }, members)).toBe(false);
  expect(validHandover({ ...departed, unavailable_option_indices: [0] }, accept, members)).toBe(false);
  expect(validHandover(departed, { ...accept, option_index: 1 }, members)).toBe(false);
});

it("选择取消任务后单独确认，不携带上一次的接手人和固定身份", async () => {
  const send = vi.fn().mockResolvedValue({ ...departed, status: "answered", answer_option_index: 1, answer_text: "取消任务" });
  render(<DecisionCard decision={departed} members={members} task={task} request={send} onAnswer={vi.fn()} />);
  select(/转交协调员/);
  fireEvent.click(checkbox());
  select(/取消任务/);
  expect(send).not.toHaveBeenCalled();
  expect(screen.queryByRole("checkbox")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "确认取消任务" }));
  await screen.findByText("答复已保存 · 取消任务");
  expect(send).toHaveBeenCalledTimes(1);
  expect(send.mock.calls[0][1].body).toEqual({ version: 2, option_index: 1 });
});
