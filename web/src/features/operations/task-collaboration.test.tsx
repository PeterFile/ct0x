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
  { id: "native", verifier_tools: true, capabilities: { mcp: false } },
  { id: "acp", verifier_tools: true, capabilities: { mcp: false } },
  { id: "non-interactive", verifier_tools: false, capabilities: { mcp: false } },
  { id: "acp-without-route", verifier_tools: false, capabilities: { mcp: true } },
];
const artifact = { artifact_id: "report", version_id: "pinned-v1" };
const artifactPath = channel + "/artifacts";
const listedArtifact = { ...scope, id: artifact.artifact_id, name: "样本报告", current_version_id: artifact.version_id, created_at };
const otherArtifact = { ...listedArtifact, id: "other-report", name: "交接摘要", current_version_id: "other-v1" };
const listedVersion = { ...artifact, id: artifact.version_id, applied: true, created_at };
const otherVersion = { artifact_id: otherArtifact.id, id: otherArtifact.current_version_id, applied: true, created_at };
const task = {
  ...scope, id: "task", thread_id: "execution", title: "核查样本", status: "open", revision: 1, assignee_member_id: "owner", active_attempt_id: "owner-attempt",
  mandate: { id: "mandate", status: "active", authority_generation: 1 },
  assignment: { id: "assignment", member_id: "owner", mandate_id: "mandate" },
};
const provenance = { ...scope, task_id: task.id, task_revision: 1, assignment_id: "assignment", mandate_id: "mandate", authority_generation: 1, created_at };
const ownerAttempt = { ...provenance, id: task.active_attempt_id, state: "starting" };
const ownerTurn = { ...scope, id: "owner-turn", member_id: "owner", thread_id: "execution" };
const executionPolicyPath = policyPath + "?thread_id=" + ownerTurn.thread_id;
type CollaborationPolicy = Pick<Policy, "coordinator_member_id" | "enabled" | "allow_preparation" | "discussion_budget">;
const preparationPolicy: CollaborationPolicy = { enabled: true, allow_preparation: true, discussion_budget: 1 };
const delegation = {
  ...provenance, id: "delegation", delegate_member_id: "worker", owner_member_id: "owner", author_id: "user",
  author_turn_id: "owner-turn", author_attempt_id: "owner-attempt", notice_message_id: "delegation-message",
  question: "核查周末样本", artifacts: [artifact], status: "reported",
};
const report = {
  ...provenance, id: "report", member_id: "worker", author_id: "worker", author_turn_id: "child-turn", notice_message_id: "child-message",
  delegation_id: delegation.id, report: "样本的来源已核对", artifacts: [artifact],
};
const handback = {
  ...provenance, id: "handback", member_id: "owner", author_id: "user", author_turn_id: "owner-turn",
  coordinator_member_id: "coordinator", report: "后续范围请协调员确认",
};

