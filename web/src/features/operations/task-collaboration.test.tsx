import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { Member, Policy } from "../../api/types";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

const scope = { project_id: "project", channel_id: "channel" };
const channel = "/api/v1/projects/project/channels/channel";
const tasks = channel + "/tasks";
const path = tasks + "/task";
const policyPath = channel + "/policy";
const created_at = "2026-12-03T00:00:00Z";
const member = (id: string, name: string): Member => ({
  ...scope, id, name, role: "协作", provider_id: "native", lifecycle: "permanent", join_kind: "manual", status: "active", created_at,
});
const members = [member("owner", "陈负责人"), member("worker", "周协作者"), member("coordinator", "吴协调员")];
const providers = [
  { id: "native", mcp_tool_route: true, observed_capabilities: { mcp: false } },
  { id: "acp", mcp_tool_route: true, observed_capabilities: { mcp: false } },
  { id: "non-interactive", mcp_tool_route: false, observed_capabilities: { mcp: false } },
  { id: "acp-without-route", mcp_tool_route: false, capabilities: { mcp_tool_route: true }, observed_capabilities: { mcp: true } },
];
const task = {
  ...scope, id: "task", title: "核查样本", status: "running", startable: false, revision: 1, assignee_member_id: "owner", active_attempt_id: "owner-attempt",
  mandate: { id: "mandate", status: "active", authority_generation: 1 },
  assignment: { id: "assignment", member_id: "owner", mandate_id: "mandate", status: "active" },
};
const provenance = { ...scope, task_id: task.id, task_revision: 1, assignment_id: "assignment", mandate_id: "mandate", authority_generation: 1, created_at };
const ownerAttempt = { ...provenance, id: task.active_attempt_id, state: "starting" };
const ownerTurn = { ...scope, id: "owner-turn", member_id: "owner", task_id: task.id };
const executionPolicyPath = policyPath;
type CollaborationPolicy = Pick<Policy, "coordinator_member_id" | "enabled" | "allow_preparation" | "discussion_budget">;
const preparationPolicy: CollaborationPolicy = { enabled: true, allow_preparation: true, discussion_budget: 1 };
const delegation = {
  ...provenance, id: "delegation", delegate_member_id: "worker", owner_member_id: "owner", author_id: "user",
  author_turn_id: "owner-turn", author_attempt_id: "owner-attempt", notice_message_id: "delegation-message",
  question: "核查周末样本", status: "reported",
};
const report = {
  ...provenance, id: "report", member_id: "worker", author_id: "worker", author_turn_id: "child-turn", notice_message_id: "child-message",
  delegation_id: delegation.id, report: "样本的来源已核对",
};
const handback = {
  ...provenance, id: "handback", member_id: "owner", author_id: "user", author_turn_id: "owner-turn",
  coordinator_member_id: "coordinator", report: "后续范围请协调员确认",
};

async function openDelegate() {
  const button = await screen.findByRole("button", { name: "发起委派" });
  await waitFor(() => expect(button).toBeEnabled());
  expect(screen.queryByLabelText("委派问题")).toBeNull();
  fireEvent.click(button);
  expect(screen.getByLabelText("协作成员")).toHaveFocus();
  expect(screen.getByRole("button", { name: "委派工作" })).toBeDisabled();
}

async function openHandback() {
  const button = await screen.findByRole("button", { name: /^回交给当前协调员 · / });
  await waitFor(() => expect(button).toBeEnabled());
  expect(screen.queryByLabelText("回交说明")).toBeNull();
  fireEvent.click(button);
  expect(screen.getByLabelText("回交说明")).toHaveFocus();
  expect(screen.getByRole("button", { name: "回交协调员" })).toBeDisabled();
}

