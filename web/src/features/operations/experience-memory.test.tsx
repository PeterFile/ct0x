import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { BotMemory, MemoryItem } from "../../api/botMemory";
import { ApiError } from "../../api/client";
import type { ApiRequest } from "./shared";

const scope = { project_id: "p", channel_id: "c" };
const source = { bot_id: "proof/reader", source_memory_id: "memo", source_revision: "r3", system_receipt: true };
const memoryPath = "/api/v1/bots/proof%2Freader/memory";
const item: MemoryItem = { id: "memo", origin: "editor", content: "用户选择的私有原文", source_revision: "r3",
  updated_at: "2026-12-26T01:00:00Z" };
const other = { ...item, id: "other", content: "另一条私有原文" };
const experience = { ...scope, id: "exp", original_message_id: "msg", problem: "编号", decision: "附录单独编号",
  component: "引用", applicable_version: "v1" };

function view(load: () => BotMemory, system_receipt = true) {
  const onMessageJump = vi.fn();
  const request = vi.fn(async (url: string) => url === memoryPath ? load() :
    { items: [{ ...experience, memory_source: { ...source, system_receipt } }] });
  const panel = (revision: number) => <OperationsPanel section="experiences" scope={scope} revision={revision}
    members={[]} request={request as ApiRequest} onMessageJump={onMessageJump}
    experiencePage={{ id: experience.id, keyword: "" }} />;
  const { rerender } = render(panel(0));
  return { onMessageJump, request, refresh: () => rerender(panel(1)) };
}

it.each([true, false])("来源标识和原文分别按需核对，消息跳转沿用经验的项目和频道，系统确认记录=%s", async system => {
  const load = vi.fn(() => ({ bot_id: source.bot_id, revision: "r5", items: [other, item] }));
  const { onMessageJump } = view(load, system);
  const summary = await screen.findByText("查看来源记忆");
  expect(screen.getByText(/来自 Bot 记忆/)).toBeVisible();
  expect(screen.getByText(source.bot_id)).not.toBeVisible();
  fireEvent.click(screen.getByText("查看技术标识"));
  expect(screen.getByText(source.bot_id)).toBeVisible();
  expect(screen.getByRole("region", { name: "经验详情" })).toHaveTextContent(/来自 Bot 记忆.*proof\/reader.*memo.*来源版本.*r3/);
  expect(load).not.toHaveBeenCalled();
  fireEvent.click(summary);
  expect(await screen.findByText(item.content)).toBeVisible();
  expect(screen.queryByText(other.content)).toBeNull();
  fireEvent.click(summary);
  expect(screen.queryByText(item.content)).toBeNull();
  const label = system ? "查看系统确认记录" : "查看原始消息";
  expect(screen.queryByRole("button", { name: system ? "查看原始消息" : "查看系统确认记录" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: label }));
  expect(onMessageJump).toHaveBeenCalledWith({ ...scope, message_id: "msg" });
  expect(load).toHaveBeenCalledTimes(1);
});

it.each([{ source_revision: "r4" }, { revoked: true }, { issue: "expired" as const }, { project_id: "q" },
  { project_id: "p", channel_id: "elsewhere" }, { id: "new" }])("原记忆已变更或不可用时不展示替代原文 %j", async change => {
  view(() => ({ bot_id: source.bot_id, revision: "r6", items: [{ ...item, ...change }, other] }));
  fireEvent.click(await screen.findByText("查看来源记忆"));
  expect(await screen.findByText(/按来源版本核对/)).toBeVisible();
  expect(screen.queryByText(item.content)).toBeNull();
  expect(screen.queryByText(other.content)).toBeNull();
  fireEvent.click(screen.getByText("查看技术标识"));
  expect(screen.getByText(source.source_revision)).toBeVisible();
  expect(screen.getByText(experience.decision)).toBeVisible();
});

it("更新后不保留未核实的旧原文，读取失败或 Bot 不符可重试", async () => {
  let attempt = 0;
  const { refresh } = view(() => {
    if (++attempt === 2) throw new ApiError(503, { code: "unavailable", message: "暂不可读" });
    return { bot_id: attempt === 3 ? "different" : source.bot_id, revision: "r5", items: [item] };
  });
  fireEvent.click(await screen.findByText("查看来源记忆"));
  expect(await screen.findByText(item.content)).toBeVisible();
  refresh();
  await screen.findByText("暂不可读");
  expect(screen.queryByText(item.content)).toBeNull();
  const retry = () => fireEvent.click(screen.getByRole("button", { name: "重新读取来源记忆" }));
  retry();
  await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("记忆与来源 Bot 不符"));
  expect(screen.queryByText(item.content)).toBeNull();
  retry();
  expect(await screen.findByText(item.content)).toBeVisible();
});