it("从任务详情委派、回交并查看归档的任务内协作证据", async () => {
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "receipt" };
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
  const summary = await within(await screen.findByRole("region", { name: "任务详情" })).findByText("任务内协作");
  fireEvent.click(summary);
  const details = within(summary.closest("details")!);
  expect(await details.findByText("核查周末样本")).toBeVisible();
  expect(details.getByText("已回报")).toBeVisible();
  expect(details.getByText("样本的来源已核对")).toBeVisible();
  expect(details.getByText("后续范围请协调员确认")).toBeVisible();
  expect(details.getByText("child-turn")).not.toBeVisible();
  fireEvent.click(within(details.getByText("样本的来源已核对").closest("article")!).getByText("查看技术标识"));
  expect(details.getByText("child-turn")).toBeVisible();
  expect(details.getAllByText("report / pinned-v1")).toHaveLength(2);
  fireEvent.change(await details.findByLabelText("协作成员"), { target: { value: "worker" } });
  fireEvent.change(details.getByLabelText("委派问题"), { target: { value: "核查工作日样本" } });
  fireEvent.click(details.getByRole("button", { name: "委派工作" }));
  expect(await screen.findByText("委派已登记。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations?thread_id=execution", {
    method: "POST", body: expect.objectContaining({ delegate_member_id: "worker", question: "核查工作日样本" }),
  });
  fireEvent.change(details.getByLabelText("回交说明"), { target: { value: "请确认下一阶段的范围" } });
  fireEvent.click(details.getByRole("button", { name: "回交协调员" }));
  expect(await screen.findByText("工作已回交。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/handbacks?thread_id=execution", {
    method: "POST", body: expect.objectContaining({ report: "请确认下一阶段的范围" }),
  });
});

it("仅向能读取所附固定版本并回交的成员提供带成果委派", async () => {
  const handbackOnly = { ...members[1], tools: ["handback_work"] } satisfies Member;
  const explicit = { ...member("reader", "指定读取和回交的成员"), tools: ["handback_work", "read_artifact"] } satisfies Member;
  const readOnly = { ...member("read-only", "只可读取的成员"), tools: ["read_artifact"] } satisfies Member;
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "receipt" };
    if (endpoint === tasks) return { items: [task] };
    if (endpoint === path) return task;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === executionPolicyPath) return preparationPolicy;
    if (endpoint === artifactPath) return { items: [listedArtifact, { ...otherArtifact, channel_id: "other-channel" }], next_cursor: "older" };
    if (endpoint === artifactPath + "?before=older") return { items: [otherArtifact] };
    if (endpoint === artifactPath + "/report/versions") return { items: [listedVersion] };
    if (endpoint === artifactPath + "/other-report/versions") return { items: [otherVersion] };
    return { items: [] };
  });
  const panel = (channelMembers: Member[]) => <OperationsPanel section="tasks" scope={scope} revision={0}
    members={channelMembers} request={request as ApiRequest} />;
  const { rerender } = render(panel([members[0], handbackOnly, members[2], explicit, readOnly]));
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const delegation = within(await taskDetails.findByRole("region", { name: "任务委派" }));
  const selector = await delegation.findByLabelText("协作成员");
  const targetOptions = within(selector);
  const submit = delegation.getByRole("button", { name: "委派工作" });
  const question = delegation.getByLabelText("委派问题");
  expect(targetOptions.getByRole("option", { name: handbackOnly.name })).toBeInTheDocument();
  expect(targetOptions.queryByRole("option", { name: readOnly.name })).not.toBeInTheDocument();
  fireEvent.change(selector, { target: { value: handbackOnly.id } });
  fireEvent.change(question, { target: { value: "请核查描述" } });
  fireEvent.click(submit);
  expect(await screen.findByText("委派已登记。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations?thread_id=execution", {
    method: "POST", body: { delegate_member_id: handbackOnly.id, question: "请核查描述", artifacts: undefined },
  });

  fireEvent.click(delegation.getByText("附上委派成果版本"));
  const artifactID = await delegation.findByLabelText("成果");
  expect(within(artifactID).getByRole("option", { name: "样本报告" })).toBeInTheDocument();
  expect(within(artifactID).queryByRole("option", { name: "交接摘要" })).not.toBeInTheDocument();
  fireEvent.change(artifactID, { target: { value: artifact.artifact_id } });
  expect.soft(submit).toBeDisabled();
  const versionID = await delegation.findByLabelText("固定版本");
  expect(within(versionID).getByRole("option", { name: /^当前版本 · / })).toBeInTheDocument();
  expect(within(versionID).queryByRole("option", { name: artifact.version_id })).not.toBeInTheDocument();
  fireEvent.change(versionID, { target: { value: artifact.version_id } });
  expect(targetOptions.queryByRole("option", { name: handbackOnly.name })).not.toBeInTheDocument();
  expect(targetOptions.getByRole("option", { name: explicit.name })).toBeInTheDocument();
  expect(targetOptions.getByRole("option", { name: members[2].name })).toBeInTheDocument();
  expect(selector).toHaveValue("");
  expect(submit).toBeDisabled();
  fireEvent.change(selector, { target: { value: explicit.id } });
  fireEvent.change(question, { target: { value: "请核查固定版本" } });
  fireEvent.click(submit);
  expect(await screen.findByText("委派已登记。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations?thread_id=execution", {
    method: "POST", body: { delegate_member_id: explicit.id, question: "请核查固定版本", artifacts: [artifact] },
  });

  rerender(panel([members[0], handbackOnly, readOnly]));
  expect(targetOptions.queryByRole("option", { name: handbackOnly.name })).not.toBeInTheDocument();
  expect(submit).toBeDisabled();
  fireEvent.click(delegation.getByRole("button", { name: "下一页" }));
  await within(artifactID).findByRole("option", { name: "交接摘要" });
  expect(artifactID).toHaveValue(artifact.artifact_id);
  fireEvent.change(artifactID, { target: { value: otherArtifact.id } });
  expect(submit).toBeDisabled();
  const replacement = await delegation.findByLabelText("固定版本");
  expect(replacement).toHaveValue("");
  expect(within(replacement).queryByRole("option", { name: artifact.version_id })).not.toBeInTheDocument();
  fireEvent.change(artifactID, { target: { value: "" } });
  expect(delegation.queryByLabelText("固定版本")).not.toBeInTheDocument();
  expect(targetOptions.getByRole("option", { name: handbackOnly.name })).toBeInTheDocument();
  expect(submit).toBeEnabled();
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
  fireEvent.click(await within(await screen.findByRole("region", { name: "任务详情" })).findByText("任务内协作"));
  const delegation = within(await screen.findByRole("region", { name: "任务委派" }));
  const handback = within(screen.getByRole("region", { name: "报告与回交" }));
  await delegation.findByText("没有委派记录。");
  expect([
    delegation.queryByRole("button", { name: "委派工作" }),
    handback.queryByRole("button", { name: "回交协调员" }),
  ]).toEqual([null, null]);
  expect(await screen.findByText("等待负责人开始执行。")).toBeVisible();

  attempt = { ...ownerAttempt, state: "running", turn_id: ownerTurn.id };
  rerender(panel(1));
  await waitFor(() => expect(request).toHaveBeenCalledWith(executionPolicyPath, expect.anything()));
  expect(delegation.queryByRole("button", { name: "委派工作" })).not.toBeInTheDocument();
  expect(handback.queryByRole("button", { name: "回交协调员" })).not.toBeInTheDocument();
  await act(async () => resolvePolicy({ ...preparationPolicy, coordinator_member_id: members[2].id }));
  expect(await delegation.findByRole("button", { name: "委派工作" })).toBeEnabled();
  expect(await handback.findByRole("button", { name: "回交协调员" })).toBeEnabled();
  expect(screen.queryByText("等待负责人开始执行。")).not.toBeInTheDocument();
});

