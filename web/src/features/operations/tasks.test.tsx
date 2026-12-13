import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

it("从列表打开任务时分开核对提交、验证和人工验收，返回后焦点仍在原任务", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  const path = "/api/v1/projects/project/channels/channel/tasks";
  const task = { ...scope, id: "report", title: "核对样例", status: "submitted", current_submission_id: "first", revision: 2 };
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint === path) return { items: [task] };
    if (endpoint === path + "/report") return task;
    if (endpoint.endsWith("/submissions")) return { items: [{
      id: "first", summary: "保留旧列顺序", submitted_by: "worker", task_revision: 2,
    }] };
    if (endpoint.endsWith("/verifications")) return { items: [{
      id: "check", submission_id: "first", verifier_id: "user", outcome: "passed", evidence: "已核对旧样例", task_revision: 2,
    }] };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  const trigger = await screen.findByRole("button", { name: "核对样例 · 已提交" });
  expect(screen.queryByLabelText("任务目标")).toBeNull();
  fireEvent.click(trigger);
  expect(screen.getByRole("region", { name: "任务详情" })).toHaveFocus();
  expect(screen.queryByText("依赖与版本钉选")).toBeNull();
  fireEvent.click(await screen.findByText("提交、验证与验收"));
  const submission = within(screen.getByRole("region", { name: "提交记录" }));
  expect(await submission.findByText("保留旧列顺序")).toBeVisible();
  const check = within(screen.getByRole("region", { name: "独立验证" }));
  expect(await check.findByText("通过", { selector: "dd" })).toBeVisible();
  expect(check.getByText("已核对旧样例")).toBeVisible();
  const review = within(screen.getByRole("region", { name: "人工验收" }));
  expect(await review.findByText("尚无人工验收。")).toBeVisible();
  expect(review.getByRole("button", { name: "确认人工验收" })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "返回任务列表" }));
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("region", { name: "任务详情" })).toBeNull();
});

it("从当前频道选择固定成果版本后才允许附成果提交", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  const channel = "/api/v1/projects/project/channels/channel";
  const tasks = channel + "/tasks";
  const endpoint = tasks + "/task";
  const task = { ...scope, id: "task", title: "修复导出", status: "open", active_attempt_id: "attempt" };
  const artifact = { ...scope, id: "test-artifact", name: "导出回归测试", current_version_id: "current" };
  const chosenVersion = { artifact_id: artifact.id, id: "older", applied: true, created_at: "2026-12-04T01:00:00Z" };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === tasks) return { items: [task] };
    if (path === endpoint) return task;
    if (path === channel + "/artifacts") return { items: [artifact] };
    if (path === channel + "/artifacts/test-artifact/versions") return { items: [chosenVersion] };
    if (options?.method === "POST") return { id: "submission" };
    return { items: [] };
  });

  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "修复导出 · 进行中" }));
  expect(screen.queryByText("依赖与版本钉选")).toBeNull();
  fireEvent.click(await screen.findByText("提交、验证与验收"));
  fireEvent.change(screen.getByLabelText("提交摘要"), { target: { value: "导出测试通过" } });
  expect(request).not.toHaveBeenCalledWith(channel + "/artifacts", expect.anything());
  fireEvent.click(screen.getByText("附上成果版本"));
  const artifacts = await screen.findByLabelText("成果");
  const artifactOption = within(artifacts).getByRole<HTMLOptionElement>("option", { name: artifact.name });
  fireEvent.change(artifacts, { target: { value: artifactOption.value } });

  const submit = screen.getByRole("button", { name: "提交任务结果" });
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  expect(request).not.toHaveBeenCalledWith(endpoint + "/submissions", expect.objectContaining({ method: "POST" }));
  const versions = await screen.findByLabelText("固定版本");
  const version = within(versions).getByRole<HTMLOptionElement>("option", { name: /^已发布版本 · / });
  fireEvent.change(versions, { target: { value: version.value } });
  fireEvent.click(submit);
  expect(await screen.findByText("结果已提交。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(endpoint + "/submissions", {
    method: "POST", body: { attempt_id: "attempt", summary: "导出测试通过", artifacts: [{ artifact_id: artifact.id, version_id: chosenVersion.id }] },
  });
});
