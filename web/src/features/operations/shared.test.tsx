import { expect, it } from "vitest";
import { query } from "./shared";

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