it.each<{ label: string; coordinator?: Member; coordinatorID?: string }>([
  { label: "执行话题未配置协调员" },
  { label: "协调员就是负责人", coordinatorID: members[0].id },
  { label: "协调员不在频道", coordinatorID: members[2].id },
  { label: "协调员已退出", coordinator: { ...members[2], status: "left" } },
  { label: "协调员仅属于起源话题", coordinator: { ...members[2], thread_id: "origin" } },
  { label: "协调员仅属于任务", coordinator: { ...members[2], task_id: task.id } },
])("$label 时隐藏回交表单并允许委派", async ({ coordinator, coordinatorID = coordinator?.id }) => {
  const linkedTask = { ...task, thread_id: "origin" };
  let resolvePolicy!: (policy: CollaborationPolicy) => void;
  const policy = new Promise<CollaborationPolicy>(resolve => { resolvePolicy = resolve; });
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint === tasks) return { items: [linkedTask] };
    if (endpoint === path) return linkedTask;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === policyPath || endpoint === policyPath + "?thread_id=origin") return { coordinator_member_id: members[1].id };
    if (endpoint === executionPolicyPath) return policy;
    return { items: [] };
  });
  const channelMembers = coordinator ? [members[0], members[1], coordinator] : members.slice(0, 2);
  render(<OperationsPanel section="tasks" scope={{ ...scope, thread_id: "origin" }} revision={0}
    members={channelMembers} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  fireEvent.click(await within(await screen.findByRole("region", { name: "任务详情" })).findByText("任务内协作"));
  await waitFor(() => expect(request).toHaveBeenCalledWith(executionPolicyPath, expect.anything()));
  await act(async () => resolvePolicy({ ...preparationPolicy, coordinator_member_id: coordinatorID }));
  expect(await screen.findByRole("button", { name: "委派工作" })).toBeEnabled();
  const handback = within(screen.getByRole("region", { name: "报告与回交" }));
  expect(handback.queryByRole("button", { name: "回交协调员" })).not.toBeInTheDocument();
  expect(handback.queryByLabelText("回交说明")).not.toBeInTheDocument();
});

