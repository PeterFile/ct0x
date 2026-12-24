import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";
import { stubDialogMethods } from "../../test/dialog";

stubDialogMethods();

const scope = { project_id: "project", channel_id: "other-channel" };
const created_at = "2026-12-12T10:00:00Z";
const trigger = { ...scope, id: "from-user", sender_id: "user", source_kind: "local_user_chat", content: "同文", created_at };
const reply = { ...scope, id: "sent", sender_id: "worker", source_kind: "member", content: "同文", created_at };
const item = { ...scope, id: "turn", member_id: "worker", member_name: "同事", state: "succeeded", trust: "trusted_local", created_at };
const detail = { ...item, trigger, reply, reply_message_id: reply.id,
  receipt: { state: "succeeded", text: "未发送的回执", phases: [{ phase: "thinking", sequence: 1, started_at: created_at }] } };
const measurement = { ...item, message_id: trigger.id, reply_message_id: reply.id, stats: {
  tool_calls: 0, failed_tools: 0, failed_runs: 0, incomplete_tool_runs: 0, incomplete_usage_runs: 0,
  usage: { input: 1, output: 2, cache_read: 0, cache_write: 0, calls: 1, aggregates: 0, unknown_costs: 1, unknown_cache_writes: 0 },
} };
const graph = { ...scope, run_id: item.id, runs: [measurement] };

async function open(changes = {}, trace: () => Promise<unknown> = async () => graph) {
  const jump = vi.fn();
  const read = vi.fn(trace);
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/trace")) return read();
    if (path.endsWith("/turn")) return { ...detail, ...changes };
    return { items: [item] };
  });
  const panel = (revision: number) => <OperationsPanel section="runs" members={[]} request={request as ApiRequest}
    revision={revision} onMessageJump={jump} />;
  const { rerender } = render(panel(1));
  fireEvent.click(await screen.findByRole("button", { name: /已完成/ }));
  await screen.findByRole("region", { name: "运行详情" });
  return { jump, read, refresh: () => rerender(panel(2)) };
}

async function traceDialog(entry?: HTMLElement) {
  if (entry) await act(async () => { fireEvent.click(entry); });
  else await screen.findByRole("button", { name: "收起追踪" });
  await act(() => vi.dynamicImportSettled());
  return within(await screen.findByRole("dialog", { name: "追踪" }));
}

it("日志仅在点击后核对触发消息和本轮身份，回到发言所在频道", async () => {
  const { jump, read } = await open();
  expect(read).not.toHaveBeenCalled();
  fireEvent.click(await screen.findByRole("button", { name: "定位触发消息" }));
  await waitFor(() => expect(jump).toHaveBeenCalledWith({ ...scope, message_id: trigger.id }));
  expect(jump).toHaveBeenCalledTimes(1);
});

it("按实际显示位置分别定位主频道触发和子区回复，不用任务标识代替子区", async () => {
  const { jump, read } = await open({
    trigger: { ...trigger, task_id: "task" },
    reply: { ...reply, task_id: "task", subarea_id: "area" },
  });
  fireEvent.click(await screen.findByRole("button", { name: "定位触发消息" }));
  await waitFor(() => expect(jump).toHaveBeenCalledExactlyOnceWith({ ...scope, message_id: trigger.id }));
  const dialog = await traceDialog(screen.getByRole("button", { name: "查看追踪" }));
  fireEvent.click(dialog.getByRole("button", { name: "定位成员回复" }));
  expect(jump).toHaveBeenLastCalledWith({ ...scope, subarea_id: "area", message_id: reply.id });
  expect(jump).toHaveBeenCalledTimes(2);
  expect(read).toHaveBeenCalledTimes(2);
});

it("触发消息与最近发言各自携带核实过的子区", async () => {
  const { jump } = await open({ trigger: { ...trigger, subarea_id: "first" }, reply: undefined, reply_message_id: undefined,
    messages: [{ ...reply, subarea_id: "second" }, { ...reply, id: "older" }] },
    async () => ({ ...graph, runs: [{ ...measurement, reply_message_id: undefined }] }));
  fireEvent.click(await screen.findByRole("button", { name: "定位最近发言" }));
  await waitFor(() => expect(jump).toHaveBeenCalledWith({ ...scope, message_id: reply.id, subarea_id: "second" }));
  fireEvent.click(screen.getByRole("button", { name: "定位触发消息" }));
  await waitFor(() => expect(jump).toHaveBeenLastCalledWith({ ...scope, message_id: trigger.id, subarea_id: "first" }));
  expect(jump).toHaveBeenCalledTimes(2);
});

