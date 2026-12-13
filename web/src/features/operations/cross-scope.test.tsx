import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { Member } from "../../api/types";
import type { ApiRequest } from "./shared";

const scope = { project_id: "delivery", channel_id: "main" };
const projects = "/api/v1/projects";
const delivery = projects + "/delivery";
const research = projects + "/research";
const main = delivery + "/channels/main";
const deliveryProject = { id: "delivery", name: "交付项目" };
const researchProject = { id: "research", name: "调研项目" };

async function pick(view: ReturnType<typeof within>, label: string, name: string | RegExp) {
  const select = await view.findByLabelText(label);
  const option = await within(select).findByRole<HTMLOptionElement>("option", { name });
  fireEvent.change(select, { target: { value: option.value } });
}

it("把所选历史成果版本授权给目标频道的活跃成员", async () => {
  const path = main + "/artifacts";
  const versions = path + "/report/versions";
  const target = research + "/channels/intake";
  const other = research + "/channels/review";
  const opened = { id: "intake", project_id: "research", name: "接收频道" };
  const worker = { id: "worker", name: "活跃成员", status: "active" };
  const historical = { id: "v1", created_at: "2026-12-01", applied: true };
  const current = { id: "v2", created_at: "2026-12-02", applied: true };
  const responses: Record<string, unknown> = {
    [path]: { items: [{ ...scope, id: "report", name: "成果报告", current_version_id: current.id }] },
    [versions]: { items: [current, historical] },
    [versions + "/v1/content"]: { version: historical, encoding: "utf-8", content: "历史版本正文" },
    [versions + "/v2/content"]: { version: current, encoding: "utf-8", content: "当前版本正文" },
    [projects]: { items: [deliveryProject, researchProject] },
    [delivery + "/channels"]: { items: [] },
    [research + "/channels"]: { items: [opened, { id: "review", project_id: "research", name: "复审频道" }] },
    [target + "/members"]: { items: [worker, { id: "left", name: "离开成员", status: "left" }] },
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
  expect(request.mock.calls.some(([endpoint]) => [projects, main + "/artifact-read-grants"].includes(endpoint))).toBe(false);
  fireEvent.click(screen.getByText("授权读取此版本"));
  const form = within(screen.getByRole("region", { name: "成果详情" }));
  fireEvent.click(await form.findByRole("checkbox", { name: "分享给其他频道" }));
  await pick(form, "目标项目", researchProject.name);
  await pick(form, "目标频道", opened.name);
  await pick(form, "接收成员", worker.name);
  expect(form.queryByRole("option", { name: "离开成员" })).toBeNull();
  const submit = form.getByRole("button", { name: "确认只读分享" });
  expect(submit).toBeEnabled();
  await pick(form, "目标频道", "复审频道");
  expect(form.getByLabelText("接收成员")).toHaveValue("");
  expect(form.queryByRole("option", { name: worker.name })).toBeNull();
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  await pick(form, "目标项目", deliveryProject.name);
  expect(form.queryByRole("option", { name: "复审频道" })).toBeNull();
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  await pick(form, "目标项目", researchProject.name);
  await pick(form, "目标频道", opened.name);
  await pick(form, "接收成员", worker.name);
  expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toHaveLength(0);
  fireEvent.click(submit);
  expect(await screen.findByText("已授权读取所选版本。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(target + "/artifact-read-grants", { method: "POST", body: {
    source_project_id: scope.project_id, source_channel_id: scope.channel_id,
    artifact_id: "report", version_id: "v1", recipient_member_id: worker.id,
  } });
});

it("目标频道没有自有成果时仍可分页查看并撤回收到的显式授权", async () => {
  const targetScope = { project_id: "research", channel_id: "intake" };
  const channel = research + "/channels/intake";
  const path = channel + "/artifact-read-grants";
  const member: Member = { ...targetScope, id: "worker", name: "接收者", status: "active", join_kind: "manual", created_at: "2026-12-01" };
  let grant = { ...targetScope, recipient_member_id: member.id,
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
  render(<OperationsPanel section="artifacts" scope={targetScope} revision={0} members={[member]} request={request as ApiRequest} />);
  await screen.findByText("当前频道没有成果。");
  expect(request.mock.calls.map(([endpoint]) => endpoint)).toEqual([channel + "/artifacts"]);
  fireEvent.click(screen.getByText("本频道的成果读取授权"));
  fireEvent.click(await screen.findByRole("button", { name: "下一页" }));
  const row = within((await screen.findByText(member.name!)).closest("article")!);
  expect(row.getByText("v1")).not.toBeVisible();
  fireEvent.click(row.getByText("查看技术标识"));
  expect(row.getByText("v1")).toBeVisible();
  expect(row.getByText("有效")).toBeVisible();
  fireEvent.click(row.getByRole("button", { name: "撤回读取授权" }));
  await waitFor(() => expect(request).toHaveBeenCalledWith(path + "/grant-1", { method: "DELETE", body: null }));
  expect(await row.findByText("已撤回")).toBeVisible();
  expect(row.queryByRole("button", { name: "撤回读取授权" })).toBeNull();
});