it.each([
  { label: "未启用", settings: { enabled: false } },
  { label: "禁止准备工作", settings: { allow_preparation: false } },
  { label: "讨论预算为零", settings: { discussion_budget: 0 } },
])("关联任务的执行策略$label时隐藏委派并允许回交", async ({ settings }) => {
  const linkedTask = { ...task, thread_id: "origin" };
  const coordinator = { ...members[2], thread_id: ownerTurn.thread_id };
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint === tasks) return { items: [linkedTask] };
    if (endpoint === path) return linkedTask;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === policyPath || endpoint === policyPath + "?thread_id=origin") return preparationPolicy;
    if (endpoint === executionPolicyPath) return { ...preparationPolicy, ...settings, coordinator_member_id: coordinator.id };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={{ ...scope, thread_id: "origin" }} revision={0}
    members={[members[0], members[1], coordinator]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  expect(await taskDetails.findByRole("button", { name: "回交协调员" })).toBeEnabled();
  const delegation = within(taskDetails.getByRole("region", { name: "任务委派" }));
  expect(delegation.queryByRole("button", { name: "委派工作" })).not.toBeInTheDocument();
  expect(delegation.queryByLabelText("委派问题")).not.toBeInTheDocument();
});

it("按负责人当前执行话题提供委派和回交", async () => {
  const linkedTask = { ...task, thread_id: "origin", revision: 2, current_submission_id: "earlier-submission" };
  const originMember = { ...member("origin-only", "仅起源话题成员"), thread_id: "origin" };
  const executionMember = { ...member("execution-only", "执行话题的 ACP 成员"), thread_id: "execution", provider_id: "acp" };
  const unavailable: Member[] = [
    { ...member("text-only", "非交互成员"), provider_id: "non-interactive", tools: ["handback_work"] },
    { ...member("acp-without-route", "无工具路由的 ACP 成员"), provider_id: "acp-without-route" },
    { ...member("unconfigured", "运行器未配置的成员"), provider_id: "unconfigured" },
  ];
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "receipt" };
    if (endpoint === tasks) return { items: [linkedTask] };
    if (endpoint === path) return linkedTask;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/submissions") return { items: [{
      ...provenance, id: "earlier-submission", attempt_id: "earlier-attempt", submitted_by: "owner", summary: "起源话题中的旧提交",
    }] };
    if (endpoint === path + "/attempts?limit=100") return { items: [
      { ...ownerAttempt, id: "earlier-attempt", turn_id: "earlier-turn" },
      { ...ownerAttempt, task_revision: linkedTask.revision, turn_id: ownerTurn.id },
    ] };
    if (endpoint === "/api/v1/me/agent-runs/earlier-turn") return { thread_id: "origin" };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === policyPath || endpoint === policyPath + "?thread_id=origin") return { ...preparationPolicy, allow_preparation: false };
    if (endpoint === executionPolicyPath) return { ...preparationPolicy, thread_id: "execution", coordinator_member_id: executionMember.id };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={{ ...scope, thread_id: "origin" }} revision={0} members={[...members, originMember, executionMember, ...unavailable]}
    request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const delegation = within(await taskDetails.findByRole("region", { name: "任务委派" }));
  const selector = await delegation.findByLabelText("协作成员");
  const options = within(selector);
  const executionOption = await options.findByRole<HTMLOptionElement>("option", { name: executionMember.name });
  expect(options.getAllByRole("option").map(option => option.textContent)).toEqual([
    "选择本任务的协作成员", "周协作者", "吴协调员", executionMember.name,
  ]);
  fireEvent.change(selector, { target: { value: executionOption.value } });
  fireEvent.change(delegation.getByLabelText("委派问题"), { target: { value: "核查华北样本" } });
  fireEvent.click(delegation.getByRole("button", { name: "委派工作" }));
  expect(await screen.findByText("委派已登记。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations?thread_id=execution", {
    method: "POST", body: expect.objectContaining({ delegate_member_id: executionMember.id, question: "核查华北样本" }),
  });
  const handback = within(taskDetails.getByRole("region", { name: "报告与回交" }));
  fireEvent.change(await handback.findByLabelText("回交说明"), { target: { value: "请确认执行话题的范围" } });
  fireEvent.click(handback.getByRole("button", { name: "回交协调员" }));
  expect(await screen.findByText("工作已回交。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/handbacks?thread_id=execution", {
    method: "POST", body: expect.objectContaining({ report: "请确认执行话题的范围" }),
  });
});

