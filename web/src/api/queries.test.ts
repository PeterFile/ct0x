import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useCatalog } from "./queries";

afterEach(() => vi.unstubAllGlobals());

it.each([401, 403])("目录刷新收到 %i 后隐藏旧结果和未读完的分页，重新授权后只显示新结果", async status => {
  const read = vi.fn()
    .mockResolvedValueOnce(Response.json({ items: ["原模板"] }))
    .mockResolvedValueOnce(Response.json({ items: ["未核实的模板"], next_cursor: "next" }))
    .mockResolvedValueOnce(Response.json({}, { status }))
    .mockRejectedValueOnce(new TypeError("断线"))
    .mockResolvedValueOnce(Response.json({ items: ["新模板"] }));
  vi.stubGlobal("fetch", read);
  const { result, rerender } = renderHook(revision => useCatalog<string>("/api/v1/agent-profiles", revision), { initialProps: 1 });
  await act(async () => {});
  expect(result.current.data).toEqual(["原模板"]);
  await act(async () => rerender(2));
  expect(result.current.error).toBeTruthy();
  expect(result.current.data).toBeUndefined();
  await act(async () => rerender(3));
  expect(result.current.data).toBeUndefined();
  await act(async () => rerender(4));
  expect(result.current.error).toBeUndefined();
  expect(result.current.data).toEqual(["新模板"]);
});

it("目录使用自定义读取时断线保留数据，权限撤销后清空", async () => {
  const load = vi.fn()
    .mockResolvedValueOnce({ items: ["原成员"] })
    .mockRejectedValueOnce(new TypeError("断线"))
    .mockRejectedValueOnce({ status: 403 });
  const { result, rerender } = renderHook(revision =>
    useCatalog<string>("/api/v1/projects/p/channels/c/members", revision, load), { initialProps: 1 });
  await act(async () => {});
  expect(result.current.data).toEqual(["原成员"]);
  await act(async () => rerender(2));
  expect(result.current.error).toBeTruthy();
  expect(result.current.data).toEqual(["原成员"]);
  await act(async () => rerender(3));
  expect(result.current.data).toBeUndefined();
});
