import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { SkillSnapshot } from "../../api/types";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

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
  expect(await screen.findByText(promoted.source_uri)).toBeVisible();
});