it("回交表单阻止半填成果版本并拒绝已切换执行话题的陈旧提交", async () => {
  const linkedTask = { ...task, thread_id: "origin" };
  let rejectStaleThread = false;
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") {
      if (rejectStaleThread) {
        throw { status: 404, problem: { code: "not_found", message: "执行话题已变化" } };
      }
      return { id: "receipt" };
    }
    if (endpoint === tasks) return { items: [linkedTask] };
    if (endpoint === path) return linkedTask;
    if (endpoint === "/api/v1/providers") return providers;
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === executionPolicyPath) return { ...preparationPolicy, coordinator_member_id: members[2].id };
    if (endpoint === artifactPath) return { items: [listedArtifact] };
    if (endpoint === artifactPath + "/report/versions") return { items: [listedVersion] };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={{ ...scope, thread_id: "origin" }} revision={0}
    members={members} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const handback = within(await taskDetails.findByRole("region", { name: "报告与回交" }));
  const reportInput = await handback.findByLabelText("回交说明");
  const submit = handback.getByRole("button", { name: "回交协调员" });
  const form = submit.closest("form")!;

  fireEvent.change(reportInput, { target: { value: "交回工作" } });
  fireEvent.click(handback.getByText("附上回交成果版本"));
  const artifactID = await handback.findByLabelText("成果");

  fireEvent.change(artifactID, { target: { value: artifact.artifact_id } });
  expect(submit).toBeDisabled();
  fireEvent.submit(form);
  expect(request).not.toHaveBeenCalledWith(expect.stringContaining("/handbacks"), expect.anything());

  const versionID = await handback.findByLabelText("固定版本");
  expect(versionID).toBeRequired();
  expect(versionID).toHaveValue("");
  fireEvent.change(versionID, { target: { value: artifact.version_id } });
  expect(submit).toBeEnabled();
  fireEvent.click(submit);
  expect(await screen.findByText("工作已回交。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/handbacks?thread_id=execution", {
    method: "POST", body: { report: "交回工作", artifacts: [artifact] },
  });

  fireEvent.change(artifactID, { target: { value: "" } });
  expect(handback.queryByLabelText("固定版本")).not.toBeInTheDocument();
  rejectStaleThread = true;
  fireEvent.click(submit);
  expect(await screen.findByRole("alert")).toHaveTextContent("执行话题已变化");
  expect(request).toHaveBeenLastCalledWith(path + "/handbacks?thread_id=execution", {
    method: "POST", body: { report: "交回工作", artifacts: undefined },
  });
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
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  expect(await taskDetails.findByText(/待对账或取消中/)).toBeVisible();
  expect(taskDetails.queryByRole("button", { name: "委派工作" })).not.toBeInTheDocument();
  expect(taskDetails.queryByRole("button", { name: "回交协调员" })).not.toBeInTheDocument();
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
    if (options?.method === "POST") return { id: "receipt" };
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
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const unavailable = /负责人当前执行已结束.*发起委派/;
  expect(await taskDetails.findByText(unavailable)).toBeVisible();
  expect(taskDetails.queryByRole("button", { name: "委派工作" })).not.toBeInTheDocument();
  expect(taskDetails.queryByText("等待负责人开始执行。")).not.toBeInTheDocument();
  expect(await taskDetails.findByText("核查周末样本")).toBeVisible();
  expect(await taskDetails.findByText("样本的来源已核对")).toBeVisible();
  if (turnState) expect(await taskDetails.findByRole("button", { name: "回交协调员" })).toBeEnabled();

  current = { ...task, active_attempt_id: next.id };
  rerender(panel(1));
  fireEvent.change(await taskDetails.findByLabelText("协作成员"), { target: { value: "worker" } });
  expect(taskDetails.queryByText(unavailable)).not.toBeInTheDocument();
  fireEvent.change(taskDetails.getByLabelText("委派问题"), { target: { value: "核查新样本" } });
  fireEvent.click(taskDetails.getByRole("button", { name: "委派工作" }));
  expect(await screen.findByText("委派已登记。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations?thread_id=execution", {
    method: "POST", body: expect.objectContaining({ delegate_member_id: "worker", question: "核查新样本" }),
  });
});