it("追踪内复用公开记录，优先定位已发送答复而非工具发言或回执", async () => {
  const { jump, read } = await open({ messages: [{ ...reply, id: "tool" }] });
  const dialog = await traceDialog(await screen.findByRole("button", { name: "查看追踪" }));
  expect(dialog.queryByText("未发送的回执")).toBeNull();
  fireEvent.click(dialog.getByRole("button", { name: "定位成员回复" }));
  expect(jump).toHaveBeenCalledWith({ ...scope, message_id: reply.id });
  expect(read).toHaveBeenCalledTimes(1);
});

it("仅通过工具发言时定位最后一条真实发言", async () => {
  const { jump } = await open({ reply: undefined, reply_message_id: undefined,
    messages: [reply, { ...reply, id: "older" }] }, async () => ({ ...graph, runs: [{ ...measurement, reply_message_id: undefined }] }));
  fireEvent.click(await screen.findByRole("button", { name: "定位最近发言" }));
  await waitFor(() => expect(jump).toHaveBeenCalledWith({ ...scope, message_id: reply.id }));
});

it.each([
  { trigger: undefined, reply: undefined, messages: [reply] },
  { trigger: { ...trigger, channel_id: "other" }, reply: { ...reply, sender_id: "another" } },
  { trigger: { ...trigger, project_id: "other" }, reply: { ...reply, channel_id: "other" } },
  { trigger: undefined, reply_message_id: "mismatch" },
  { trigger: undefined, reply: undefined, reply_message_id: undefined, messages: [{ ...reply, source_kind: "platform" }] },
])("不根据不完整、越域或身份不符的消息生成入口 %#", async changes => {
  const { read } = await open(changes);
  await screen.findByRole("list", { name: "运行时间线" });
  expect(screen.queryByRole("button", { name: /^定位/ })).toBeNull();
  expect(read).not.toHaveBeenCalled();
});

