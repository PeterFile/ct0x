import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { Member } from "../../api/types";
import type { ApiRequest } from "./shared";

const scope = { project_id: "delivery", channel_id: "main", thread_id: "delivery-thread" };
const projects = "/api/v1/projects";
const delivery = projects + "/delivery";
const research = projects + "/research";
const main = delivery + "/channels/main";
const tasks = main + "/tasks";
const deliveryProject = { id: "delivery", name: "交付项目" };
const researchProject = { id: "research", name: "调研项目" };
const local = { id: "local", title: "当前频道报告", status: "open" };
const submitted = { id: "submission-1", summary: "原始提交", task_revision: 2, artifacts: [{ artifact_id: "report", version_id: "v1" }] };

async function pick(view: ReturnType<typeof within>, label: string, name: string | RegExp) {
  const select = await view.findByLabelText(label);
  const option = await within(select).findByRole<HTMLOptionElement>("option", { name });
  fireEvent.change(select, { target: { value: option.value } });
}

it.each([
  { project: delivery, name: deliveryProject.name, projectID: deliveryProject.id },
  { project: research, name: researchProject.name, projectID: researchProject.id },
])("在 $name 的其他频道选择上游提交并钉选精确版本", async ({ project, name, projectID }) => {
  const upstream = { id: "upstream", title: "调研报告", status: "submitted" };
  const source = project + "/channels/notes/tasks";
  const submissions = source + "/upstream/submissions";
  const textOnly = { id: "submission-3", summary: "仅文字报告", task_revision: 4 };
  const latestArtifact = { ...submitted, id: "submission-2", task_revision: 3, artifacts: [{ artifact_id: "report", version_id: "v2" }] };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === tasks && options?.method === "POST") return { id: "downstream" };
    if (path === tasks) return { items: [local] };
    if (path === projects) return projectID === "delivery" ? { items: [deliveryProject] } : { items: [deliveryProject], next_cursor: "more-projects" };
    if (path === projects + "?before=more-projects") return { items: [researchProject] };
    if (path === project + "/channels") return { items: [{ id: "notes", project_id: projectID, name: "资料频道" }] };
    if (path === source) return { items: [], next_cursor: "older-tasks" };
    if (path === source + "?before=older-tasks") return { items: [upstream] };
    if (path === submissions) return { items: [textOnly, latestArtifact], next_cursor: "older-submissions" };
    if (path === submissions + "?before=older-submissions") return { items: [submitted] };
    if (path.startsWith(tasks + "/downstream")) return { id: "downstream", title: "核对调研", status: "open", items: [] };
    throw new Error(path);
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  const form = within(screen.getByRole("region", { name: "新建任务" }));
  await form.findByRole("option", { name: local.title });
  expect(request.mock.calls.map(([path]) => path)).toEqual([tasks]);
  fireEvent.change(form.getByLabelText("任务目标"), { target: { value: "核对调研" } });
  fireEvent.change(form.getByLabelText("验收条件"), { target: { value: "核对原始提交" } });
  fireEvent.click(form.getByRole("checkbox", { name: "从其他频道选择上游任务" }));
  if (projectID === "research") fireEvent.click(await form.findByRole("button", { name: "下一页" }));
  await pick(form, "来源项目", name);
  await pick(form, "来源频道", "资料频道");
  fireEvent.click(await form.findByRole("button", { name: "下一页" }));
  await pick(form, "上游任务", upstream.title);
  const submit = form.getByRole("button", { name: "创建任务" });
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  const versions = within(await form.findByLabelText("上游成果版本"));
  expect(versions.queryByRole("option", { name: /仅文字报告/ })).toBeNull();
  fireEvent.click(await form.findByRole("button", { name: "下一页" }));
  await pick(form, "上游成果版本", /原始提交.*成果版本/);
  expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toHaveLength(0);
  fireEvent.click(submit);
  expect(await screen.findByText("任务已登记。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(tasks, { method: "POST", body: expect.objectContaining({
    thread_id: scope.thread_id,
    dependencies: [{
      source_project_id: projectID, source_channel_id: "notes", dependency_task_id: upstream.id, ready_when: "accepted",
      pin: { submission_id: "submission-1", artifact_id: "report", version_id: "v1", task_revision: 2 },
    }],
  }) });
});

