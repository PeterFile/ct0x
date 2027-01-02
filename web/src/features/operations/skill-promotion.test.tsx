import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { SkillSnapshot } from "../../api/types";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";
import { createSkillDrafts } from "./skill-draft";

it("后台刷新同一草稿时保持展开和原选择，重新核实前不允许提升，换版后清空许可", async () => {
  const scope = { project_id: "p", channel_id: "topic" };
  const draft = { ...scope, id: "s", name: "audit", source: "project_draft", content: "核对原文", content_sha256: "first" };
  let complete!: (result: typeof draft) => void;
  const pending = new Promise<typeof draft>(resolve => { complete = resolve; });
  let revision = 0;
  const request = vi.fn(async (url: string) => {
    if (!url.includes("/skills/s?")) return { items: [draft] };
    return revision === 0 ? draft : revision === 1 ? pending : { ...draft, content_sha256: "second", content: "已替换" };
  });
  const panel = () => <OperationsPanel section="skills" scope={scope} members={[]} revision={revision} request={request as ApiRequest} />;
  const { rerender } = render(panel());
  fireEvent.click(await screen.findByRole("button", { name: "audit 项目草稿" }));
  fireEvent.click(await screen.findByText("提升为全局技能"));
  const toggle = screen.getByRole("switch");
  fireEvent.click(toggle);
  revision++;
  rerender(panel());
  expect(toggle).toBeVisible();
  expect(toggle).toBeDisabled();
  const action = screen.getByRole("button", { name: "确认提升" });
  expect(action).toBeDisabled();
  fireEvent.submit(action.closest("form")!);
  await act(async () => complete(draft));
  expect(toggle).toBeEnabled();
  expect(toggle).toBeChecked();
  expect(action).toBeEnabled();
  revision++;
  rerender(panel());
  await screen.findByText("已替换");
  expect(toggle).not.toBeInTheDocument();
  fireEvent.click(screen.getByText("提升为全局技能"));
  expect(screen.getByRole("switch")).not.toBeChecked();
  expect(request.mock.calls.filter(([url]) => url === "/api/v1/skills")).toHaveLength(0);
});

