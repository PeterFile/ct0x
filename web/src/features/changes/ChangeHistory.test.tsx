import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { RunChanges } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import type { ApiRequest, PanelContext } from "../operations/shared";
import { ProjectChanges, TaskChanges } from "./ChangeHistory";

stubDialogMethods();

const scope = { project_id: "p", channel_id: "chat" };
const run: RunChanges = {
  ...scope, channel_name: "开发", task_id: "task", task_title: "改进搜索", member_id: "author", member_name: "编码成员",
  run_id: "a", attempt_id: "try", run_state: "succeeded", created_at: "2026-12-02T03:04:05Z", source: "worktree",
  trigger_message_id: "ask", reply_message_id: "reply", application: "applied", branch: "main",
  files: [{ key: "k", path: "search.ts", type: "modify", additions: 2, deletions: 1 }],
};

function panel(request: ApiRequest): PanelContext {
  return { scope, request, revision: 0, members: [], onMessageJump: vi.fn() };
}

it("项目按需翻页，保留其他频道来源，不跨项目，不为缺失的成员消息生成链接", async () => {
  const sibling = { ...run, channel_id: "docs", channel_name: "文档", member_name: "文档成员" };
  const request = vi.fn(async (path: string) => path.includes("before=")
    ? { items: [{ ...run, reply_message_id: undefined }], next_cursor: "" }
    : { items: [sibling, { ...run, project_id: "other" }, { ...run, files: [] }], next_cursor: "p+/=" });
  const context = panel(request as ApiRequest);
  render(<ProjectChanges context={context} />);
  const row = await screen.findByRole("article");
  expect(request.mock.calls.map(([path]) => path)).toEqual(["/api/v1/projects/p/changes?limit=10"]);
  expect(row).toHaveTextContent("#文档 · 改进搜索");
  expect(row).toHaveTextContent("文档成员");
  expect(row).toHaveTextContent("已合入 main");
  expect(row.querySelector("time")).toHaveAttribute("datetime", run.created_at);
  fireEvent.click(within(row).getByText("定位成员消息"));
  fireEvent.click(within(row).getByText("定位触发消息"));
  expect(context.onMessageJump).toHaveBeenNthCalledWith(1, { project_id: "p", channel_id: "docs", message_id: "reply" });
  expect(context.onMessageJump).toHaveBeenNthCalledWith(2, { project_id: "p", channel_id: "docs", message_id: "ask" });
  fireEvent.click(screen.getByText("下一页"));
  await screen.findByText("#开发 · 改进搜索");
  expect(request.mock.calls[1][0]).toContain("before=p%2B%2F%3D");
  expect(screen.queryByText("定位成员消息")).toBeNull();
  expect(screen.getByText("定位触发消息")).toBeVisible();
  fireEvent.click(screen.getByText("回到第一页"));
  expect(await screen.findByText("文档成员")).toBeVisible();
});

it("任务面板展开才读取，重试仍限定同频道同任务，折叠即卸载", async () => {
  const request = vi.fn(async (_path: string) => ({
    items: [run, { ...run, task_id: "wrong" }, { ...run, channel_id: "wrong" }, { ...run, project_id: "wrong" }],
  })).mockRejectedValueOnce({ problem: { message: "读取中断" } });
  render(<TaskChanges context={panel(request as ApiRequest)} taskId="task" />);
  expect(request).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("任务变更"));
  expect(await screen.findByRole("alert")).toHaveTextContent("读取中断");
  fireEvent.click(screen.getByText("重新读取变更"));
  expect(await screen.findByText("search.ts")).toBeVisible();
  expect(screen.getAllByRole("article")).toHaveLength(1);
  expect(request.mock.calls.map(([path]) => path)).toEqual(Array(2).fill("/api/v1/projects/p/changes?channel_id=chat&task_id=task&limit=10"));
  fireEvent.click(screen.getByText("任务变更"));
  await waitFor(() => expect(screen.queryByText("search.ts")).toBeNull());
});

it("项目归档时先移除已打开的差异和来源，再等待新范围返回", async () => {
  let complete: (value: unknown) => void;
  const request = vi.fn().mockResolvedValueOnce({ items: [run] })
    .mockImplementationOnce(() => new Promise(resolve => { complete = resolve; }));
  const context = panel(request);
  vi.stubGlobal("fetch", async () => Response.json({ patch: "" }));
  try {
    const view = render(<ProjectChanges context={context} />);
    fireEvent.click(await screen.findByRole("button", { name: /1 个文件有变更/ }));
    await screen.findByRole("dialog");
    view.rerender(<ProjectChanges context={{ ...context, changesAccessRevision: 1 }} />);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.queryByText("编码成员")).toBeNull();
    complete!({ items: [] });
    expect(await screen.findByText("暂无可见的文件变更。")).toBeVisible();
  } finally {
    vi.unstubAllGlobals();
  }
});

it("主频道小活保留来源消息，原目录变化不标为成员写入", async () => {
  const request = vi.fn().mockResolvedValue({ items: [{
    ...run, source: "native", task_id: "", task_title: "", attempt_id: "", application: undefined,
  }] });
  render(<ProjectChanges context={panel(request)} />);
  const row = await screen.findByRole("article");
  expect(row).toHaveTextContent("#开发 · 主频道");
  expect(row).toHaveTextContent("原目录 · 运行期间观察到，归属不确定");
  expect(row).not.toHaveTextContent(/成员写入|已合入/);
  expect(within(row).getByText("定位触发消息")).toBeVisible();
});