it.each([
  { run_id: "other" }, { project_id: "other" }, { channel_id: "other" },
  { runs: [{ ...measurement, member_id: "another" }] }, { runs: [{ ...measurement, reply_message_id: "other" }] },
])("拒绝与真实追踪身份不符的定位 %#", async mismatch => {
  const { jump } = await open({}, async () => ({ ...graph, ...mismatch }));
  fireEvent.click(await screen.findByRole("button", { name: "定位成员回复" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("无法定位");
  expect(jump).not.toHaveBeenCalled();
});

it("收起追踪中止本次查看，拒绝或迟到时不打开，复查成功后回到原按钮", async () => {
  let finish!: (value: unknown) => void;
  const pending = new Promise(resolve => { finish = resolve; });
  const { jump, read } = await open({}, vi.fn().mockReturnValueOnce(pending)
    .mockRejectedValueOnce({ status: 403 }).mockResolvedValueOnce(graph));
  const openTrace = await screen.findByRole("button", { name: "查看追踪" });
  fireEvent.click(openTrace);
  expect(openTrace).toHaveAccessibleName("收起追踪");
  expect(openTrace).toHaveAttribute("aria-busy", "true");
  expect(screen.queryByText("正在读取追踪…")).toBeNull();
  expect(screen.queryByText("正在打开追踪…")).toBeNull();
  expect(screen.queryByRole("dialog")).toBeNull();
  fireEvent.click(openTrace);
  await act(async () => finish(graph));
  expect(openTrace).toHaveAccessibleName("查看追踪");
  expect(openTrace).not.toHaveAttribute("aria-busy");
  expect(screen.queryByText("正在读取追踪…")).toBeNull();
  expect(screen.queryByText("正在打开追踪…")).toBeNull();
  expect(screen.queryByRole("dialog")).toBeNull();
  fireEvent.click(openTrace);
  expect(await screen.findByRole("alert")).toHaveTextContent("本轮追踪不可用，无法核对来源或查看权限。");
  expect(openTrace).not.toHaveAttribute("aria-busy");
  expect(screen.getByRole("list", { name: "运行时间线" })).toBeVisible();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(openTrace).toHaveAccessibleName("收起追踪");
  fireEvent.click(openTrace);
  expect(screen.queryByRole("alert")).toBeNull();
  const dialog = await traceDialog(openTrace);
  expect(dialog.getByRole("button", { name: "关闭追踪" }).closest("dialog")?.parentElement).toBe(document.body);
  expect(screen.queryByText("正在打开追踪…")).toBeNull();
  fireEvent.click(dialog.getByRole("button", { name: "关闭追踪" }));
  expect(openTrace).toHaveFocus();
  expect(openTrace).toHaveAttribute("aria-expanded", "false");
  expect(read).toHaveBeenCalledTimes(3);
  expect(jump).not.toHaveBeenCalled();
});

it("授权变化中止未完成的定位，撤权后不再进入原频道", async () => {
  let finish!: (value: unknown) => void;
  const pending = new Promise(resolve => { finish = resolve; });
  const { jump, refresh } = await open({}, vi.fn().mockReturnValueOnce(pending).mockRejectedValueOnce({ status: 404 }));
  fireEvent.click(await screen.findByRole("button", { name: "定位触发消息" }));
  expect(screen.getByRole("button", { name: "定位成员回复" })).toBeDisabled();
  refresh();
  await act(async () => finish(graph));
  fireEvent.click(await screen.findByRole("button", { name: "定位触发消息" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("无法定位");
  expect(jump).not.toHaveBeenCalled();
});

it.each([
  { id: "other" }, { project_id: "other" }, { channel_id: "other" }, { member_id: "another" },
])("运行详情与选中的记录不符时不展示错误的消息或入口 %#", async mismatch => {
  const { jump } = await open(mismatch);
  expect(await screen.findByRole("alert")).toHaveTextContent("无法核对所选运行");
  expect(screen.queryByText("同文")).toBeNull();
  expect(screen.queryByRole("button", { name: /^定位/ })).toBeNull();
  expect(jump).not.toHaveBeenCalled();
});

it.each(["worker", "another"])("头像直达的轮次未在第一页时也按成员身份核对 %s", async member => {
  const jump = vi.fn();
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/turn/trace")) return graph;
    if (path.endsWith("/turn")) return detail;
    return { items: [] };
  });
  render(<OperationsPanel section="runs" members={[]} request={request as ApiRequest} revision={1} onMessageJump={jump}
    focusedRun={{ id: item.id, name: item.member_name, member, target: "timeline" }} />);
  if (member !== item.member_id) {
    expect(await screen.findByRole("alert")).toHaveTextContent("无法核对所选运行");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.queryByRole("button", { name: /^定位/ })).toBeNull();
    expect(jump).not.toHaveBeenCalled();
    return;
  }
  const dialog = await traceDialog();
  fireEvent.click(dialog.getByRole("button", { name: "定位成员回复" }));
  expect(jump).toHaveBeenCalledWith({ ...scope, message_id: reply.id });
  expect(request.mock.calls.filter(([path]) => path.endsWith("/trace"))).toHaveLength(1);
});

it("同文的队友回复只定位到选中轮次，返回协作全程后收起入口", async () => {
  const jump = vi.fn();
  const peer = { ...measurement, id: "peer", member_id: "reviewer", member_name: "复核", reply_message_id: "peer-reply" };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/turn/trace")) return { ...graph, links: [], stats: measurement.stats, runs: [measurement, peer] };
    if (path.endsWith("/turn")) return detail;
    if (path.endsWith("/peer")) return { ...peer, trigger, reply: { ...reply, id: peer.reply_message_id, sender_id: peer.member_id } };
    return { items: [item] };
  });
  render(<OperationsPanel section="runs" members={[]} request={request as ApiRequest} revision={1} onMessageJump={jump} />);
  fireEvent.click(await screen.findByRole("button", { name: /已完成/ }));
  const dialog = await traceDialog(await screen.findByRole("button", { name: "查看追踪" }));
  fireEvent.change(dialog.getByLabelText("切换追踪轮次"), { target: { value: peer.id } });
  fireEvent.click(await dialog.findByRole("button", { name: "定位成员回复" }));
  expect(jump).toHaveBeenCalledExactlyOnceWith({ ...scope, message_id: peer.reply_message_id });
  fireEvent.click(dialog.getByRole("button", { name: "协作全程" }));
  expect(dialog.queryByRole("button", { name: /定位成员回复|定位触发消息/ })).toBeNull();
  expect(request.mock.calls.filter(([path]) => path.endsWith("/trace"))).toHaveLength(1);
});
