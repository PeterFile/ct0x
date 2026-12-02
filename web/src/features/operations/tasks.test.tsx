import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

it("从新建任务选择上游提交的固定成果版本", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  const tasks = "/api/v1/projects/project/channels/channel/tasks";
  const upstream = { id: "upstream", title: "原始报告", status: "open" };
  const first = { id: "submission-1", summary: "最初版本", task_revision: 1, artifacts: [{ artifact_id: "report", version_id: "v1" }] };
  const second = { id: "submission-2", summary: "修改版", task_revision: 2, artifacts: [{ artifact_id: "report", version_id: "v2" }] };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "downstream" };
    if (path === tasks) return { items: [upstream], next_cursor: "older" };
    if (path === tasks + "?before=older") return { items: [{ id: "older", title: "旧任务", status: "open" }] };
    if (path === tasks + "/upstream/submissions") return { items: [second, first] };
    if (path === tasks + "/downstream") return { id: "downstream", title: "下游检查", status: "open" };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  const form = within(screen.getByRole("region", { name: "新建任务" }));
  fireEvent.change(form.getByLabelText("任务目标"), { target: { value: "下游检查" } });
  fireEvent.change(form.getByLabelText("验收条件"), { target: { value: "保留第一版" } });
  const upstreamOption = await form.findByRole("option", { name: "原始报告" });
  fireEvent.change(form.getByLabelText("上游任务"), { target: { value: (upstreamOption as HTMLOptionElement).value } });
  const version = await form.findByRole("option", { name: /最初版本.*成果版本 v1/ });
  fireEvent.change(form.getByLabelText("上游成果版本"), { target: { value: (version as HTMLOptionElement).value } });
  fireEvent.click(screen.getByRole("button", { name: "下一页" }));
  await screen.findByRole("button", { name: "旧任务 · 进行中" });
  expect(form.getByLabelText("上游任务")).toHaveValue("upstream");
  fireEvent.change(form.getByLabelText("依赖就绪条件"), { target: { value: "submitted" } });
  fireEvent.click(form.getByRole("button", { name: "创建任务" }));
  expect(await screen.findByText("任务已登记。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(tasks, { method: "POST", body: expect.objectContaining({
    dependencies: [{
      dependency_task_id: "upstream", ready_when: "submitted",
      pin: { task_revision: 1, submission_id: "submission-1", artifact_id: "report", version_id: "v1" },
    }],
  }) });
});
