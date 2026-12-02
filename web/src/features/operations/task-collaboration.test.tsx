import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { Member } from "../../api/types";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

const scope = { project_id: "project", channel_id: "channel" };
const tasks = "/api/v1/projects/project/channels/channel/tasks";
const path = tasks + "/task";
const created_at = "2026-12-03T00:00:00Z";
const member = (id: string, name: string): Member => ({
  ...scope, id, name, role: "协作", lifecycle: "permanent", join_kind: "manual", status: "active", created_at,
});
const members = [member("owner", "陈负责人"), member("worker", "周协作者"), member("coordinator", "吴协调员")];
const artifact = { artifact_id: "report", version_id: "pinned-v1" };
const task = {
  id: "task", title: "核查样本", status: "open", revision: 1, assignee_member_id: "owner", active_attempt_id: "owner-attempt",
  mandate: { id: "mandate", status: "active", authority_generation: 1 }, assignment: { id: "assignment", member_id: "owner" },
};
const provenance = { ...scope, task_id: task.id, task_revision: 1, assignment_id: "assignment", mandate_id: "mandate", authority_generation: 1, created_at };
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
  expect(details.getByText("child-turn")).toBeVisible();
  expect(details.getAllByText("report / pinned-v1")).toHaveLength(2);
  fireEvent.change(details.getByLabelText("协作成员"), { target: { value: "worker" } });
  fireEvent.change(details.getByLabelText("委派问题"), { target: { value: "核查工作日样本" } });
  fireEvent.click(details.getByRole("button", { name: "委派工作" }));
  expect(await screen.findByText("委派已登记。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations", {
    method: "POST", body: expect.objectContaining({ delegate_member_id: "worker", question: "核查工作日样本" }),
  });
  fireEvent.change(details.getByLabelText("回交说明"), { target: { value: "请确认下一阶段的范围" } });
  fireEvent.click(details.getByRole("button", { name: "回交协调员" }));
  expect(await screen.findByText("工作已回交。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/handbacks", {
    method: "POST", body: expect.objectContaining({ report: "请确认下一阶段的范围" }),
  });
});

it("从负责人当前执行的话题选择委派成员", async () => {
  const linkedTask = { ...task, thread_id: "origin", revision: 2, current_submission_id: "earlier-submission" };
  const originMember = { ...member("origin-only", "仅起源话题成员"), thread_id: "origin" };
  const executionMember = { ...member("execution-only", "仅执行话题成员"), thread_id: "execution" };
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "receipt" };
    if (endpoint === tasks) return { items: [linkedTask] };
    if (endpoint === path) return linkedTask;
    if (endpoint === path + "/submissions") return { items: [{
      ...provenance, id: "earlier-submission", attempt_id: "earlier-attempt", submitted_by: "owner", summary: "起源话题中的旧提交",
    }] };
    if (endpoint === path + "/attempts?limit=100") return { items: [
      { id: "earlier-attempt", turn_id: "earlier-turn" }, { id: "owner-attempt", turn_id: "owner-turn" },
    ] };
    if (endpoint === "/api/v1/me/agent-runs/earlier-turn") return { thread_id: "origin" };
    if (endpoint === "/api/v1/me/agent-runs/owner-turn") return { thread_id: "execution" };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[...members, originMember, executionMember]}
    request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 进行中" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(taskDetails.getByText("任务内协作"));
  const delegation = within(await taskDetails.findByRole("region", { name: "任务委派" }));
  const selector = await delegation.findByLabelText("协作成员");
  const options = within(selector);
  const executionOption = await options.findByRole<HTMLOptionElement>("option", { name: executionMember.name });
  expect(options.getByRole("option", { name: "周协作者" })).toBeInTheDocument();
  expect(options.queryByRole("option", { name: originMember.name })).not.toBeInTheDocument();
  fireEvent.change(selector, { target: { value: executionOption.value } });
  fireEvent.change(delegation.getByLabelText("委派问题"), { target: { value: "核查华北样本" } });
  fireEvent.click(delegation.getByRole("button", { name: "委派工作" }));
  expect(await screen.findByText("委派已登记。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path + "/delegations", {
    method: "POST", body: expect.objectContaining({ delegate_member_id: executionMember.id, question: "核查华北样本" }),
  });
});

it("本地用户提交后只可安排有验证工具路由的提交话题成员", async () => {
  const submitted = { ...task, thread_id: "origin", status: "submitted", current_submission_id: "submission", verification_required: true };
  const originMember = { ...member("origin-only", "起源话题成员"), lifecycle: "temporary", thread_id: "origin", provider_id: "native" } as const;
  const executionMember = { ...member("execution-only", "提交话题成员"), lifecycle: "temporary", thread_id: "execution", provider_id: "native" } as const;
  const nonInteractive = { ...member("no-tools", "仅可非交互执行的成员"), provider_id: "non-interactive" };
  const acpWithoutRoute = { ...member("member-tools", "只有普通成员工具的成员"), provider_id: "acp" };
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return { id: "request" };
    if (endpoint === tasks) return { items: [submitted] };
    if (endpoint === path) return submitted;
    if (endpoint === path + "/submissions") return { items: [{
      ...provenance, id: "submission", attempt_id: "owner-attempt", submitted_by: "user", summary: "本地用户提交的证据",
    }] };
    if (endpoint === path + "/attempts?limit=100") return { items: [{ id: "owner-attempt", turn_id: "owner-turn" }] };
    if (endpoint === "/api/v1/me/agent-runs/owner-turn") return { thread_id: "execution" };
    if (endpoint === "/api/v1/providers") return [
      { id: "native", transport: "rpc", verifier_tools: true, capabilities: { mcp: false } },
      { id: "non-interactive", transport: "non-interactive", verifier_tools: false, capabilities: { mcp: false } },
      { id: "acp", transport: "acp", verifier_tools: false, capabilities: { mcp: true } },
    ];
    if (endpoint === path + "/verifications") return { items: [{
      ...provenance, id: "check", request_id: "request", submission_id: "submission", verifier_id: "worker", kind: "独立验证",
      outcome: "passed", evidence: "固定版本已对照验收条件", turn_id: "verifier-turn", attempt_id: "verifier-attempt", artifacts: [artifact],
    }] };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0}
    members={[...members, originMember, executionMember, nonInteractive, acpWithoutRoute]}
    request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核查样本 · 已提交" }));
  const taskDetails = within(await screen.findByRole("region", { name: "任务详情" }));
  fireEvent.click(taskDetails.getByText("提交、验证与验收"));
  expect(await taskDetails.findByText("本地用户提交的证据")).toBeVisible();
  expect(taskDetails.queryByText(/请拒收后由负责成员重新提交/)).not.toBeInTheDocument();
  expect(taskDetails.queryByRole("button", { name: "记录独立验证" })).not.toBeInTheDocument();
  const summary = taskDetails.getByText("任务内协作");
  fireEvent.click(summary);
  const details = within(summary.closest("details")!);
  expect(await details.findByText("固定版本已对照验收条件")).toBeVisible();
  expect(details.getByText("verifier-turn")).toBeVisible();
  expect(details.getByText("verifier-attempt")).toBeVisible();
  expect(details.getByText("report / pinned-v1")).toBeVisible();
  const verifier = await details.findByLabelText("独立验证成员");
  const executionOption = await within(verifier).findByRole<HTMLOptionElement>("option", { name: "提交话题成员" });
  expect(within(verifier).queryByRole("option", { name: "陈负责人" })).not.toBeInTheDocument();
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
