import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { SkillSnapshot } from "../../api/types";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

it("全局可按关键字查快照，空范围和未命中分开，草稿入口说明按需展开", async () => {
  const read = vi.fn(async () => ({ items: [] }));
  render(<OperationsPanel section="skills" revision={0} members={[]} request={read as ApiRequest} />);
  const list = within(screen.getByRole("region", { name: "技能列表" }));
  expect(await list.findByText("本页暂无可见的技能。")).toBeVisible();
  expect(list.queryByRole("heading", { name: "技能列表" })).toBeNull();
  const hint = list.getByText(/顶栏打开「项目技能」/);
  expect(hint).not.toBeVisible();
  fireEvent.click(list.getByText("在哪里新建草稿"));
  expect(hint).toBeVisible();
  expect(list.queryByRole("button", { name: "新建技能草稿" })).toBeNull();
  fireEvent.change(list.getByRole("searchbox"), { target: { value: "  无结果 " } });
  fireEvent.click(list.getByRole("button", { name: "搜索技能" }));
  expect(await list.findByText("本页没有匹配的技能。")).toBeVisible();
  expect(list.getByRole("searchbox")).toHaveValue("无结果");
});

it("同名快照切换时核实范围，正文为空与未提供分开，切换不保留旧授权", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  const one = { ...scope, id: "1", name: "整理", source: "project_draft", content: "  原始正文\n  两个空格" };
  const two = { ...one, id: "2", content: "", conflict: true };
  const file = { id: "3", name: "整理", source: "user", source_missing: true };
  let invalid = true;
  const read = vi.fn(async (path: string) => {
    if (path.includes("skills/1?")) return one;
    if (path.includes("skills/2?")) return invalid ? { ...two, channel_id: "other", content: "其他频道的正文" } : two;
    if (path.includes("skills/3?")) return file;
    return { items: [one, two, file] };
  });
  render(<OperationsPanel section="skills" scope={scope} revision={0} members={[]} request={read as ApiRequest} />);
  const first = await screen.findByRole("button", { name: "整理 · 项目草稿" });
  fireEvent.click(first);
  const detail = within(screen.getByRole("region", { name: "技能详情" }));
  expect((await detail.findByLabelText("技能正文")).textContent).toBe(one.content);
  fireEvent.click(detail.getByText("提升为全局技能"));
  fireEvent.click(detail.getByRole("checkbox"));
  expect(detail.getByRole("checkbox")).toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "整理 · 项目草稿 · 名称冲突" }));
  expect(await detail.findByRole("alert")).toHaveTextContent("快照与所选技能或当前范围不符");
  expect(detail.queryByLabelText("技能正文")).toBeNull();
  expect(detail.queryByText("提升为全局技能")).toBeNull();
  invalid = false;
  fireEvent.click(detail.getByRole("button", { name: "重新读取技能快照" }));
  expect(await detail.findByLabelText("技能正文")).toBeEmptyDOMElement();
  fireEvent.click(detail.getByText("提升为全局技能"));
  expect(detail.getByRole("checkbox")).not.toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "整理 · 用户安装 · 来源缺失" }));
  expect(await detail.findByText("来源缺失")).toBeVisible();
  expect(detail.queryByText(/快照保留|提升为全局技能/)).toBeNull();
  expect(detail.queryByLabelText("技能正文")).toBeNull();
  expect(read).toHaveBeenCalledTimes(5);
});

it("在技能列表和详情区分归档版本，并显示可用于加载的快照 ID", async () => {
  const archived = {
    id: "archived-csv", name: "csv-check", description: "CSV checks", source: "project_draft",
    source_uri: "export/project-draft/csv-check/SKILL.md", content_sha256: "content-sha",
    content: "Check the row count.", created_at: "2026-12-02T00:00:00Z", source_missing: true,
  };
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint.startsWith("/api/v1/skills?")) return { items: [archived] };
    if (endpoint.startsWith("/api/v1/skills/archived-csv?")) return archived;
    throw new Error(endpoint);
  });
  render(<OperationsPanel section="skills" scope={{ project_id: "export", channel_id: "csv" }}
    revision={0} members={[]} request={request as ApiRequest} />);
  const row = await screen.findByRole("button", { name: "csv-check · 项目草稿 · 来源缺失" });
  expect(row).not.toHaveTextContent("快照保留");
  fireEvent.click(row);
  expect(await screen.findByText("此版本需按快照 ID 加载。")).toBeVisible();
  expect(screen.getByText("来源缺失 · 快照保留")).toBeVisible();
  expect(screen.getByText(archived.id)).not.toBeVisible();
  fireEvent.click(screen.getByText("查看技术标识"));
  expect(screen.getByText(archived.id)).toBeVisible();
  expect(screen.getByText(archived.content_sha256)).toBeVisible();
  expect(screen.getByText(archived.content)).toBeVisible();
});

it("将所选频道草稿的范围和版本 ID 发给全局技能提升入口", async () => {
  const path = "/api/v1/skills";
  const scope = { project_id: "export", channel_id: "csv" };
  const draft: SkillSnapshot = {
    id: "draft-id", project_id: scope.project_id, channel_id: scope.channel_id,
    name: "csv-check", description: "CSV checks", content: "Check the row count.", source: "project_draft",
    source_uri: "project_draft/export/csv/csv-check", content_sha256: "content-sha", created_at: "2026-12-02T00:00:00Z",
  };
  const promoted: SkillSnapshot = {
    ...draft, id: "global-id", source: "user", source_uri: "user/csv-check", project_id: undefined, channel_id: undefined,
  };
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (endpoint.startsWith(path + "?")) return { items: [draft] };
    if (endpoint.startsWith(path + "/draft-id?")) return draft;
    if (endpoint.startsWith(path + "/global-id?")) return promoted;
    if (endpoint === path && options?.method === "POST") {
      expect(options.body).toEqual({
        name: draft.name, content: "", project_id: scope.project_id, channel_id: scope.channel_id, promote_from: draft.id,
      });
      return promoted;
    }
    throw new Error(endpoint);
  });

  render(<OperationsPanel section="skills" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "csv-check · 项目草稿" }));
  fireEvent.click(await screen.findByText("提升为全局技能"));
  fireEvent.click(screen.getByLabelText("确认允许在全局技能库复用此正文"));
  fireEvent.click(screen.getByRole("button", { name: "确认提升" }));
  expect(await screen.findByText("已保存为全局复用技能。")).toBeVisible();
  const source = await screen.findByText(promoted.source_uri);
  expect(source).not.toBeVisible();
  fireEvent.click(screen.getByText("查看技术标识"));
  expect(source).toBeVisible();
});
