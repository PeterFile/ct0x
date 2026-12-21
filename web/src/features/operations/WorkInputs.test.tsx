import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "../../api/client";
import type { TaskDetails } from "../../api/types";
import { useWrite, type ApiRequest } from "./shared";
import { useTaskDrafts } from "./task-draft";
import { WorkInputs } from "./WorkInputs";

const scope = { project_id: "p", channel_id: "c" };
const base = { ...scope, task_id: "t", created_at: "2026-12-10T12:34:56Z" };
const task: TaskDetails = {
  ...scope, id: "t", title: "核对", status: "running", startable: false, revision: 1, created_at: base.created_at,
  assignee_member_id: "m", requirement: "最初要求",
  assignment: { ...base, id: "a", mandate_id: "mandate", member_id: "m", status: "active" },
  mandate: { ...base, id: "mandate", status: "active", objective: "核对", task_revision: 1, authority_generation: 1 },
  impacts: ["t", "identical-a", "identical-b"].map((task_id, index) => ({
    ...base, task_id, id: "impact-" + index, input_id: "i", task_revision: 1, kind: "change", ref_id: "ref", notice_message_id: "notification-" + index,
  })),
};
const path = "/api/v1/projects/p/channels/c/tasks/t";
const endpoint = path + "/work-inputs";
const input = { ...base, id: "i", task_revision: 2, source_message_id: "source", content: "保留访谈\n原话", before_revision: 0, constraint: "新要求", after_revision: 1 };
const history = vi.fn(async (url: string) => url.includes("?before=") ? { items: [] } : { items: [input], next_cursor: "older" });
const jump = vi.fn();

function Panel({ current = task, readOnly = false, assigned = true, api = history as ApiRequest, visible = true }:
  { current?: TaskDetails; readOnly?: boolean; assigned?: boolean; api?: ApiRequest; visible?: boolean }) {
  const write = useWrite(api, vi.fn());
  const drafts = useTaskDrafts();
  return <>{write.feedback}{visible && <WorkInputs context={{ scope, readOnly, request: api, members: [], revision: current.revision, onMessageJump: jump }}
    task={current} tasks={[]} drafts={drafts} write={write} assigned={assigned} path={path} refreshing={false} />}</>;
}

const click = (name: string) => fireEvent.click(screen.getByText(name));
const set = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const open = () => fireEvent.click(screen.getByText("工作输入与约束版本"));
const content = "补充输入 · 必填";
const constraint = "任务约束 · 选填";
const submit = () => screen.getByRole("button", { name: "提交工作输入" });