it("从任务详情委派、回交并查看归档的任务内协作证据", async () => {
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "receipt", coordinator_member_id: "coordinator" };
    if (endpoint === tasks) return { items: [task] };
    if (endpoint === path) return task;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === executionPolicyPath) return { ...preparationPolicy, coordinator_member_id: members[2].id };
    if (endpoint === path + "/delegations") return { items: [delegation] };
    if (endpoint === path + "/reports") return { items: [report, handback] };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={members} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  const summary = await within(await screen.findByRole("region", { name: "任务详情" })).findByText("任务内协作");
  fireEvent.click(summary);
  const details = within(summary.closest("details")!);
  expect(await details.findByText("核查周末样本")).toBeVisible();
  expect(details.getByText("已回报")).toBeVisible();
  expect(details.getByText("样本的来源已核对")).toBeVisible();
  expect(details.getByText("后续范围请协调员确认")).toBeVisible();
  expect(details.getByText("child-turn")).not.toBeVisible();
  fireEvent.click(within(details.getByText("样本的来源已核对").closest("article")!).getByText("查看报告标识"));
  expect(details.getByText("child-turn")).toBeVisible();
  expect(details.getByText(report.id)).toBeVisible();
  expect(details.queryByText("附上委派成果版本")).toBeNull();
  expect(details.queryByText("附上回交成果版本")).toBeNull();
  await openDelegate();
  fireEvent.change(await details.findByLabelText("协作成员"), { target: { value: "worker" } });
  fireEvent.change(details.getByLabelText("委派问题"), { target: { value: "核查工作日样本" } });
  fireEvent.click(details.getByRole("button", { name: "委派工作" }));
  expect(await screen.findByText(/^委派已登记 · .+。投递与回报请查委派记录。$/)).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations", {
    method: "POST", body: expect.objectContaining({ delegate_member_id: "worker", question: "核查工作日样本" }),
  });
  await openHandback();
  fireEvent.change(details.getByLabelText("回交说明"), { target: { value: "请确认下一阶段的范围" } });
  fireEvent.click(details.getByRole("button", { name: "回交协调员" }));
  expect(await screen.findByText("工作已回交 · 吴协调员。任务状态请查概览。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/handbacks", {
    method: "POST", body: expect.objectContaining({ report: "请确认下一阶段的范围" }),
  });
});

it("委派只需成员具备回交能力，更换名单后不能误派给其他人", async () => {
  const handbackOnly = { ...members[1], tools: ["handback_work"] } satisfies Member;
  const explicit = { ...member("reader", "指定读取和回交的成员"), tools: ["handback_work", "read_attachment"] } satisfies Member;
  const readOnly = { ...member("read-only", "只可读取的成员"), tools: ["read_attachment"] } satisfies Member;
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "receipt", coordinator_member_id: "coordinator" };
    if (endpoint === tasks) return { items: [task] };
    if (endpoint === path) return task;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === executionPolicyPath) return preparationPolicy;
    return { items: [] };
  });
  const panel = (channelMembers: Member[]) => <OperationsPanel section="tasks" scope={scope} revision={0}
    members={channelMembers} request={request as ApiRequest} />;
  const { rerender } = render(panel([members[0], handbackOnly, members[2], explicit, readOnly]));
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const delegation = within(await taskDetails.findByRole("region", { name: "任务委派" }));
  await openDelegate();
  const selector = await delegation.findByLabelText("协作成员");
  const targetOptions = within(selector);
  const submit = delegation.getByRole("button", { name: "委派工作" });
  const question = delegation.getByLabelText("委派问题");
  expect(targetOptions.getByRole("option", { name: handbackOnly.name })).toBeInTheDocument();
  expect(targetOptions.queryByRole("option", { name: readOnly.name })).not.toBeInTheDocument();
  fireEvent.change(selector, { target: { value: handbackOnly.id } });
  fireEvent.change(question, { target: { value: "请核查描述" } });
  rerender(panel([members[0], members[2], explicit, readOnly]));
  expect(selector).toHaveValue("");
  expect(submit).toBeDisabled();
  expect(question).toHaveValue("请核查描述");
  rerender(panel([members[0], handbackOnly, members[2], explicit, readOnly]));
  expect(selector).toHaveValue("");
  expect(submit).toBeDisabled();
  fireEvent.change(selector, { target: { value: handbackOnly.id } });
  fireEvent.click(submit);
  expect(await screen.findByText(/^委派已登记 · .+。投递与回报请查委派记录。$/)).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations", {
    method: "POST", body: { delegate_member_id: handbackOnly.id, question: "请核查描述" },
  });

  rerender(panel([members[0], members[2], explicit, readOnly]));
  expect(selector).toHaveValue("");
  expect(targetOptions.getByRole("option", { name: explicit.name })).toBeVisible();
  fireEvent.submit(submit.closest("form")!);
  expect(request.mock.calls.filter(([endpoint, options]) => endpoint === path + "/delegations" && options?.method === "POST")).toHaveLength(1);
});

