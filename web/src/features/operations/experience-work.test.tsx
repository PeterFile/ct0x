import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

const scope = { project_id: "book", channel_id: "talk" };
const path = "/api/v1/projects/book/channels/talk/tasks";
const reports = path + "/first/reports";
const task = { ...scope, id: "first", title: "访谈汇总" };
const report = { ...scope, id: "note", task_id: task.id, report: "保留每份原始记录", created_at: "2026-12-20T09:00:00Z" };
const empty = { items: [] };

function openForm(request: ApiRequest) {
  render(<OperationsPanel section="experiences" scope={scope} members={[]} revision={0} request={request} />);
  fireEvent.click(screen.getByRole("button", { name: "新建经验" }));
  return screen.getByText("关联任务与报告", { selector: "summary" });
}

it("首次展开才读取关联，收起和独立翻页保留任务、报告与实际提交值", async () => {
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [task], next_cursor: "second" };
    if (url === reports) return { items: [report], next_cursor: "more" };
    if (url === reports + "?before=more") return { ...empty, next_cursor: "older" };
    return empty;
  });
  const toggle = openForm(request as ApiRequest);
  expect(request.mock.calls.some(([url]) => url === path)).toBe(false);
  fireEvent.click(toggle);
  await screen.findByRole("option", { name: task.title });
  const source = screen.getByLabelText("来源任务");
  fireEvent.change(source, { target: { value: task.id } });
  await screen.findByRole("option", { name: /保留每份原始记录/ });
  const link = screen.getByLabelText("任务报告");
  fireEvent.change(link, { target: { value: report.id } });
  fireEvent.click(screen.getByRole("button", { name: "下一页任务" }));
  await screen.findByRole("button", { name: "回到任务首页" });
  expect(source).toHaveValue(task.id);
  fireEvent.click(screen.getByRole("button", { name: "下一页报告" }));
  await screen.findByText("此页没有任务报告，仍保留已选报告。");
  expect(screen.getByRole("button", { name: "下一页报告" })).toBeEnabled();
  fireEvent.click(toggle);
  expect(toggle).toHaveTextContent(task.title);
  expect(toggle).toHaveTextContent(report.report);
  const form = new FormData(toggle.closest("form")!);
  expect(form.get("task_id")).toBe(task.id);
  expect(form.get("report_id")).toBe(report.id);
  fireEvent.click(toggle);
  expect(link).toHaveValue(report.id);
  fireEvent.click(screen.getByRole("button", { name: "回到报告首页" }));
  await screen.findByRole("button", { name: "下一页报告" });
  fireEvent.click(screen.getByRole("button", { name: "回到任务首页" }));
  await screen.findByRole("button", { name: "下一页任务" });
  expect(link).toHaveValue(report.id);
  expect(request.mock.calls.filter(([url]) => url.startsWith(path) && !url.includes("limit=100")).map(([url]) => url))
    .toEqual([path, reports, path + "?before=second", reports + "?before=more", reports, path]);
});

it("错频道任务、异任务报告和读取失败各自提示，收起仍标记尚未核实的关联", async () => {
  let wrong = true;
  let failed = true;
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [wrong ? { ...task, channel_id: "other" } : task] };
    if (url === reports && failed) throw new Error("unavailable");
    if (url === reports) return { items: [{ ...report, task_id: "other" }] };
    return empty;
  });
  const toggle = openForm(request as ApiRequest);
  fireEvent.click(toggle);
  expect(await screen.findByRole("alert")).toHaveTextContent("任务与当前频道不符");
  fireEvent.click(toggle);
  expect(toggle).toHaveTextContent("有未核实的关联");
  fireEvent.click(toggle);
  wrong = false;
  fireEvent.click(screen.getByRole("button", { name: "重新读取来源任务" }));
  await screen.findByRole("option", { name: task.title });
  fireEvent.change(screen.getByLabelText("来源任务"), { target: { value: task.id } });
  expect(await screen.findByRole("alert")).toHaveTextContent("任务报告读取失败");
  expect(screen.queryByText(/只关联任务/)).toBeNull();
  failed = false;
  fireEvent.click(screen.getByRole("button", { name: "重新读取任务报告" }));
  expect(await screen.findByText("报告与当前任务不符。")).toBeVisible();
  expect(within(screen.getByLabelText("任务报告")).queryByRole("option", { name: /保留每份原始记录/ })).toBeNull();
  fireEvent.click(toggle);
  expect(toggle).toHaveTextContent(task.title);
  expect(toggle).toHaveTextContent("有未核实的关联");
  expect(new FormData(toggle.closest("form")!).get("task_id")).toBe(task.id);
});
