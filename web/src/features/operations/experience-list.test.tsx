import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { ApiError } from "../../api/client";
import type { ApiRequest } from "./shared";

const scope = { project_id: "p", channel_id: "c" };
const item = { ...scope, id: "x", problem: "如何标出处？", applicable_version: "第一版", decision: "保留原文。" };
const renderPanel = (request: ApiRequest, revision = 1) => <OperationsPanel section="experiences" scope={scope}
  projectName="研究手册" taskChannelName="讨论" members={[]} revision={revision} request={request} />;

it("从投递通知重读原检索页，只打开项目、频道和编号都相符的经验", async () => {
  const other = { ...item, channel_id: "other", decision: "其他频道的结论" };
  const request = vi.fn(async () => ({ items: [other, { ...item, id: "same", decision: "同名经验" }, item] }));
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request as ApiRequest}
    experiencePage={{ id: item.id, keyword: "第一版", before: "older+/=" }} />);
  expect(await screen.findByText(item.decision)).toBeVisible();
  expect(screen.queryByText(other.decision)).toBeNull();
  expect(screen.queryByText("同名经验")).toBeNull();
  expect(request.mock.calls[0]).toContain("/api/v1/projects/p/project-experiences?channel_id=c&q=%E7%AC%AC%E4%B8%80%E7%89%88&before=older%2B%2F%3D");
  fireEvent.click(screen.getByRole("button", { name: "返回经验列表" }));
  expect(screen.getByRole("searchbox")).toHaveValue("第一版");
  expect(screen.getByRole("button", { name: "回到经验首页" })).toBeEnabled();
});

it("频道经验区分未筛选空页和未命中，可原词重查，保留检索与返回焦点", async () => {
  const request = vi.fn(async (url: string) => {
    const query = new URL(url, "https://local.example").searchParams;
    return query.get("q") === "第一版" && !query.get("before") ?
      { items: [{ ...item, retired_at: "2026-11-02T05:04:03Z" }], next_cursor: "older+/=" } : { items: [] };
  });
  render(renderPanel(request as ApiRequest));
  expect(await screen.findByText("本页暂无可见的项目经验。")).toBeVisible();
  const input = screen.getByRole("searchbox", { name: "问题、组件或版本" });
  const submit = () => fireEvent.click(screen.getByRole("button", { name: "搜索项目经验" }));
  fireEvent.change(input, { target: { value: "  第一版 " } });
  submit();
  const row = await screen.findByRole("button", { name: /如何标出处.*第一版.*已停用/ });
  expect(screen.getByText("本页匹配 1 条项目经验。")).toHaveAttribute("role", "status");
  fireEvent.click(row);
  expect(screen.getByRole("region", { name: "经验详情" })).toHaveFocus();
  fireEvent.click(screen.getByRole("button", { name: "返回经验列表" }));
  expect(row).toHaveFocus();
  expect(input).toHaveValue("第一版");
  fireEvent.click(screen.getByRole("button", { name: "下一页经验" }));
  expect(await screen.findByText("本页没有匹配的项目经验。")).toBeVisible();
  expect(screen.getByRole("button", { name: "回到经验首页" })).toBeEnabled();
  submit();
  await screen.findByText(item.problem);
  submit();
  await waitFor(() => expect(request).toHaveBeenCalledTimes(5));
  const urls = request.mock.calls.map(([url]) => decodeURIComponent(url));
  const base = "/api/v1/projects/p/project-experiences?channel_id=c";
  const first = base + "&q=第一版";
  expect(urls).toEqual([base, first, first + "&before=older+/=", first, first]);
});

it("显示原话时间，按需核对未指定版本，同一次更新失败只报告一次，缺项不展示旧结论", async () => {
  let failed = false;
  let found = true;
  const problem = "频道原话 · 2026/12/01 19:12:14";
  const request = vi.fn(async () => {
    if (failed) throw new ApiError(503, { code: "unavailable", message: "项目暂时不可读" });
    return { items: found ? [{ ...item, problem, applicable_version: "未指定", component: "项目" }] : [] };
  }) as ApiRequest;
  const { rerender } = render(renderPanel(request));
  const row = await screen.findByRole("button", { name: problem });
  expect(within(row).queryByText("未指定")).toBeNull();
  fireEvent.click(row);
  expect(screen.getByText("未指定")).toBeVisible();
  failed = true;
  rerender(renderPanel(request, 2));
  expect(await screen.findByRole("alert")).toHaveTextContent("项目暂时不可读");
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(screen.queryByText(item.decision)).toBeNull();
  expect(screen.queryByText("本页暂无可见的项目经验。")).toBeNull();
  failed = false;
  found = false;
  fireEvent.click(screen.getByRole("button", { name: "重新读取项目经验" }));
  expect(await screen.findByText("当前页没有此经验，请返回列表重新选择。")).toBeVisible();
  expect(screen.queryByRole("alert")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "返回经验列表" }));
  expect(screen.getByRole("searchbox")).toHaveFocus();
});