it("当前执行排队时等待负责人轮次，确认策略后才开放委派和回交", async () => {
  let attempt: typeof ownerAttempt & { turn_id?: string } = ownerAttempt;
  let resolvePolicy!: (policy: CollaborationPolicy) => void;
  const policy = new Promise<CollaborationPolicy>(resolve => { resolvePolicy = resolve; });
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint === tasks) return { items: [task] };
    if (endpoint === path) return task;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [
      { ...ownerAttempt, id: "previous-attempt", turn_id: "previous-turn" }, attempt,
    ] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === executionPolicyPath) return policy;
    return { items: [] };
  });
  const panel = (revision: number) => <OperationsPanel section="tasks" scope={scope} revision={revision} members={members} request={request as ApiRequest} />;
  const { rerender } = render(panel(0));
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  fireEvent.click(await within(await screen.findByRole("region", { name: "任务详情" })).findByText("任务内协作"));
  const delegation = within(await screen.findByRole("region", { name: "任务委派" }));
  const handback = within(screen.getByRole("region", { name: "报告与回交" }));
  await delegation.findByText("本页没有委派记录");
  expect([
    delegation.queryByRole("button", { name: /发起委派|委派工作/ }),
    handback.queryByRole("button", { name: /回交协调员|回交给当前协调员/ }),
  ]).toEqual([null, null]);
  expect(await screen.findByText("等待负责人开始执行。")).toBeVisible();

  attempt = { ...ownerAttempt, state: "running", turn_id: ownerTurn.id };
  rerender(panel(1));
  await waitFor(() => expect(request).toHaveBeenCalledWith(executionPolicyPath, expect.anything()));
  expect(delegation.queryByRole("button", { name: /发起委派|委派工作/ })).not.toBeInTheDocument();
  expect(handback.queryByRole("button", { name: /回交协调员|回交给当前协调员/ })).not.toBeInTheDocument();
  await act(async () => resolvePolicy({ ...preparationPolicy, coordinator_member_id: members[2].id }));
  expect(await delegation.findByRole("button", { name: "发起委派" })).toBeEnabled();
  expect(await handback.findByRole("button", { name: /^回交给当前协调员 · / })).toBeEnabled();
  expect(screen.queryByText("等待负责人开始执行。")).not.toBeInTheDocument();
});

it.each<{ label: string; coordinator?: Member; coordinatorID?: string }>([
  { label: "频道未配置协调员" },
  { label: "协调员就是负责人", coordinatorID: members[0].id },
  { label: "协调员不在频道", coordinatorID: members[2].id },
  { label: "协调员已退出", coordinator: { ...members[2], status: "left" } },
  { label: "协调员仅属于任务", coordinator: { ...members[2], task_id: task.id } },
])("$label 时隐藏回交表单并允许委派", async ({ coordinator, coordinatorID = coordinator?.id }) => {
  const linkedTask = task;
  let resolvePolicy!: (policy: CollaborationPolicy) => void;
  const policy = new Promise<CollaborationPolicy>(resolve => { resolvePolicy = resolve; });
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint === tasks) return { items: [linkedTask] };
    if (endpoint === path) return linkedTask;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === executionPolicyPath) return policy;
    return { items: [] };
  });
  const channelMembers = coordinator ? [members[0], members[1], coordinator] : members.slice(0, 2);
  render(<OperationsPanel section="tasks" scope={scope} revision={0}
    members={channelMembers} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  fireEvent.click(await within(await screen.findByRole("region", { name: "任务详情" })).findByText("任务内协作"));
  await waitFor(() => expect(request).toHaveBeenCalledWith(executionPolicyPath, expect.anything()));
  await act(async () => resolvePolicy({ ...preparationPolicy, coordinator_member_id: coordinatorID }));
  expect(await screen.findByRole("button", { name: "发起委派" })).toBeEnabled();
  const handback = within(screen.getByRole("region", { name: "报告与回交" }));
  expect(handback.queryByRole("button", { name: /回交协调员|回交给当前协调员/ })).not.toBeInTheDocument();
  expect(handback.queryByLabelText("回交说明")).not.toBeInTheDocument();
});