it("更换来源频道和项目会清除任务和版本，且阻止提交旧依赖", async () => {
  const first = { id: "first", project_id: "research", name: "原资料频道" };
  const second = { id: "second", project_id: "research", name: "新资料频道" };
  const responses: Record<string, unknown> = {
    [tasks]: { items: [local] },
    [projects]: { items: [deliveryProject, researchProject] },
    [delivery + "/channels"]: { items: [] },
    [research + "/channels"]: { items: [first, second] },
    [research + "/channels/first/tasks"]: { items: [{ id: "upstream", title: "原上游", status: "submitted" }] },
    [research + "/channels/first/tasks/upstream/submissions"]: { items: [submitted] },
    [research + "/channels/second/tasks"]: { items: [{ id: "other", title: "新上游", status: "submitted" }] },
  };
  const request = vi.fn(async (path: string, _options?: Parameters<ApiRequest>[1]) => responses[path]);
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  const form = within(screen.getByRole("region", { name: "新建任务" }));
  fireEvent.change(form.getByLabelText("任务目标"), { target: { value: "依赖核对" } });
  fireEvent.change(form.getByLabelText("验收条件"), { target: { value: "检查来源" } });
  const cross = form.getByRole("checkbox", { name: "从其他频道选择上游任务" });
  fireEvent.click(cross);
  await pick(form, "来源项目", researchProject.name);
  await pick(form, "来源频道", first.name);
  await pick(form, "上游任务", "原上游");
  await pick(form, "上游成果版本", /原始提交/);
  const submit = form.getByRole("button", { name: "创建任务" });
  expect(submit).toBeEnabled();
  await pick(form, "来源频道", second.name);
  expect(form.queryByLabelText("上游成果版本")).toBeNull();
  await form.findByRole("option", { name: "新上游" });
  expect(form.getByLabelText("上游任务")).toHaveValue("");
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  await pick(form, "来源项目", deliveryProject.name);
  expect(form.queryByRole("option", { name: second.name })).toBeNull();
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toHaveLength(0);
  fireEvent.click(cross);
  expect(form.getByLabelText("上游任务")).toHaveValue("");
  expect(form.getByLabelText("任务目标")).toHaveValue("依赖核对");
});

it("把所选历史成果版本授权给目标频道话题中的活跃成员", async () => {
  const path = main + "/artifacts";
  const versions = path + "/report/versions";
  const target = research + "/channels/intake";
  const other = research + "/channels/review";
  const opened = { id: "intake", project_id: "research", name: "接收频道" };
  const first = { id: "receiving-thread", title: "复核话题" };
  const second = { id: "other-thread", title: "另一话题" };
  const worker = { id: "worker", name: "活跃成员", status: "active" };
  const historical = { id: "v1", created_at: "2026-12-01", applied: true };
  const current = { id: "v2", created_at: "2026-12-02", applied: true };
  const responses: Record<string, unknown> = {
    [path]: { items: [{ ...scope, id: "report", name: "成果报告", current_version_id: current.id }] },
    [versions]: { items: [current, historical] },
    [versions + "/v1/content"]: { version: historical, encoding: "utf-8", content: "历史版本正文" },
    [versions + "/v2/content"]: { version: current, encoding: "utf-8", content: "当前版本正文" },
    [main + "/threads"]: { items: [{ id: scope.thread_id, title: "交付话题" }] },
    [projects]: { items: [deliveryProject, researchProject] },
    [delivery + "/channels"]: { items: [] },
    [research + "/channels"]: { items: [opened, { id: "review", project_id: "research", name: "复审频道" }] },
    [target + "/threads"]: { items: [first, second] },
    [target + "/members"]: { items: [worker, { id: "left", name: "离开成员", status: "left" },
      { id: "other", name: "另一话题的限定成员", status: "active", thread_id: second.id }] },
    [other + "/threads"]: { items: [] },
    [other + "/members"]: { items: [] },
  };
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (endpoint === target + "/artifact-read-grants" && options?.method === "POST") return { version_id: historical.id };
    if (endpoint in responses) return responses[endpoint];
    throw new Error(endpoint);
  });
  render(<OperationsPanel section="artifacts" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "成果报告" }));
  fireEvent.click(await screen.findByRole("button", { name: /^已发布/ }));
  await screen.findByText("历史版本正文");
  expect(request.mock.calls.some(([endpoint]) => [projects, main + "/threads", main + "/artifact-read-grants"].includes(endpoint))).toBe(false);
  fireEvent.click(screen.getByText("授权读取此版本"));
  const form = within(screen.getByRole("region", { name: "成果详情" }));
  fireEvent.click(await form.findByRole("checkbox", { name: "分享给其他频道" }));
  await pick(form, "目标项目", researchProject.name);
  await pick(form, "目标频道", opened.name);
  await pick(form, "分享话题", first.title);
  await pick(form, "接收成员", worker.name);
  expect(form.queryByRole("option", { name: "离开成员" })).toBeNull();
  expect(form.queryByRole("option", { name: "另一话题的限定成员" })).toBeNull();
  const submit = form.getByRole("button", { name: "确认只读分享" });
  expect(submit).toBeEnabled();
  await pick(form, "分享话题", second.title);
  expect(form.getByLabelText("接收成员")).toHaveValue("");
  expect(submit).toBeDisabled();
  await pick(form, "接收成员", "另一话题的限定成员");
  await pick(form, "目标频道", "复审频道");
  expect(form.queryByRole("option", { name: second.title })).toBeNull();
  expect(form.queryByRole("option", { name: worker.name })).toBeNull();
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  await pick(form, "目标项目", deliveryProject.name);
  expect(form.queryByRole("option", { name: "复审频道" })).toBeNull();
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  await pick(form, "目标项目", researchProject.name);
  await pick(form, "目标频道", opened.name);
  await pick(form, "分享话题", first.title);
  await pick(form, "接收成员", worker.name);
  expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toHaveLength(0);
  fireEvent.click(submit);
  expect(await screen.findByText("已授权读取所选版本。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(target + "/artifact-read-grants", { method: "POST", body: {
    source_project_id: scope.project_id, source_channel_id: scope.channel_id,
    artifact_id: "report", version_id: "v1", thread_id: first.id, recipient_member_id: worker.id,
  } });
});

