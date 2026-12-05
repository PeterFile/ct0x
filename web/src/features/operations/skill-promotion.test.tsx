import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { SkillSnapshot } from "../../api/types";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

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
  fireEvent.click(await screen.findByRole("button", { name: "csv-check · 项目草稿 · 已归档" }));
  expect(await screen.findByText("此版本需按快照 ID 加载。")).toBeVisible();
  expect(screen.getByText(archived.id)).not.toBeVisible();
  fireEvent.click(screen.getByText("查看技术标识"));
  expect(screen.getByText(archived.id)).toBeVisible();
  expect(screen.getByText(archived.content_sha256)).toBeVisible();
  expect(screen.getByText(archived.content)).toBeVisible();
});

it("将所选频道草稿的范围和版本 ID 发给全局技能提升入口", async () => {
  const path = "/api/v1/skills";
  const scope = { project_id: "export", channel_id: "csv", thread_id: "review" };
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