it.each([
  { label: "未启用", settings: { enabled: false } },
  { label: "禁止准备工作", settings: { allow_preparation: false } },
  { label: "讨论预算为零", settings: { discussion_budget: 0 } },
])("关联任务的执行策略$label时隐藏委派并允许回交", async ({ settings }) => {
  const linkedTask = task;
  const coordinator = { ...members[2] };
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint === tasks) return { items: [linkedTask] };
    if (endpoint === path) return linkedTask;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === executionPolicyPath) return { ...preparationPolicy, ...settings, coordinator_member_id: coordinator.id };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0}
    members={[members[0], members[1], coordinator]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const handback = within(await taskDetails.findByRole("region", { name: "报告与回交" }));
  expect(await handback.findByRole("button", { name: /^回交给当前协调员 · / })).toBeEnabled();
  const delegation = within(taskDetails.getByRole("region", { name: "任务委派" }));
  expect(delegation.queryByRole("button", { name: /发起委派|委派工作/ })).not.toBeInTheDocument();
  expect(delegation.queryByLabelText("委派问题")).not.toBeInTheDocument();
});

it("按负责人当前任务执行提供委派和回交", async () => {
  const linkedTask = { ...task, revision: 2 };
  const originMember = { ...member("other-task", "另一任务专属成员"), task_id: "other-task" };
  const executionMember = { ...member("execution-only", "本任务的 ACP 成员"), task_id: task.id, provider_id: "acp" };
  const unavailable: Member[] = [
    { ...member("text-only", "非交互成员"), provider_id: "non-interactive", tools: ["handback_work"] },
    { ...member("acp-without-route", "无工具路由的 ACP 成员"), provider_id: "acp-without-route" },
    { ...member("unconfigured", "运行器未配置的成员"), provider_id: "unconfigured" },
  ];
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "receipt", coordinator_member_id: "coordinator" };
    if (endpoint === tasks) return { items: [linkedTask] };
    if (endpoint === path) return linkedTask;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [
      { ...ownerAttempt, id: "earlier-attempt", turn_id: "earlier-turn" },
      { ...ownerAttempt, task_revision: linkedTask.revision, turn_id: ownerTurn.id },
    ] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === executionPolicyPath) return { ...preparationPolicy, coordinator_member_id: members[2].id };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[...members, originMember, executionMember, ...unavailable]}
    request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const delegation = within(await taskDetails.findByRole("region", { name: "任务委派" }));
  await openDelegate();
  const selector = await delegation.findByLabelText("协作成员");
  const options = within(selector);
  const executionOption = await options.findByRole<HTMLOptionElement>("option", { name: executionMember.name });
  expect(options.getAllByRole("option").map(option => option.textContent)).toEqual([
    "选择本任务的协作成员", "周协作者", "吴协调员", executionMember.name,
  ]);
  fireEvent.change(selector, { target: { value: executionOption.value } });
  fireEvent.change(delegation.getByLabelText("委派问题"), { target: { value: "核查华北样本" } });
  fireEvent.click(delegation.getByRole("button", { name: "委派工作" }));
  expect(await screen.findByText(/^委派已登记 · .+。投递与回报请查委派记录。$/)).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations", {
    method: "POST", body: expect.objectContaining({ delegate_member_id: executionMember.id, question: "核查华北样本" }),
  });
  const handback = within(taskDetails.getByRole("region", { name: "报告与回交" }));
  await openHandback();
  fireEvent.change(await handback.findByLabelText("回交说明"), { target: { value: "请确认本次委派的范围" } });
  fireEvent.click(handback.getByRole("button", { name: "回交协调员" }));
  expect(await screen.findByText("工作已回交 · 吴协调员。任务状态请查概览。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/handbacks", {
    method: "POST", body: expect.objectContaining({ report: "请确认本次委派的范围" }),
  });
});

it("回交只发送文字报告并拒绝执行已换代的陈旧请求", async () => {
  const linkedTask = task;
  let rejectStaleAttempt = false;
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") {
      if (rejectStaleAttempt) {
        throw { status: 404, problem: { code: "not_found", message: "执行已换代" } };
      }
      return { id: "receipt", coordinator_member_id: "coordinator" };
    }
    if (endpoint === tasks) return { items: [linkedTask] };
    if (endpoint === path) return linkedTask;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === executionPolicyPath) return { ...preparationPolicy, coordinator_member_id: members[2].id };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0}
    members={members} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const handback = within(await taskDetails.findByRole("region", { name: "报告与回交" }));
  await openHandback();
  const reportInput = await handback.findByLabelText("回交说明");
  const submit = handback.getByRole("button", { name: "回交协调员" });
  fireEvent.change(reportInput, { target: { value: "交回工作" } });
  fireEvent.click(submit);
  expect(await screen.findByText("工作已回交 · 吴协调员。任务状态请查概览。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/handbacks", {
    method: "POST", body: { report: "交回工作" },
  });

  expect(reportInput).toHaveValue("");
  fireEvent.change(reportInput, { target: { value: "交回工作" } });
  await waitFor(() => expect(submit).toBeEnabled());
  rejectStaleAttempt = true;
  fireEvent.click(submit);
  expect(await screen.findByRole("alert")).toHaveTextContent("执行已换代");
  const writes = request.mock.calls.filter(([, options]) => options?.method === "POST");
  const expected = [path + "/handbacks", { method: "POST", body: { report: "交回工作" } }];
  expect(writes).toEqual([expected, expected]);
});