it.each(["user", "owner"])("提交者为 %s 时只提供独立且支持验证工具的提交话题成员", async submittedBy => {
  const submitted = { ...task, thread_id: "origin", status: "submitted", current_submission_id: "submission", verification_required: true };
  const originMember = { ...member("origin-only", "起源话题成员"), lifecycle: "temporary", thread_id: "origin", provider_id: "native" } as const;
  const executionMember = { ...member("execution-only", "提交话题成员"), lifecycle: "temporary", thread_id: "execution", provider_id: "native" } as const;
  const contributor = { ...members[1], provider_id: "native" };
  const nonInteractive = { ...member("no-tools", "仅可非交互执行的成员"), provider_id: "non-interactive" };
  const acpWithoutRoute = { ...member("member-tools", "只有普通成员工具的成员"), provider_id: "acp" };
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "request" };
    if (endpoint === tasks) return { items: [submitted] };
    if (endpoint === path) return submitted;
    if (endpoint === path + "/submissions") return { items: [{
      ...provenance, id: "submission", attempt_id: ownerAttempt.id, submitted_by: submittedBy, summary: "提交的样本证据", artifacts: [artifact],
    }] };
    if (endpoint === path + "/attempts?limit=100") return { items: [{ ...ownerAttempt, turn_id: ownerTurn.id }] };
    if (endpoint === "/api/v1/me/agent-runs/" + ownerTurn.id) return ownerTurn;
    if (endpoint === executionPolicyPath) return { ...preparationPolicy, allow_preparation: false };
    if (endpoint === path + "/verification-candidates?submission_id=submission") return { items: [executionMember] };
    if (endpoint === "/api/v1/providers") return [
      { id: "native", transport: "rpc", verifier_tools: true, capabilities: { mcp: false } },
      { id: "non-interactive", transport: "non-interactive", verifier_tools: false, capabilities: { mcp: false } },
      { id: "acp", transport: "acp", verifier_tools: false, capabilities: { mcp: true } },
    ];
    if (endpoint === path + "/verifications") return { items: [{
      ...provenance, id: "check", request_id: "request", submission_id: "submission", verifier_id: executionMember.id, kind: "独立验证",
      outcome: "passed", evidence: "固定版本已对照验收条件", turn_id: "verifier-turn", attempt_id: "verifier-attempt", artifacts: [artifact],
    }] };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0}
    members={[members[0], contributor, members[2], originMember, executionMember, nonInteractive, acpWithoutRoute]}
    request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 已提交" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(taskDetails.getByText("提交、验证与验收"));
  expect(await taskDetails.findByText("提交的样本证据")).toBeVisible();
  expect(taskDetails.queryByText(/请拒收后由负责成员重新提交/)).not.toBeInTheDocument();
  if (submittedBy === "user") {
    expect(taskDetails.queryByRole("button", { name: "记录独立验证" })).not.toBeInTheDocument();
  }
  const summary = taskDetails.getByText("任务内协作");
  fireEvent.click(summary);
  const details = within(summary.closest("details")!);
  expect(await details.findByText("固定版本已对照验收条件")).toBeVisible();
  expect(details.getByText("verifier-turn")).not.toBeVisible();
  fireEvent.click(within(details.getByText("固定版本已对照验收条件").closest("article")!).getByText("查看技术标识"));
  expect(details.getByText("verifier-turn")).toBeVisible();
  expect(details.getByText("verifier-attempt")).toBeVisible();
  expect(details.getByText("report / pinned-v1")).toBeVisible();
  const verifier = await details.findByLabelText("独立验证成员");
  const executionOption = await within(verifier).findByRole<HTMLOptionElement>("option", { name: "提交话题成员" });
  expect(within(verifier).queryByRole("option", { name: "陈负责人" })).not.toBeInTheDocument();
  expect(within(verifier).queryByRole("option", { name: contributor.name })).not.toBeInTheDocument();
  expect(within(verifier).queryByRole("option", { name: "起源话题成员" })).not.toBeInTheDocument();
  expect(within(verifier).queryByRole("option", { name: nonInteractive.name })).not.toBeInTheDocument();
  expect(within(verifier).queryByRole("option", { name: acpWithoutRoute.name })).not.toBeInTheDocument();
  expect(taskDetails.getAllByRole("button", { name: "安排独立验证" })).toHaveLength(1);
  fireEvent.change(verifier, { target: { value: executionOption.value } });
  fireEvent.click(details.getByRole("button", { name: "安排独立验证" }));
  expect(await screen.findByText("独立验证已排队。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/verification-requests", {
    method: "POST", body: { verifier_member_id: executionMember.id, submission_id: "submission" },
  });
});

