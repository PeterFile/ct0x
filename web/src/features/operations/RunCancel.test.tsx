import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { WorkResult } from "./WorkResult";
import { stubDialogMethods } from "../../test/dialog";
import type { ApiRequest } from "./shared";

stubDialogMethods();

const at = "2026-12-02T00:00:00Z";
const run = { id: "round", member_id: "author", member_name: "小林", session_id: "s", started_at: at, created_at: at,
  state: "running", project_id: "p", channel_id: "c", rounds: 1, trust: "trusted_local" };
const task = { task_id: "work", attempt: { id: "step", actor_id: "author", task_id: "work", channel_id: "c",
  project_id: "p", turn_id: "round", state: "starting" } };

const target = { id: run.id, member: run.member_id, name: run.member_name, target: "timeline" } as const;

async function open(changes: object, result?: Promise<unknown>) {
  const detail = { ...run, ...changes };
  const calls: { url: string; body: unknown }[] = [];
  const request = vi.fn(async (url: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") {
      calls.push({ url, body: options.body });
      return result;
    }
    if (url === "/api/v1/me/agent-runs/round") return detail;
    if (url.startsWith("/api/v1/me/session-logs")) return { items: [detail] };
    return { items: [] };
  });
  render(<WorkResult target={target} revision={0} onClose={vi.fn()} load={request as ApiRequest} />);
  const panel = within(await screen.findByRole("dialog", { name: "工作结果" }));
  await panel.findByText(/开始时间|这次工作和原来的记录不符/);
  return { panel, calls };
}

it.each([
  [{}, "round", "运行", "cancel_requested", "取消请求已发出，等待执行终态回执。"],
  [{ ...task, state: "starting" }, "step", "任务执行", "aborted", "本轮执行已终止。"],
  [{ ...task, attempt: { ...task.attempt, actor_id: "user" } }, "step", "任务执行", "cancel_requested", "取消请求已发出，等待执行终态回执。"],
] as const)("确认前说明本次范围，进行中的请求不能重复，旧详情不覆盖回执 %s", async (changes, id, scope, state, expected) => {
  let finish!: () => void;
  const pending = new Promise(resolve => { finish = () => resolve({ id, project_id: "p", state }); });
  const { panel, calls } = await open(changes, pending);
  const toggle = panel.getByText("取消运行");
  fireEvent.click(toggle);
  expect(panel.getByText("小林 " + scope)).toBeVisible();
  expect(panel.queryByText(id)).toBeNull();
  expect(panel.getByText(/实际结果以终态回执为准/)).toBeVisible();
  fireEvent.click(toggle);
  expect(panel.getByText("确认请求取消")).not.toBeVisible();
  expect(calls).toHaveLength(0);
  fireEvent.click(toggle);
  const submit = panel.getByRole("button", { name: "确认请求取消" });
  expect(submit).toBeVisible();
  fireEvent.click(submit);
  expect(submit).toBeDisabled();
  fireEvent.click(submit);
  expect(panel.queryByText(/等待回执|本轮取消请求待确认/)).toBeNull();
  expect(calls).toEqual([{ url: "/api/v1/projects/p/attempts/" + id + "/cancel", body: null }]);
  await act(async () => finish());
  expect(await panel.findByText(expected)).toBeVisible();
  expect(panel.queryByText("取消运行")).toBeNull();
  expect(calls).toHaveLength(1);
});

it.each([{ turn_id: "other" }, { project_id: "elsewhere" }, { actor_id: "other" }, { state: "unknown" }])(
  "无法核对的任务执行不应成为取消目标 %s", async change => {
    const { panel, calls } = await open({ ...task, attempt: { ...task.attempt, ...change } });
    expect(panel.getByRole("alert")).toHaveTextContent("这次工作和原来的记录不符");
    expect(panel.queryByText("取消运行")).toBeNull();
    expect(calls).toHaveLength(0);
  },
);

it("没有进程身份的取消请求不能重发，也不出现可提交的核对表单", async () => {
  const { panel, calls } = await open({ state: "cancel_requested", cancel_requested_at: at });
  expect(panel.getByText(/暂时无法确认是否完成/)).toHaveTextContent("收件箱");
  expect(panel.queryByText("检查结果")).toBeNull();
  expect(panel.queryByText("取消运行")).toBeNull();
  expect(panel.queryByText(/一级对账/)).toBeNull();
  expect(calls).toHaveLength(0);
});

it("更新详情失败后保留取消结果，重读旧记录不能再提交", async () => {
  const detail = { ...run, ...task };
  const refresh = vi.fn().mockResolvedValueOnce(detail)
    .mockRejectedValueOnce({ status: 503, problem: { message: "未能读取本轮" } })
    .mockResolvedValue(detail);
  const cancel = vi.fn(async () => ({ ...task.attempt, state: "aborted" }));
  const request = vi.fn(async (url: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") return cancel();
    if (url === "/api/v1/me/agent-runs/round") return refresh();
    if (url.startsWith("/api/v1/me/session-logs")) return { items: [detail] };
    return { items: [] };
  });
  render(<WorkResult target={target} revision={0} onClose={vi.fn()} load={request as ApiRequest} />);
  const panel = within(await screen.findByRole("dialog", { name: "工作结果" }));
  fireEvent.click(await panel.findByText("取消运行"));
  fireEvent.click(panel.getByRole("button", { name: "确认请求取消" }));
  expect(await panel.findByText("暂时无法读取工作结果，请稍后重试。")).toBeVisible();
  expect(panel.getByText("本轮执行已终止。")).toBeVisible();
  expect(panel.queryByText(/step/)).toBeNull();
  fireEvent.click(panel.getByRole("button", { name: "重新读取工作结果" }));
  await panel.findByText(/上次读取的状态/);
  expect(panel.getByText("本轮执行已终止。")).toBeVisible();
  expect(panel.getByText("取消回执")).toBeVisible();
  expect(panel.queryByText("取消运行")).toBeNull();
  expect(cancel).toHaveBeenCalledTimes(1);
  expect(refresh).toHaveBeenCalledTimes(3);
});
