import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { diagnosticReport } from "./diagnostics";
import { eventRevision, useEvents } from "./events";
import { useQuery } from "./queries";
import { useWorkspaceChanges } from "../features/changes/useWorkspaceChanges";
import type { ApiRequest } from "./client";

class Source extends EventTarget {
  static sources: Source[] = [];
  onopen?: () => void;
  onerror?: () => void;
  closed = false;
  constructor(readonly url: string) {
    super();
    Source.sources.push(this);
  }
  close() { this.closed = true; }
  snapshot(sequence: number, branch: string) {
    const data = JSON.stringify({ project_id: "p", sequence, branch, is_git: true, live: true, files: [] });
    this.dispatchEvent(new MessageEvent("workspace_changes", { data }));
  }
}

beforeEach(() => {
  Source.sources = [];
  vi.useFakeTimers();
  vi.stubGlobal("EventSource", Source);
});

afterEach(() => {
  localStorage.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it.each(["", "previous.200"])("订阅建立后重查首屏，游标 %s 不证明页面已更新", async cursor => {
  localStorage.setItem("aw:v1:event-cursor", JSON.stringify(cursor));
  let channels = ["项目一"];
  vi.stubGlobal("fetch", async () => Response.json(channels));
  const { result } = renderHook(() => {
    const { changes } = useEvents();
    return useQuery<string[]>("/api/v1/conversations", changes.reset);
  });
  await act(async () => {});
  expect(result.current.data).toEqual(["项目一"]);
  channels = ["项目二", ...channels];
  await act(async () => Source.sources[0].onopen?.());
  expect(result.current.data).toEqual(["项目二", "项目一"]);
});

it("无游标重连、切网与前台恢复都从已注册的订阅更新，旧连接不再生效", async () => {
  const { result } = renderHook(() => useEvents());
  const first = Source.sources[0];
  act(() => first.onopen?.());
  const initial = result.current.changes.reset;
  act(() => first.onerror?.());
  act(() => vi.advanceTimersByTime(500));
  const second = Source.sources[1];
  act(() => second.onopen?.());
  expect(result.current.changes.reset).toBeGreaterThan(initial);
  act(() => window.dispatchEvent(new Event("online")));
  expect(second.closed).toBe(true);
  const third = Source.sources[2];
  act(() => third.onopen?.());
  const synced = result.current.changes.reset;
  const hidden = vi.spyOn(document, "hidden", "get");
  try {
    hidden.mockReturnValue(true);
    act(() => document.dispatchEvent(new Event("visibilitychange")));
    expect(third.closed).toBe(true);
    hidden.mockReturnValue(false);
    act(() => document.dispatchEvent(new Event("visibilitychange")));
    act(() => Source.sources[3].onopen?.());
    expect(result.current.changes.reset).toBeGreaterThan(synced);
    act(() => third.onerror?.());
    expect(result.current.status).toBe("live");
  } finally {
    hidden.mockRestore();
  }
});

it("服务端回放溢出或重启后重查已更新过的资源，保留新纪元游标", async () => {
  const read = vi.fn(async () => Response.json(["目录"]));
  vi.stubGlobal("fetch", read);
  renderHook(() => {
    const { changes } = useEvents();
    return useQuery("/api/v1/projects", eventRevision(changes, "project"));
  });
  const source = Source.sources[0];
  await act(async () => source.onopen?.());
  const emit = (type: string, id: string) => act(async () => {
    source.dispatchEvent(new MessageEvent(type, { lastEventId: id, data: JSON.stringify({ type, id }) }));
    await vi.advanceTimersByTimeAsync(40);
  });
  await emit("project", "old.1");
  const before = read.mock.calls.length;
  await emit("reset", "old.300");
  expect(read).toHaveBeenCalledTimes(before + 1);
  await emit("reset", "new.0");
  expect(read).toHaveBeenCalledTimes(before + 2);
  expect(localStorage.getItem("aw:v1:event-cursor")).toBe('"new.0"');
});

it("查询失败时保留刷新需求，不依赖下一条通知", async () => {
  const read = vi.fn().mockResolvedValueOnce(Response.json(["旧列表"]))
    .mockResolvedValueOnce(Response.json({}, { status: 503 }))
    .mockResolvedValueOnce(Response.json(["新列表"]));
  vi.stubGlobal("fetch", read);
  const { result, rerender } = renderHook(revision => useQuery<string[]>("/api/v1/me/inbox", revision), { initialProps: 1 });
  await act(async () => {});
  await act(async () => rerender(2));
  expect(result.current.data).toEqual(["旧列表"]);
  expect(result.current.error).toBeTruthy();
  await act(async () => vi.advanceTimersByTimeAsync(2000));
  expect(result.current.data).toEqual(["新列表"]);
  expect(result.current.error).toBeUndefined();
  expect(read).toHaveBeenCalledTimes(3);
});

it("工作区变更流收到帧后丢弃迟到的查询结果", async () => {
  let resolve!: (value: unknown) => void;
  const request = (() => new Promise<unknown>(done => { resolve = done; })) as ApiRequest;
  const { result } = renderHook(() => useWorkspaceChanges({ projectId: "p", revision: 1, request }));
  act(() => Source.sources[0].snapshot(11, "new"));
  expect(result.current.data?.branch).toBe("new");
  await act(async () => resolve({ project_id: "p", sequence: 10, branch: "old", files: [] }));
  expect(result.current.data?.branch).toBe("new");
});

it("主机重启后接受新工作区流的低序号，拒绝同连接倒退和已断开的帧", async () => {
  const request = (async () => ({ project_id: "p", sequence: 99, branch: "old", files: [] })) as ApiRequest;
  const { result } = renderHook(() => useWorkspaceChanges({ projectId: "p", revision: 1, request }));
  await act(async () => {});
  const old = Source.sources[0];
  act(() => old.snapshot(100, "before"));
  act(() => old.onerror?.());
  act(() => old.snapshot(101, "stale"));
  expect.soft(result.current.data?.branch).toBe("before");
  act(() => vi.advanceTimersByTime(800));
  const next = Source.sources[1];
  act(() => next.snapshot(2, "after"));
  expect(result.current.data?.branch).toBe("after");
  act(() => next.snapshot(1, "older"));
  expect(result.current.data?.branch).toBe("after");
  act(() => window.dispatchEvent(new Event("online")));
  expect(next.closed).toBe(true);
  act(() => Source.sources[2].snapshot(1, "resumed"));
  expect(result.current.data?.branch).toBe("resumed");
});

it("订阅故障只记断开和恢复，重试、切后台、事件详情均不写入日志", () => {
  const before = JSON.parse(diagnosticReport()).length;
  renderHook(() => useEvents());
  const first = Source.sources[0];
  act(() => first.onopen?.());
  act(() => first.dispatchEvent(new MessageEvent("message", { data: JSON.stringify({ type: "message", id: "private" }) })));
  act(() => first.onerror?.());
  act(() => vi.advanceTimersByTime(500));
  act(() => Source.sources[1].onerror?.());
  act(() => vi.advanceTimersByTime(1000));
  act(() => Source.sources[2].onopen?.());
  act(() => document.dispatchEvent(new Event("visibilitychange")));
  act(() => first.onerror?.());
  expect(JSON.parse(diagnosticReport()).slice(before)).toEqual([
    { event: "stream.offline", at: Date.now() - 1000 },
    { event: "stream.restored", at: Date.now() },
  ]);
});

it("重新载入关闭订阅不记为断线", () => {
  const before = diagnosticReport();
  const view = renderHook(() => useEvents());
  act(() => Source.sources[0].onopen?.());
  act(() => Source.sources[0].onerror?.());
  view.unmount();
  act(() => vi.advanceTimersByTime(1000));
  expect(diagnosticReport()).toBe(before);
  expect(Source.sources).toHaveLength(1);
});
