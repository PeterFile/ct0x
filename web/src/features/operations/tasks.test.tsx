import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { TaskInput } from "../../api/types";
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

it.each([
  { title: "尚未提交", status: "open", submissions: [] },
  { title: "已提交文字报告", status: "submitted", submissions: [{ id: "submission", summary: "仅文字报告", task_revision: 1 }] },
])("同频道上游$title 时可以登记依赖并选择就绪条件", async ({ status, submissions }) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const tasks = "/api/v1/projects/project/channels/channel/tasks";
  const upstream = { id: "upstream", title: "上游任务报告", status };
  const downstream = { id: "downstream", title: "下游检查", status: "open" };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === tasks) return options?.method === "POST" ? downstream : { items: [upstream] };
    if (path === tasks + "/upstream/submissions") return { items: submissions };
    if (path === tasks + "/downstream") return downstream;
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(screen.getByRole("button", { name: "新建任务" }));
  const form = within(screen.getByRole("region", { name: "新建任务" }));
  fireEvent.click(form.getByText("说明、负责人、验证和依赖"));
  fireEvent.click(form.getByText("任务依赖"));
  fireEvent.change(form.getByLabelText("任务目标"), { target: { value: downstream.title } });
  fireEvent.change(form.getByLabelText("验收条件"), { target: { value: "核对上游报告" } });
  const option = await form.findByRole<HTMLOptionElement>("option", { name: upstream.title });
  fireEvent.change(form.getByLabelText("上游任务"), { target: { value: option.value } });
  fireEvent.change(await form.findByLabelText("依赖就绪条件"), { target: { value: "verified" } });

  const submit = form.getByRole("button", { name: "创建任务" });
  expect(submit).toBeEnabled();
  const pin = form.getByRole("checkbox", { name: /^钉选上游(提交|成果)版本$/ });
  fireEvent.click(pin);
  expect(submit).toBeDisabled();
  if (!submissions.length) expect(await form.findByText("此页没有可钉选的提交成果。")).toBeVisible();
  fireEvent.click(pin);
  fireEvent.click(submit);

  expect(await screen.findByText("任务已登记。")).toBeVisible();
  const writes = request.mock.calls.filter(([, options]) => options?.method === "POST");
  expect(writes).toHaveLength(1);
  expect(writes[0][0]).toBe(tasks);
  const body = writes[0][1]?.body as TaskInput;
  expect(body.dependencies).toStrictEqual([{ dependency_task_id: upstream.id, ready_when: "verified" }]);
});