it("目标频道没有自有成果时仍可分页查看并撤回收到的显式授权", async () => {
  const targetScope = { project_id: "research", channel_id: "intake", thread_id: "another-thread" };
  const channel = research + "/channels/intake";
  const path = channel + "/artifact-read-grants";
  const member: Member = { ...targetScope, thread_id: undefined, id: "worker", name: "接收者", status: "active", join_kind: "manual", created_at: "2026-12-01" };
  const thread = { ...targetScope, thread_id: undefined, id: "receiving-thread", title: "复核话题", topic_key: "review", status: "open" as const, created_at: "2026-12-01" };
  let grant = { ...targetScope, thread_id: thread.id, recipient_member_id: member.id,
    source_project_id: scope.project_id, source_channel_id: scope.channel_id,
    id: "grant-1", artifact_id: "report", version_id: "v1", status: "active", created_at: "2026-12-02" };
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (endpoint === channel + "/artifacts") return { items: [] };
    if (endpoint === path) return { items: [], next_cursor: "more-grants" };
    if (endpoint === path + "?before=more-grants") return { items: [grant] };
    if (endpoint === path + "/grant-1" && options?.method === "DELETE") {
      grant = { ...grant, status: "revoked" };
      return grant;
    }
    throw new Error(endpoint);
  });
  render(<OperationsPanel section="artifacts" scope={targetScope} revision={0} members={[member]} threads={[thread]} request={request as ApiRequest} />);
  await screen.findByText("当前频道没有成果。");
  expect(request.mock.calls.map(([endpoint]) => endpoint)).toEqual([channel + "/artifacts"]);
  fireEvent.click(screen.getByText("本频道的成果读取授权"));
  fireEvent.click(await screen.findByRole("button", { name: "下一页" }));
  const row = within((await screen.findByText(member.name!)).closest("article")!);
  expect(row.getByText(thread.title)).toBeVisible();
  expect(row.getByText("v1")).not.toBeVisible();
  fireEvent.click(row.getByText("查看技术标识"));
  expect(row.getByText("v1")).toBeVisible();
  expect(row.getByText("有效")).toBeVisible();
  fireEvent.click(row.getByRole("button", { name: "撤回读取授权" }));
  await waitFor(() => expect(request).toHaveBeenCalledWith(path + "/grant-1", { method: "DELETE", body: null }));
  expect(await row.findByText("已撤回")).toBeVisible();
  expect(row.queryByRole("button", { name: "撤回读取授权" })).toBeNull();
});