it("刷新任务详情后区分已安排、执行失败但尚无结论和已登记结论", async () => {
  const submitted = { ...task, status: "submitted", current_submission_id: "submission", verification_required: true };
  const pending = {
    ...provenance, id: "request", request_id: "request", submission_id: "submission", verifier_id: members[1].id,
    kind: "成员独立验证", outcome: "pending",
  };
  const failed = { ...pending, execution_state: "failed", turn_id: "failed-turn", attempt_id: "failed-attempt" };
  const rescheduled = { ...pending, id: "retry", request_id: "retry", execution_state: "succeeded", verdict_id: "verdict" };
  const verdict = { ...pending, id: "verdict", request_id: "retry", outcome: "failed", evidence: "固定版本缺少工作日样本" };
  let records: object[] = [pending];
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint === tasks) return { items: [submitted] };
    if (endpoint === path) return submitted;
    if (endpoint === path + "/verifications") return { items: records };
    if (endpoint === path + "/verification-candidates?submission_id=submission") return { items: [members[1]] };
    if (endpoint === path + "/submissions") return { items: [{ ...provenance, id: "submission", submitted_by: "user", summary: "固定提交" }] };
    return { items: [] };
  });
  const panel = (revision: number) => <OperationsPanel section="tasks" scope={scope} revision={revision} members={members} request={request as ApiRequest} />;
  const openDetails = async () => {
    fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 已提交" }));
    const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
    const review = taskDetails.getByText("提交、验证与验收");
    fireEvent.click(review);
    fireEvent.click(await taskDetails.findByText("任务内协作"));
    return { collaboration: within(await taskDetails.findByRole("region", { name: "成员独立验证" })), review: within(review.closest("details")!) };
  };
  const { rerender, unmount } = render(panel(0));
  const { collaboration, review } = await openDetails();
  expect(await collaboration.findByText("已安排")).toBeVisible();
  expect(collaboration.queryByText("验证执行失败，尚无验证结论")).not.toBeInTheDocument();

  records = [failed];
  rerender(panel(1));
  expect(await collaboration.findByText("验证执行失败，尚无验证结论")).toBeVisible();
  expect(await review.findByText("验证执行失败，尚无验证结论")).toBeVisible();
  expect(collaboration.getByText("failed-turn")).not.toBeVisible();
  fireEvent.click(within(collaboration.getByText("验证执行失败，尚无验证结论").closest("article")!).getByText("查看技术标识"));
  expect(collaboration.getByText("failed-turn")).toBeVisible();
  expect(collaboration.getByText("failed-attempt")).toBeVisible();
  expect(collaboration.queryByText("已安排")).not.toBeInTheDocument();
  expect(collaboration.queryByText("验证失败")).not.toBeInTheDocument();
  expect(await collaboration.findByRole("button", { name: "安排独立验证" })).toBeEnabled();

  const notStarted = { ...pending, id: "not-started", request_id: "not-started", execution_state: "not_started" };
  records = [notStarted, failed];
  rerender(panel(2));
  expect(await collaboration.findByText("验证未启动，尚无验证结论")).toBeVisible();
  expect(await review.findByText("验证未启动，尚无验证结论")).toBeVisible();

  records = [verdict, rescheduled, failed];
  unmount();
  render(panel(0));
  const refreshed = (await openDetails()).collaboration;
  expect(await refreshed.findByText("验证执行失败，尚无验证结论")).toBeVisible();
  expect(refreshed.getByText("已收到验证结论")).toBeVisible();
  expect(refreshed.getByText("验证失败")).toBeVisible();
  expect(refreshed.getByText("固定版本缺少工作日样本")).toBeVisible();
});