it("频道分开保留未提交名称与原文，切回后核对回执和新快照读取错误", async () => {
  const drafts = createSkillDrafts();
  const scope = { project_id: "p", channel_id: "topic" };
  const path = "/api/v1/skills";
  const content = "---\nname: audit\ndescription: 核查\n---\n  核对第一行。\n\n\t保留格式。\n";
  const saved = { ...scope, id: "one", name: "audit", content: "  核对第一行。\n\n\t保留格式。\n", source: "project_draft" };
  let complete!: (result: typeof saved) => void;
  const received = new Promise<typeof saved>(done => { complete = done; });
  let detail = false;
  const request = vi.fn(async (url: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return received;
    if (url.startsWith(path + "/one?")) {
      if (!detail) throw new Error("未读取");
      return saved;
    }
    return { items: [] };
  });
  const panel = (channel: string) => <OperationsPanel section="skills" scope={{ ...scope, channel_id: channel }}
    taskChannelName={channel} skillDrafts={drafts} members={[]} revision={0} request={request as ApiRequest} />;
  const view = render(panel("topic"));
  const edit = () => fireEvent.click(screen.getByRole("button", { name: "新建技能草稿" }));
  const field = (name: string) => screen.getByRole("textbox", { name });
  const save = () => screen.getByRole("button", { name: "保存频道技能草稿" });
  const writes = () => request.mock.calls.filter(([, options]) => options?.method === "POST");
  edit();
  expect(field("技能名称")).toHaveAccessibleDescription("列表名称限小写字母、数字和连字符，最多 64 字符。");
  expect(field("SKILL.md 正文")).toHaveAccessibleDescription("YAML 头部需有同名的 name 和用途说明 description。");
  fireEvent.change(field("技能名称"), { target: { value: "  " } });
  expect(field("技能名称")).toBeInvalid();
  fireEvent.change(field("技能名称"), { target: { value: "  audit " } });
  expect(field("技能名称")).toBeValid();
  fireEvent.change(field("SKILL.md 正文"), { target: { value: content } });
  expect(screen.getByRole("heading", { name: /新建技能草稿.*尚未保存/ })).toBeVisible();
  view.rerender(panel("another"));
  edit();
  expect(field("技能名称")).toHaveValue("");
  expect(field("SKILL.md 正文")).toHaveValue("");
  fireEvent.change(field("技能名称"), { target: { value: "second" } });
  view.rerender(panel("topic"));
  edit();
  expect(field("SKILL.md 正文")).toHaveValue(content);
  fireEvent.compositionStart(field("技能名称"));
  fireEvent.submit(save().closest("form")!);
  expect(writes()).toHaveLength(0);
  fireEvent.compositionEnd(field("技能名称"));
  fireEvent.click(save());
  expect(save()).toBeDisabled();
  expect(field("SKILL.md 正文")).toBeDisabled();
  expect(screen.queryByText(/等待回执/)).toBeNull();
  expect(screen.queryByText("技能草稿已保存。")).toBeNull();
  fireEvent.submit(save().closest("form")!);
  expect(writes()).toEqual([[path, { method: "POST", body: { ...scope, name: "audit", content } }]]);
  complete(saved);
  const receipt = await screen.findByText("技能草稿已保存。");
  expect(receipt).toBeVisible();
  expect(receipt).toHaveTextContent("audit #topic");
  const retry = await screen.findByRole("button", { name: "重新读取技能详情" });
  detail = true;
  fireEvent.click(retry);
  expect((await screen.findByLabelText("技能正文")).textContent).toBe(saved.content);
  expect(writes()).toHaveLength(1);
  fireEvent.click(screen.getByRole("button", { name: "返回技能列表" }));
  edit();
  expect(field("技能名称")).toHaveValue("");
  view.rerender(panel("another"));
  edit();
  expect(field("技能名称")).toHaveValue("second");
});

it("直接提交不能越过全局授权，归档再恢复必须重新核对", async () => {
  const scope = { project_id: "p", channel_id: "topic" };
  const draft = { ...scope, id: "a", name: "audit", source: "project_draft", content: "", content_sha256: "hash" };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { ...draft, id: "global", source: "user" };
    return path.includes("/skills/a?") ? draft : { items: [draft] };
  });
  const panel = (readOnly: boolean) => <OperationsPanel section="skills" scope={scope} readOnly={readOnly}
    archivedScope={readOnly ? "channel" : undefined} members={[]} revision={0} request={request as ApiRequest} />;
  const { rerender } = render(panel(false));
  fireEvent.click(await screen.findByRole("button", { name: "audit 项目草稿" }));
  fireEvent.click(await screen.findByText("提升为全局技能"));
  const submit = () => screen.getByRole("button", { name: "确认提升" });
  fireEvent.submit(submit().closest("form")!);
  fireEvent.click(screen.getByRole("switch"));
  rerender(panel(true));
  fireEvent.click(screen.getByText("提升为全局技能"));
  expect(submit()).toBeDisabled();
  rerender(panel(false));
  fireEvent.click(screen.getByText("提升为全局技能"));
  expect(screen.getByRole("switch")).not.toBeChecked();
  fireEvent.click(submit());
  await waitFor(() => expect(request.mock.calls.filter(([, op]) => op?.method === "POST")).toHaveLength(0));
});

