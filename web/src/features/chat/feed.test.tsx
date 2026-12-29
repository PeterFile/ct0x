import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { markMessageUpdated } from "../../api/events";
import { useFeed } from "./history";
import type { Message } from "../../api/types";

const path = "/api/v1/projects/p/channels/c";
const original: Message = {
  project_id: "p", channel_id: "c", sender_id: "user", source_kind: "local_user_chat", created_at: "2026-12-20T00:00:00Z",
  id: "one", sequence: 1, content: "原消息", route: { status: "unavailable" },
};
const page = (...items: Message[]) => Response.json({ items });

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("首批消息尚未返回时合并多条通知，首批返回后增量补齐", async () => {
  let release!: (value: Response) => void;
  const incoming = { ...original, id: "two", sequence: 2, content: "查询时写入" };
  const read = vi.fn().mockReturnValueOnce(new Promise(done => { release = done; })).mockResolvedValueOnce(page(incoming));
  vi.stubGlobal("fetch", read);
  const { result, rerender } = renderHook(revision => useFeed(path, revision, true), { initialProps: 0 });
  rerender(1);
  rerender(2);
  expect(read).toHaveBeenCalledTimes(1);
  await act(async () => release(page(original)));
  expect(result.current.items).toEqual([original, incoming]);
  expect(read).toHaveBeenCalledTimes(2);
  expect(read.mock.calls[1][0]).toContain("after_sequence=1");
});

it("回放重置后校准可见旧消息的最终状态，保持新增消息和读取顺序", async () => {
  const settled: Message = { ...original, route: { status: "resolved", queue_state: "settled" } };
  const latest = { ...original, id: "last", sequence: 5, content: "恢复后" };
  let reset = 0;
  vi.stubGlobal("fetch", async (input: string) => {
    const params = new URL(input, "http://localhost").searchParams;
    if (params.has("after_sequence")) return page(latest);
    if (params.get("message_id") === "one") return page(settled);
    return reset ? page(latest, settled) : page(original);
  });
  const { result, rerender } = renderHook(revision => useFeed(path, revision, true, undefined, undefined, reset), { initialProps: 0 });
  await act(async () => {});
  expect(result.current.items).toEqual([original]);
  reset++;
  await act(async () => rerender(1));
  expect(result.current.items).toEqual([settled, latest]);
});

it("首批消息读取期间旧消息收到归档通知，短暂中断后仍能核对", async () => {
  vi.useFakeTimers();
  let release!: (value: Response) => void;
  const archived = { ...original, route: { ...original.route!, archived: true } };
  const read = vi.fn().mockReturnValueOnce(new Promise(done => { release = done; }))
    .mockResolvedValueOnce(page())
    .mockResolvedValueOnce(Response.json({}, { status: 503 }))
    .mockResolvedValueOnce(page())
    .mockResolvedValueOnce(page(archived));
  vi.stubGlobal("fetch", read);
  const { result, rerender } = renderHook(revision => useFeed(path, revision, true), { initialProps: 0 });
  markMessageUpdated(path, original.id);
  rerender(1);
  await act(async () => release(page(original)));
  expect(result.current.failure).toBeTruthy();
  expect(result.current.items).toEqual([original]);
  await act(async () => vi.advanceTimersByTimeAsync(2000));
  expect(result.current.failure).toBe("");
  expect(result.current.items).toEqual([archived]);
  expect(read.mock.calls[4][0]).toContain("message_id=one");
});

it("个人私聊允许投影省略空项目，拒绝其他项目和频道的消息", async () => {
  const { project_id, channel_id, ...rest } = original;
  const message = { ...rest, direct_chat_id: "personal" };
  vi.stubGlobal("fetch", async () => Response.json({ items: [message, { ...message, project_id, id: "other" }] }));
  const { result } = renderHook(() => useFeed("/api/v1/direct-chats/personal", 0, true, undefined, ""));
  await act(async () => {});
  expect(result.current.items).toEqual([message]);
  act(() => result.current.add([{ ...original, id: "channel", channel_id }]));
  expect(result.current.items).toEqual([message]);
});