afterEach(() => {
  localStorage.removeItem("aw:v1:writes");
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

it("历史保留零版本与原始时刻，影响不靠版本推测，翻页不丢影响和草稿", async () => {
  render(<Panel />);
  open();
  expect(await screen.findByText("原约束 · 版本 0")).toBeVisible();
  expect(screen.getByText("新约束 · 版本 1")).toBeVisible();
  expect(screen.queryByText(task.requirement!)).toBeNull();
  expect(screen.getByText("任务版本 2")).toBeVisible();
  expect(screen.getByRole("button", { name: /记录于/ })).toHaveAttribute("data-tip", expect.stringContaining(base.created_at));
  expect(screen.getAllByText("约束变更影响")).toHaveLength(1);
  expect(screen.getByText(/任务 · identical-a/)).toBeVisible();
  expect(screen.getByText(/任务 · identical-b/)).toBeVisible();
  click("输入标识");
  expect(screen.getByText("source")).toBeVisible();
  fireEvent.click(screen.getAllByText("影响标识")[1]);
  expect(screen.getByText("notification-1")).toBeVisible();
  expect(screen.getByText("notification-0")).not.toBeVisible();
  click("查看补充原话");
  expect(jump).toHaveBeenCalledWith({ ...scope, message_id: "source", workInput: { task: "t", input: "i" } });
  click("补充输入");
  set(content, "未发送");
  click("下一页输入");
  expect(await screen.findByText("本页尚无补充输入")).toBeVisible();
  expect(screen.getByText("notification-1")).toBeVisible();
  click("回到输入首页");
  await screen.findByText("新要求");
  expect(screen.getByLabelText(content)).toHaveValue("未发送");
  expect(history.mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint + "?before=older", endpoint]);
});

it("翻页加载、失败和空页分开，错误不隐藏影响或禁用有效的填写入口", async () => {
  const api = vi.fn().mockRejectedValueOnce({ status: 503, problem: { message: "读取超时" } }).mockResolvedValue({ items: [] });
  render(<Panel api={api} />);
  open();
  expect(screen.getByText("正在读取工作输入…")).toBeVisible();
  expect(await screen.findByText("读取超时")).toBeVisible();
  expect(screen.getByText("约束变更影响")).toBeVisible();
  expect(screen.queryByText("本页尚无补充输入")).toBeNull();
  click("补充输入");
  set(content, "保留");
  click("重新读取工作输入");
  await screen.findByText("本页尚无补充输入");
  expect(screen.getByLabelText(content)).toHaveValue("保留");
});

it("正文、约束分别检查字节和合成输入，重填恢复追加，清空不发模式", async () => {
  const api = vi.fn(async (_url: string, options?: { body?: unknown }) => options?.body ? input : { items: [] });
  render(<Panel api={api as ApiRequest} />);
  open();
  click("补充输入");
  click("添加或修改约束");
  set(constraint, "补充规则");
  set(content, "  ");
  expect(submit()).toBeDisabled();
  expect(screen.getByText("请先填写补充输入")).toBeVisible();
  set(content, "计".repeat(2731));
  expect(screen.getByText(/8192 字节/)).toBeVisible();
  set(content, "  正文\n说明 ");
  set(constraint, "规".repeat(342));
  expect(screen.getByText(/1024 字节/)).toBeVisible();
  expect(submit()).toBeDisabled();
  set(constraint, "新的");
  set("约束处理", "replace");
  expect(screen.getByText(/将覆盖现行约束/)).toBeVisible();
  expect(screen.getByText(/重新分派给原负责人/)).toBeVisible();
  set(constraint, "");
  set(constraint, "重填");
  expect(screen.getByLabelText("约束处理")).toHaveValue("append");
  set(constraint, " ");
  expect(screen.queryByLabelText("约束处理")).toBeNull();
  const field = screen.getByLabelText(content);
  fireEvent.compositionStart(field);
  fireEvent.submit(screen.getByRole("form", { name: "提交工作输入" }));
  fireEvent.compositionEnd(field);
  fireEvent.click(submit());
  expect(await screen.findByText("工作输入已记录。")).toBeVisible();
  expect(api.mock.calls.filter(([, options]) => options?.body)).toEqual([[endpoint, { method: "POST", body: { content: "正文\n说明" } }]]);
});

it("草稿离开后保留，发现版本或分派变化要求复核，失败仍能核对原输入", async () => {
  const api = vi.fn(async (_url: string, options?: { body?: unknown }) => {
    if (options?.body) throw { status: 412, problem: { message: "任务版本已更新" } };
    return { items: [] };
  }) as ApiRequest;
  const { rerender } = render(<Panel api={api} />);
  open();
  click("补充输入");
  set(content, "  说明 ");
  click("添加或修改约束");
  set(constraint, "  条件 ");
  set("约束处理", "replace");
  rerender(<Panel api={api} visible={false} />);
  const changed = { ...task, revision: 2, mandate: { ...task.mandate!, task_revision: 2 } };
  rerender(<Panel api={api} current={changed} />);
  open();
  expect(screen.getByLabelText(content)).toHaveValue("  说明 ");
  expect(screen.getByLabelText("约束处理")).toHaveValue("replace");
  expect(submit()).toBeDisabled();
  click("已核对当前任务");
  rerender(<Panel api={api} current={{ ...changed, assignment: { ...task.assignment!, id: "new" } }} />);
  expect(submit()).toBeDisabled();
  click("已核对当前任务");
  fireEvent.click(submit());
  expect(await screen.findByText("任务版本已更新")).toBeVisible();
  expect(api).toHaveBeenCalledWith(endpoint, { method: "POST", body: { content: "说明", constraint: "条件", constraint_mode: "replace" } });
  expect(screen.getByLabelText(constraint)).toHaveValue("  条件 ");
});

it("只读、无分派、委托版本或分派任务不符时不提供写入", async () => {
  const { rerender } = render(<Panel readOnly />);
  open();
  const region = await screen.findByRole("region", { name: "输入记录" });
  await within(region).findByText("新要求");
  for (const view of [<Panel readOnly />, <Panel assigned={false} />, <Panel current={{ ...task, mandate: { ...task.mandate!, task_revision: 2 } }} />,
    <Panel current={{ ...task, assignment: { ...task.assignment!, task_id: "other" } }} />]) {
    rerender(view);
    expect(screen.queryByText("补充输入")).toBeNull();
  }
});

it("错误回执不能删除原请求，按相同标识重试后再清理", async () => {
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({ ...input, task_id: "other" })).mockResolvedValueOnce(Response.json(input));
  vi.stubGlobal("fetch", fetch);
  const body = { content: input.content, constraint: input.constraint, constraint_mode: "append" };
  await expect(request(endpoint, { method: "POST", body })).rejects.toMatchObject({ status: 0 });
  expect(pendingWrites()).toHaveLength(1);
  const original = pendingWrites()[0];
  await request(endpoint, original);
  expect(fetch.mock.calls.map(([, req]) => req.headers["Idempotency-Key"])).toEqual([original.key, original.key]);
  await waitFor(() => expect(pendingWrites()).toEqual([]));
});