it.each(["unknown", "cancel_requested"] as const)("负责人执行处于 %s 冻结状态时隐藏委派和回交表单", async frozenState => {
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint === tasks) return { items: [task] };
    if (endpoint === path) return task;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, state: frozenState, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return { ...ownerTurn, state: frozenState };
    if (endpoint === executionPolicyPath) return { ...preparationPolicy, coordinator_member_id: members[2].id };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={members} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  expect(await taskDetails.findByText(frozenState === "unknown" ? "负责人本轮执行待核对，暂不能委派或回交。" : "负责人本轮执行取消中，暂不能委派或回交。")).toBeVisible();
  expect(taskDetails.queryByRole("button", { name: /发起委派|委派工作/ })).not.toBeInTheDocument();
  expect(taskDetails.queryByRole("button", { name: /回交协调员|回交给当前协调员/ })).not.toBeInTheDocument();
});

it.each([
  ["aborted", "succeeded"],
  ["aborted", undefined],
  ["aborted_after_crash", "running"],
  ["failed_reconciled", "succeeded"],
  ["succeeded", "failed_reconciled"],
] as const)("尝试为 %s 或轮次为 %s 时暂停新委派，新的执行可以继续委派", async (attemptState, turnState) => {
  const previous = { ...ownerAttempt, state: attemptState, turn_id: turnState ? ownerTurn.id : undefined };
  const next = { ...ownerAttempt, id: "next-attempt", state: "succeeded", turn_id: "next-turn" };
  let current = task;
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "receipt", coordinator_member_id: "coordinator" };
    if (endpoint === tasks) return { items: [current] };
    if (endpoint === path) return current;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: current === task ? [previous] : [next, previous] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return { ...ownerTurn, state: turnState };
    if (endpoint === "/api/v1/me/agent-runs/" + next.turn_id) return { ...ownerTurn, id: next.turn_id, state: next.state };
    if (endpoint === executionPolicyPath) return { ...preparationPolicy, coordinator_member_id: members[2].id };
    if (endpoint === path + "/delegations") return { items: [delegation] };
    if (endpoint === path + "/reports") return { items: [report] };
    return { items: [] };
  });
  const panel = (revision: number) => <OperationsPanel section="tasks" scope={scope} revision={revision} members={members} request={request as ApiRequest} />;
  const { rerender } = render(panel(0));
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const unavailable = /负责人当前执行已结束.*发起委派/;
  expect(await taskDetails.findByText(unavailable)).toBeVisible();
  expect(taskDetails.queryByRole("button", { name: /发起委派|委派工作/ })).not.toBeInTheDocument();
  expect(taskDetails.queryByText("等待负责人开始执行。")).not.toBeInTheDocument();
  expect(await taskDetails.findByText("核查周末样本")).toBeVisible();
  expect(await taskDetails.findByText("样本的来源已核对")).toBeVisible();
  if (turnState) expect(await taskDetails.findByRole("button", { name: /^回交给当前协调员 · / })).toBeEnabled();

  current = { ...task, active_attempt_id: next.id };
  rerender(panel(1));
  await openDelegate();
  fireEvent.change(await taskDetails.findByLabelText("协作成员"), { target: { value: "worker" } });
  expect(taskDetails.queryByText(unavailable)).not.toBeInTheDocument();
  fireEvent.change(taskDetails.getByLabelText("委派问题"), { target: { value: "核查新样本" } });
  fireEvent.click(taskDetails.getByRole("button", { name: "委派工作" }));
  expect(await screen.findByText(/^委派已登记 · .+。投递与回报请查委派记录。$/)).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations", {
    method: "POST", body: expect.objectContaining({ delegate_member_id: "worker", question: "核查新样本" }),
  });
});
