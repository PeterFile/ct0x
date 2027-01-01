import { act, renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { query, useRead } from "./shared";

it("query 为不带参数的路径拼接查询参数，并跳过空值", () => {
  expect(query("/api/v1/skills", { project_id: "p1", channel_id: undefined, q: "" })).toBe("/api/v1/skills?project_id=p1");
  expect(query("/api/v1/skills", { project_id: undefined, q: "" })).toBe("/api/v1/skills");
});

it("query 为已包含问号的路径保留原有查询参数并使用 & 追加", () => {
  expect(query("/api/v1/items?limit=10", { project_id: "p1", q: "导出" })).toBe(
    "/api/v1/items?limit=10&project_id=p1&q=%E5%AF%BC%E5%87%BA",
  );
  expect(query("/api/v1/items?limit=10", { q: undefined })).toBe("/api/v1/items?limit=10");
});

it.each([401, 403])("保留上次结果的读取遇到断线仍可查看，收到 %i 后清除原数据", async status => {
  const request = vi.fn()
    .mockResolvedValueOnce(["原账号"])
    .mockRejectedValueOnce(new TypeError("断线"))
    .mockRejectedValueOnce({ status, problem: { message: "无权访问" } })
    .mockRejectedValueOnce({ status: 503 })
    .mockResolvedValueOnce(["新账号"]);
  const { result, rerender } = renderHook(revision =>
    useRead<string[]>({ request, revision }, "/api/v1/me/accounts", "retain"), { initialProps: 1 });
  await act(async () => {});
  expect(result.current.data).toEqual(["原账号"]);
  await act(async () => rerender(2));
  expect(result.current.error).toBeTruthy();
  expect(result.current.data).toEqual(["原账号"]);
  await act(async () => rerender(3));
  expect(result.current.status).toBe(status);
  expect(result.current.data).toBeUndefined();
  await act(async () => rerender(4));
  expect(result.current.data).toBeUndefined();
  await act(async () => rerender(5));
  expect(result.current.error).toBeUndefined();
  expect(result.current.data).toEqual(["新账号"]);
});
