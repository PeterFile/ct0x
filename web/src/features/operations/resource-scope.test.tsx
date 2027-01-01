import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

const scope = { project_id: "p", channel_id: "c" };
const draft = { ...scope, source: "project_draft", id: "d", name: "校对", content: "逐条校对。" };
const experience = { ...scope, id: "x", problem: "如何校验", decision: "核对原文", applicable_version: "A", component: "组件" };

function panel(section: "experiences" | "skills" | "changes", request: ApiRequest, archive?: "project" | "channel") {
  return <OperationsPanel section={section} scope={scope} projectName="研究手册" taskChannelName="讨论" members={[]}
    revision={1} onClose={vi.fn()} closeLabel="关闭详情" readOnly={!!archive} archivedScope={archive} request={request} />;
}

it("项目变更按项目读取，经验和技能按频道可见，三种历史都可在归档后查阅", async () => {
  const get = vi.fn(async (url: string) => url.endsWith("/workspace-changes")
    ? { project_id: "p", is_git: false, live: false, sequence: 1, files: [] }
    : { items: [] });
  const request = get as ApiRequest;
  const { rerender } = render(panel("changes", request, "channel"));
  expect(screen.getByText("研究手册 跨频道")).toBeVisible();
  expect(screen.getByRole("button", { name: "关闭详情" })).toHaveAccessibleDescription("项目变更");
  expect(screen.getByText("频道已归档，历史记录只读。")).toBeVisible();
  expect(get.mock.calls[0][0]).toBe("/api/v1/projects/p/workspace-changes");
  for (const section of ["experiences", "skills"] as const) {
    rerender(panel(section, request, "project"));
    expect(screen.getByText("研究手册 #讨论 可见")).toBeVisible();
    expect(screen.getByText("项目已归档，历史记录只读。")).toBeVisible();
    expect(screen.getByRole("button", { name: section === "skills" ? "新建技能草稿" : "新建经验" })).toBeDisabled();
    expect(screen.getByRole("searchbox")).toBeEnabled();
    expect(get.mock.calls.at(-1)?.[0]).toContain("channel_id=c");
  }
  rerender(<OperationsPanel section="skills" members={[]} revision={1} request={request} />);
  expect(screen.queryByText(/#讨论|跨频道|已归档/)).toBeNull();
  expect(screen.queryByRole("button", { name: "新建技能草稿" })).toBeNull();
});

it("编辑期间归档保留技能原文，拦截直接提交，恢复可写后再显示原稿", async () => {
  const load = vi.fn(async (_url: string, _options?: Parameters<ApiRequest>[1]) => ({ items: [] }));
  const renderView = (archive?: "project" | "channel") => panel("skills", load as ApiRequest, archive);
  const { rerender } = render(renderView());
  fireEvent.click(screen.getByRole("button", { name: "新建技能草稿" }));
  const name = screen.getByRole("textbox", { name: /技能名称/ });
  const content = screen.getByRole("textbox", { name: /正文/ });
  fireEvent.change(name, { target: { value: "audit" } });
  fireEvent.change(content, { target: { value: "核对每条来源。" } });
  rerender(renderView("channel"));
  expect(content).toBeDisabled();
  expect(screen.getByRole("button", { name: "保存频道技能草稿" })).toBeDisabled();
  fireEvent.submit(name.closest("form")!);
  expect(load.mock.calls.some(([, init]) => init?.method === "POST")).toBe(false);
  rerender(renderView());
  expect(content).toBeEnabled();
  expect(content).toHaveValue("核对每条来源。");
  expect(name).toHaveValue("audit");
  rerender(renderView("project"));
  fireEvent.click(screen.getByRole("button", { name: "返回技能列表" }));
  expect(screen.getByRole("searchbox")).toHaveFocus();
});

it("归档后仍可核对经验和技能原文，停用、分享和提升均不写入", async () => {
  const load = vi.fn(async (url: string, _options?: Parameters<ApiRequest>[1]) =>
    url.includes("/skills/d?") ? draft : { items: url.includes("project-experiences") ? [experience] : url.includes("/skills?") ? [draft] : [] });
  const { rerender } = render(panel("experiences", load as ApiRequest, "channel"));
  fireEvent.click(await screen.findByRole("button", { name: /如何校验/ }));
  expect(screen.getByText("核对原文")).toBeVisible();
  for (const label of ["停用经验", "发送经验给成员"]) {
    const title = screen.getByText(label);
    fireEvent.click(title);
    const form = title.closest("details")!.querySelector("form")!;
    expect(form.querySelector('button[type="submit"]')).toBeDisabled();
    fireEvent.submit(form);
  }
  rerender(panel("skills", load as ApiRequest, "channel"));
  fireEvent.click(await screen.findByRole("button", { name: /校对.*项目草稿/ }));
  fireEvent.click(await screen.findByText("查看工作方式"));
  expect(await screen.findByText(draft.content)).toBeVisible();
  fireEvent.click(screen.getByText("提升为全局技能"));
  const promote = await screen.findByRole("button", { name: "确认提升" });
  expect(promote).toBeDisabled();
  fireEvent.submit(promote.closest("form")!);
  await waitFor(() => expect(load.mock.calls.some(([, init]) => init?.method === "POST")).toBe(false));
});