it("全局无技能时显示搜索和添加入口，有技能时可按关键词筛选", async () => {
  let empty = true;
  const item: SkillSnapshot = {
    id: "global-1", name: "review", description: "核查技能", source: "user", source_uri: "user/review",
    content_sha256: "sha", created_at: "2026-12-01T10:00:00Z",
  };
  const read = vi.fn(async (url: string) => ({
    items: empty || url.includes("q=%E6%97%A0%E7%BB%93%E6%9E%9C") ? [] : [item],
  }));
  const view = render(<OperationsPanel section="skills" revision={0} members={[]} request={read as ApiRequest} />);
  const list = within(screen.getByRole("region", { name: "技能列表" }));
  expect(await list.findByText("暂无技能")).toBeVisible();
  expect(list.getByRole("searchbox")).toBeVisible();
  expect(list.queryByText("在哪里新建草稿")).toBeNull();
  expect(list.queryByRole("button", { name: "新建技能草稿" })).toBeNull();
  expect(list.getByRole("button", { name: "添加技能" })).toBeVisible();
  empty = false;
  view.rerender(<OperationsPanel section="skills" revision={1} members={[]} request={read as ApiRequest} />);
  const search = await list.findByRole("searchbox", { name: "搜索技能" });
  fireEvent.change(search, { target: { value: "  无结果 " } });
  fireEvent.submit(search.closest("form")!);
  expect(await list.findByText("没有匹配的技能")).toBeVisible();
  expect(list.getByRole("button", { name: "清除筛选" })).toBeVisible();
});

it("同名技能切换时核实范围，正文为空与未提供分开，切换不保留旧授权", async () => {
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
  const first = await screen.findByRole("button", { name: "整理 项目草稿" });
  fireEvent.click(first);
  const detail = within(screen.getByRole("region", { name: "技能详情" }));
  expect((await detail.findByLabelText("技能正文")).textContent).toBe(one.content);
  fireEvent.click(detail.getByText("提升为全局技能"));
  fireEvent.click(detail.getByRole("switch"));
  expect(detail.getByRole("switch")).toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "整理 项目草稿 名称冲突" }));
  expect(await detail.findByRole("alert")).toHaveTextContent("技能内容与所选项目或当前范围不符");
  expect(detail.queryByLabelText("技能正文")).toBeNull();
  expect(detail.queryByText("提升为全局技能")).toBeNull();
  invalid = false;
  fireEvent.click(detail.getByRole("button", { name: "重新读取技能详情" }));
  expect(await detail.findByLabelText("技能正文")).toBeEmptyDOMElement();
  fireEvent.click(detail.getByText("提升为全局技能"));
  expect(detail.getByRole("switch")).not.toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "整理 用户安装 来源缺失" }));
  expect(await detail.findByText("来源缺失")).toBeVisible();
  expect(detail.queryByText(/已保留当前版本|提升为全局技能/)).toBeNull();
  expect(detail.queryByLabelText("技能正文")).toBeNull();
  expect(read).toHaveBeenCalledTimes(5);
});

it("在技能列表和详情区分归档版本，并隐藏版本 ID 和来源路径", async () => {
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
  const row = await screen.findByRole("button", { name: "csv-check 项目草稿 来源缺失" });
  expect(row).not.toHaveTextContent("已保留当前版本");
  fireEvent.click(row);
  expect(await screen.findByText("原有绑定保持不变。请检查来源后再更新。")).toBeVisible();
  expect(screen.getByText("来源缺失，已保留当前版本")).toBeVisible();
  expect(screen.queryByText(archived.id)).toBeNull();
  expect(screen.queryByText(archived.source_uri)).toBeNull();
  expect(screen.queryByText(archived.content_sha256)).toBeNull();
  expect(screen.getByText(archived.content)).not.toBeVisible();
  fireEvent.click(screen.getByText("查看工作方式"));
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
  fireEvent.click(await screen.findByRole("button", { name: "csv-check 项目草稿" }));
  fireEvent.click(await screen.findByText("提升为全局技能"));
  fireEvent.click(screen.getByRole("switch", { name: "确认允许在全局技能库复用此正文" }));
  fireEvent.click(screen.getByRole("button", { name: "确认提升" }));
  expect(await screen.findByText("已保存为全局复用技能。")).toBeVisible();
  expect(await screen.findByText("用户安装")).toBeVisible();
  expect(screen.queryByText(promoted.source_uri)).toBeNull();
  expect(screen.queryByText("查看技术标识")).toBeNull();
});