it.each([
  { name: "成果版本", hasArtifact: true },
  { name: "纯文字提交", hasArtifact: false },
])("从新建任务钉选同频道的上游$name", async ({ hasArtifact }) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const tasks = "/api/v1/projects/project/channels/channel/tasks";
  const upstream = { id: "upstream", title: "原始报告", status: "submitted", revision: 2, current_submission_id: "submission-1" };
  const ref = { artifact_id: "report", version_id: "v1" };
  const first = { id: "submission-1", summary: "最初版本", task_revision: 2, ...(hasArtifact && { artifacts: [ref] }) };
  const second = { id: "submission-2", summary: "修改版", task_revision: 3, ...(hasArtifact && { artifacts: [{ ...ref, version_id: "v2" }] }) };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "downstream" };
    if (path === tasks) return { items: [upstream], next_cursor: "older" };
    if (path === tasks + "?before=older") return { items: [{ id: "older", title: "旧任务", status: "open" }] };
    if (path === tasks + "/upstream") return upstream;
    if (path === tasks + "/upstream/submissions") return { items: [second, first] };
    if (path === tasks + "/downstream") return { id: "downstream", title: "下游检查", status: "open" };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(screen.getByRole("button", { name: "新建任务" }));
  const form = within(screen.getByRole("region", { name: "新建任务" }));
  fireEvent.click(form.getByText("说明、负责人、验证和依赖"));
  fireEvent.click(form.getByText("任务依赖"));
  fireEvent.change(form.getByLabelText("任务目标"), { target: { value: "下游检查" } });
  fireEvent.change(form.getByLabelText("验收条件"), { target: { value: "保留第一版" } });
  const upstreamOption = await form.findByRole("option", { name: "原始报告" });
  fireEvent.change(form.getByLabelText("上游任务"), { target: { value: (upstreamOption as HTMLOptionElement).value } });
  const submit = form.getByRole("button", { name: "创建任务" });
  expect(submit).toBeEnabled();
  const versionLabel = /^上游(提交|成果)版本$/;
  expect(form.queryByLabelText(versionLabel)).toBeNull();
  const pin = form.getByRole("checkbox", { name: /^钉选上游(提交|成果)版本$/ });
  expect(pin).not.toBeChecked();
  fireEvent.click(pin);
  expect(submit).toBeDisabled();
  const version = await form.findByRole<HTMLOptionElement>("option", {
    name: `最初版本 · 任务版本 2 · ${hasArtifact ? "成果版本" : "文字提交"}`,
  });
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  const select = form.getByLabelText(versionLabel);
  fireEvent.change(select, { target: { value: version.value } });
  fireEvent.click(screen.getByRole("button", { name: "下一页" }));
  expect(await form.findByRole("option", { name: "旧任务" })).toBeVisible();
  expect(form.getByLabelText("上游任务")).toHaveValue("upstream");
  expect(select).toHaveValue(version.value);
  fireEvent.change(form.getByLabelText("依赖就绪条件"), { target: { value: "submitted" } });
  fireEvent.click(submit);
  expect(await screen.findByText("任务已登记。")).toBeVisible();
  const writes = request.mock.calls.filter(([, options]) => options?.method === "POST");
  expect(writes).toHaveLength(1);
  expect(writes[0][0]).toBe(tasks);
  const body = writes[0][1]?.body as TaskInput;
  expect(body.dependencies).toStrictEqual([{
    dependency_task_id: "upstream", ready_when: "submitted",
    pin: { task_revision: 2, submission_id: "submission-1", ...(hasArtifact && ref) },
  }]);
});

it.each([
  { name: "同频道已钉选", source: {}, pinned: true },
  { name: "跨范围已钉选", source: { source_project_id: "source-project", source_channel_id: "source-channel" }, pinned: true },
  { name: "同频道未钉选", source: {}, pinned: false },
])("$name 依赖可以从直接修复任务改绑", async ({ source, pinned }) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const tasks = "/api/v1/projects/project/channels/channel/tasks";
  const sourceTasks = source.source_project_id ? "/api/v1/projects/source-project/channels/source-channel/tasks" : tasks;
  const path = tasks + "/downstream";
  const downstream = {
    id: "downstream", title: "下游核对", status: "open", pins: [{
      ...source, dependency_task_id: "upstream", ready_when: "accepted",
      pin: pinned ? { artifact_id: "report", version_id: "v1", submission_id: "old", task_revision: 1 } : undefined,
    }],
  };
  const link = {
    id: "link", kind: "repair", parent_task_id: "upstream", parent_submission_id: "old", child_task_id: "repair",
    project_id: source.source_project_id ?? scope.project_id, channel_id: source.source_channel_id ?? scope.channel_id,
  };
  const lineage = [
    link,
    { ...link, id: "unrelated", parent_task_id: "other", child_task_id: "unrelated" },
    ...(pinned ? [{ ...link, id: "another-submission", parent_submission_id: "other", child_task_id: "another-submission" }] : [
      { ...link, id: "successor", kind: "successor", child_task_id: "successor" },
    ]),
  ];
  const result = { id: "new", summary: "复验报告", task_revision: 3, artifacts: [{ artifact_id: "report", version_id: "v3" }] };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return {};
    if (path === tasks) return { items: [downstream] };
    if (path === tasks + "/downstream") return downstream;
    if (path === sourceTasks + "/upstream") return { id: "upstream", title: "原始报告", lineage };
    if (path === sourceTasks + "/repair") return { id: "repair", title: "修复报告" };
    if (path === sourceTasks + "/upstream/submissions") return { items: [{ ...result, id: "old", summary: "原报告", task_revision: 1, artifacts: [{ artifact_id: "report", version_id: "v1" }] }] };
    if (path === sourceTasks + "/repair/submissions") return { items: [result] };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "下游核对 · 进行中" }));
  fireEvent.click(await screen.findByText("依赖与版本钉选"));
  fireEvent.click(await screen.findByText("改绑依赖版本"));
  const select = await screen.findByLabelText("版本来源任务");
  await within(select).findByRole("option", { name: "修复报告" });
  fireEvent.change(select, { target: { value: "repair" } });
  const version = await screen.findByRole("option", { name: /复验报告.*成果版本/ });
  fireEvent.change(screen.getByLabelText("可改绑成果版本"), { target: { value: (version as HTMLOptionElement).value } });
  fireEvent.click(screen.getByRole("button", { name: "确认改绑" }));
  expect(await screen.findByText("依赖版本已改绑。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/dependencies/upstream/rebind", { method: "POST", body: {
    artifact_id: "report", version_id: "v3", submission_id: "new", task_revision: 3,
  } });
  for (const child of lineage.slice(1)) {
    expect(request.mock.calls.some(([endpoint]) => endpoint.includes("/" + child.child_task_id))).toBe(false);
  }
});

