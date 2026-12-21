import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { ConstraintImpact, Message } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { ConstraintNotice, useConstraintNotices } from "./ConstraintNotice";

stubDialogMethods();

const path = "/api/v1/projects/p/channels/c";
const scope = { project_id: "p", channel_id: "c" };
const original: Message = {
  ...scope, id: "notice", sequence: 3, source_kind: "platform", sender_id: "platform", task_id: "t", subarea_id: "t",
  content: "任务约束已更新，请按最新要求继续工作", created_at: "2026-12-19T03:00:00Z",
};
const impact: ConstraintImpact = {
  id: "impact", ref_id: "input", input_id: "input", task_id: "t", task_revision: 2, kind: "constraint_confirmed",
  notice_message_id: "notice", created_at: original.created_at,
};
const task = { ...scope, id: "t", title: "核对合计", revision: 3, impacts: [impact] };
const input = { ...scope, id: "input", content: "再加上来源。", task_id: "t", task_revision: 2, source_message_id: "source",
  constraint: "保留两位小数。", before_constraint: "保留一位小数。", before_revision: 0, after_revision: 1 };
const match = { impact, title: task.title };
const trigger = () => screen.getByRole("button", { name: "查看变更" });

function List({ messages, area = "t" }: { messages: Message[]; area?: string }) {
  const links = useConstraintNotices(path, area, messages);
  return <>{messages.map(message => {
    const link = links.get(message.id);
    return link && <ConstraintNotice key={message.id} match={link} message={message} />;
  })}</>;
}

afterEach(() => vi.unstubAllGlobals());

it("同文普通消息、其他频道、引用和主频道不读取约束，多个通知只核对一次任务", async () => {
  const get = vi.fn(async (_url: string) => Response.json({ ...task, impacts: [
    impact, { ...impact, id: "second", notice_message_id: "second", input_id: "second", ref_id: "second" },
  ] }));
  vi.stubGlobal("fetch", get);
  const messages: Message[] = [
    { ...original, source_kind: "member", sender_id: "a" },
    { ...original, channel_id: "other" }, { ...original, task_id: "other" }, { ...original, sender_id: "a" },
    { ...original, content: original.content + "。" }, { ...original, reply_to_message_id: "older" },
    { ...original, task_id: undefined, subarea_id: undefined },
  ];
  const { rerender } = render(<List messages={messages} />);
  rerender(<List area="" messages={[original]} />);
  expect(get).not.toHaveBeenCalled();
  const notices = [original, { ...original, id: "second", sequence: 5 }];
  rerender(<List messages={notices} />);
  expect(await screen.findAllByRole("button", { name: "查看变更" })).toHaveLength(2);
  rerender(<List messages={[...notices, { ...original, id: "later", sequence: 6, content: "普通消息" }]} />);
  expect(get).toHaveBeenCalledOnce();
  expect(get.mock.calls[0][0]).toBe(path + "/tasks/t");
});

it.each([
  { ...task, project_id: "other" }, { ...task, id: "other" }, { ...task, revision: 1 },
  { ...task, impacts: [impact, { ...impact, id: "second" }] },
  ...[{ task_id: "other" }, { ref_id: "other" }, { notice_message_id: "other" }, { kind: "other" }]
    .map(fields => ({ ...task, impacts: [{ ...impact, ...fields }] })),
])("不把错对象、歧义和其他变更当作确认的约束 %#", async details => {
  const get = vi.fn(async () => Response.json(details));
  vi.stubGlobal("fetch", get);
  await act(async () => { render(<List messages={[original]} />); });
  expect(get).toHaveBeenCalledOnce();
  expect(screen.queryByRole("button")).toBeNull();
});

it("关闭变更会取消尚未完成的读取，不继续翻页", async () => {
  let done!: (response: Response) => void;
  const get = vi.fn((_url: string, _options: RequestInit) => new Promise<Response>(resolve => { done = resolve; }));
  vi.stubGlobal("fetch", get);
  render(<ConstraintNotice message={original} match={match} />);
  fireEvent.click(trigger());
  expect(screen.getByRole("status")).toHaveTextContent("正在查找");
  const signal = get.mock.calls[0][1].signal;
  fireEvent.click(screen.getByRole("button", { name: "关闭" }));
  await waitFor(() => expect(signal?.aborted).toBe(true));
  await act(async () => done(Response.json({ items: [], next_cursor: "older" })));
  expect(get).toHaveBeenCalledOnce();
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("点开后按输入身份翻页，对照约束版本和任务版本，读完回到原位置", async () => {
  const get = vi.fn()
    .mockResolvedValueOnce(Response.json({ items: [{ ...input, id: "other", content: "弄错对象" }], next_cursor: "next" }))
    .mockResolvedValueOnce(Response.json({ items: [input] }));
  vi.stubGlobal("fetch", get);
  render(<ConstraintNotice message={original} match={match} />);
  expect(get).not.toHaveBeenCalled();
  fireEvent.click(trigger());
  expect(await screen.findByText(input.content)).toBeVisible();
  expect(get.mock.calls.map(([url]) => url)).toEqual([
    path + "/tasks/t/work-inputs?limit=100", path + "/tasks/t/work-inputs?limit=100&before=next",
  ]);
  expect(screen.queryByText("弄错对象")).toBeNull();
  expect(screen.getByText("原约束 · 版本 0")).toBeVisible();
  expect(screen.getByText("新约束 · 版本 1")).toBeVisible();
  expect(screen.getByText(/任务版本 2/)).toBeVisible();
  expect(screen.queryByText(/已恢复|替换约束|追加约束/)).toBeNull();
  fireEvent.click(screen.getByText("查看技术标识"));
  expect(screen.getByText(original.id)).toBeVisible();
  expect(screen.getByText(original.content)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "关闭" }));
  await waitFor(() => expect(trigger()).toHaveFocus());
});

it("读取失败、重复游标、错误输入可重试，未取得原约束时不猜原值", async () => {
  const get = vi.fn()
    .mockResolvedValueOnce(Response.json({ error: { message: "不可读取" } }, { status: 403 }))
    .mockResolvedValueOnce(Response.json({ items: [], next_cursor: "same" }))
    .mockResolvedValueOnce(Response.json({ items: [], next_cursor: "same" }))
    .mockResolvedValueOnce(Response.json({ items: [{ ...input, channel_id: "other" }] }))
    .mockResolvedValueOnce(Response.json({ items: [{ ...input, before_constraint: undefined, before_revision: undefined }] }));
  vi.stubGlobal("fetch", get);
  render(<ConstraintNotice message={original} match={match} />);
  fireEvent.click(trigger());
  expect(await screen.findByRole("alert")).toHaveTextContent("不可读取");
  for (const count of [3, 4]) {
    fireEvent.click(screen.getByText("重新查找"));
    expect(await screen.findByRole("alert")).toHaveTextContent("没有找到可核实的工作输入");
    expect(screen.getByText(original.content)).toBeVisible();
    expect(get).toHaveBeenCalledTimes(count);
    expect(screen.queryByText(input.content)).toBeNull();
  }
  fireEvent.click(screen.getByText("重新查找"));
  expect(await screen.findByText("记录未提供原约束。")).toBeVisible();
  expect(screen.queryByText(/版本 0/)).toBeNull();
});