it("候选核验未完成时可以安排指定成员、重试并翻页", async () => {
  const submitted = { ...task, status: "submitted", current_submission_id: "submission" };
  const candidatePath = path + "/verification-candidates?submission_id=submission";
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (endpoint === path + "/verification-requests" && options?.method === "POST") return { id: "request" };
    if (endpoint === tasks) return { items: [submitted] };
    if (endpoint === path) return submitted;
    if (endpoint.startsWith(candidatePath)) {
      return endpoint.includes("before=later")
        ? { items: [members[1]], next_cursor: "" }
        : { items: [], pending_items: [members[2]], checks_incomplete: true, next_cursor: "later" };
    }
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={members} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 已提交" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const verification = within(await taskDetails.findByRole("region", { name: "成员独立验证" }));
  expect(await verification.findByText("本页部分成员尚未完成核验。")).toBeVisible();
  expect(verification.queryByText(/没有可用的独立验证成员/)).not.toBeInTheDocument();
  const pendingPicker = await verification.findByLabelText("独立验证成员");
  expect(within(pendingPicker).getByRole("option", { name: members[2].name + "（安排时核验）" })).toBeInTheDocument();
  expect(within(pendingPicker).queryByRole("option", { name: members[2].name })).not.toBeInTheDocument();
  const candidateReads = () => request.mock.calls.filter(([endpoint]) => endpoint === candidatePath).length;
  const callsBeforeSchedule = candidateReads();
  fireEvent.change(pendingPicker, { target: { value: members[2].id } });
  fireEvent.click(verification.getByRole("button", { name: "安排独立验证" }));
  expect(await screen.findByText("独立验证已排队。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/verification-requests", {
    method: "POST", body: { verifier_member_id: members[2].id, submission_id: "submission" },
  });
  await waitFor(() => expect(candidateReads()).toBe(callsBeforeSchedule + 1));
  fireEvent.click(verification.getByRole("button", { name: "重试核验" }));
  await waitFor(() => expect(candidateReads()).toBe(callsBeforeSchedule + 2));
  fireEvent.click(verification.getByRole("button", { name: "下一页" }));
  const selector = await verification.findByLabelText("独立验证成员");
  expect(within(selector).getByRole("option", { name: members[1].name })).toBeInTheDocument();
  expect(verification.queryByRole("button", { name: "重试核验" })).not.toBeInTheDocument();
});

it("换到同一任务的新提交时仍能翻到验证候选的下一页", async () => {
  let submissionID = "first";
  const firstPage = member("first-page", "首页候选");
  const secondPage = member("second-page", "次页候选");
  const candidatePath = path + "/verification-candidates?submission_id=";
  const request = vi.fn(async (endpoint: string) => {
    const submitted = { ...task, status: "submitted", current_submission_id: submissionID };
    if (endpoint === tasks) return { items: [submitted] };
    if (endpoint === path) return submitted;
    if (endpoint.startsWith(candidatePath)) {
      return endpoint.includes("before=next-member")
        ? { items: [secondPage] }
        : { items: [firstPage], next_cursor: "next-member" };
    }
    return { items: [] };
  });
  const panel = (revision: number) => <OperationsPanel section="tasks" scope={scope} revision={revision}
    members={members} request={request as ApiRequest} />;
  const { rerender } = render(panel(0));
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 已提交" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(await taskDetails.findByText("任务内协作"));
  const verification = within(await taskDetails.findByRole("region", { name: "成员独立验证" }));
  fireEvent.click(await verification.findByRole("button", { name: "下一页" }));
  expect(await verification.findByRole("option", { name: secondPage.name })).toBeInTheDocument();
  expect(request).toHaveBeenCalledWith(candidatePath + "first&before=next-member", expect.anything());

  submissionID = "replacement";
  rerender(panel(1));
  expect(await verification.findByRole("option", { name: firstPage.name })).toBeInTheDocument();
  expect(verification.queryByRole("button", { name: "回到第一页" })).not.toBeInTheDocument();
  fireEvent.click(verification.getByRole("button", { name: "下一页" }));
  expect(await verification.findByRole("option", { name: secondPage.name })).toBeInTheDocument();
  expect(request).toHaveBeenCalledWith(candidatePath + "replacement&before=next-member", expect.anything());
});