it.each([
  { name: "同频道", sourceProject: "project", sourceChannel: "channel", allowsText: true },
  { name: "跨频道", sourceProject: "project", sourceChannel: "source-channel", allowsText: false },
  { name: "跨项目", sourceProject: "source-project", sourceChannel: "channel", allowsText: false },
])("$name 依赖可以从允许的提交版本改绑", async ({ sourceProject, sourceChannel, allowsText }) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const tasks = "/api/v1/projects/project/channels/channel/tasks";
  const taskPath = tasks + "/downstream";
  const upstreamPath = `/api/v1/projects/${sourceProject}/channels/${sourceChannel}/tasks/upstream`;
  const oldRef = allowsText ? { artifact_id: "", version_id: "" } : { artifact_id: "report", version_id: "v1" };
  const old = { id: "old", summary: "原提交", task_revision: 1, artifacts: allowsText ? [] : [oldRef] };
  const text = { id: "text-new", summary: "修订文字报告", task_revision: 2 };
  const artifactRef = { artifact_id: "report", version_id: "v3" };
  const artifact = { id: "artifact-new", summary: "修订成果报告", task_revision: 3, artifacts: [artifactRef] };
  const downstream = {
    id: "downstream", title: "下游检查", status: "open", pins: [{
      source_project_id: sourceProject, source_channel_id: sourceChannel, dependency_task_id: "upstream", ready_when: "submitted",
      pin: { ...oldRef, submission_id: old.id, task_revision: old.task_revision },
    }],
  };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return {};
    if (path === tasks) return { items: [downstream] };
    if (path === taskPath) return downstream;
    if (path === upstreamPath) return { id: "upstream", title: "上游报告" };
    if (path === upstreamPath + "/submissions") return { items: allowsText ? [text, old] : [artifact, text, old] };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "下游检查 · 进行中" }));
  fireEvent.click(await screen.findByText("依赖与版本钉选"));
  fireEvent.click(await screen.findByText("改绑依赖版本"));
  const select = await screen.findByRole("combobox", { name: allowsText ? "可改绑提交版本" : "可改绑成果版本" });
  const choices = within(select);
  expect(choices.queryByRole("option", { name: /^原提交/ })).not.toBeInTheDocument();
  if (!allowsText) expect(choices.queryByRole("option", { name: /修订文字报告/ })).not.toBeInTheDocument();
  const choice = choices.getByRole<HTMLOptionElement>("option", {
    name: allowsText ? "修订文字报告 · 任务版本 2 · 文字提交" : "修订成果报告 · 任务版本 3 · 成果版本",
  });
  expect(choice).toBeVisible();
  fireEvent.change(select, { target: { value: choice.value } });
  fireEvent.click(screen.getByRole("button", { name: "确认改绑" }));

  expect(await screen.findByText("依赖版本已改绑。")).toBeVisible();
  const writes = request.mock.calls.filter(([, options]) => options?.method === "POST");
  expect(writes).toStrictEqual([[taskPath + "/dependencies/upstream/rebind", {
    method: "POST",
    body: allowsText ? { artifact_id: "", version_id: "", submission_id: text.id, task_revision: text.task_revision } :
      { ...artifactRef, submission_id: artifact.id, task_revision: artifact.task_revision },
  }]]);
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
