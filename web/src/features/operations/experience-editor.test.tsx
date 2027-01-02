import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { createExperienceDrafts } from "./experience-draft";
import { pendingWrites, request } from "../../api/client";
import { stubDialogMethods } from "../../test/dialog";
import { Journal } from "../workspace/Journal";
import type { ApiRequest } from "./shared";

const scope = { project_id: "field", channel_id: "talk" };
const path = "/api/v1/projects/field/project-experiences";
const message = { ...scope, id: "original", sequence: 1, content: "复核第 6 行。", sender_id: "user",
  source_kind: "local_user_chat", created_at: "2026-12-20T11:23:00Z" };
const task = { ...scope, id: "t1", title: "复核原文" };
const report = { ...scope, id: "r1", task_id: task.id, report: "保留原行号", created_at: message.created_at };
const body = { channel_id: scope.channel_id, problem: "引用次序", decision: "保留编号。\n保留  原文。", component: "研究手册",
  applicable_version: "v1", conditions: "限访谈\n不含统计", original_message_id: message.id, confirmation_message_id: message.id,
  task_id: task.id, report_id: report.id };
const record = { ...scope, ...body, id: "stored" };
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
const change = (name: string, value: string) => fireEvent.change(screen.getByLabelText(name), { target: { value } });

stubDialogMethods();
afterEach(() => { localStorage.clear(); vi.unstubAllGlobals(); });

function setup() {
  const drafts = createExperienceDrafts();
  const send = vi.fn(async (url: string, options?: Parameters<ApiRequest>[1]): Promise<unknown> => {
    if (options?.method === "POST") return record;
    if (url.endsWith("/history")) return { items: [message] };
    if (url.endsWith("/reports")) return { items: [report] };
    if (url.includes("/tasks")) return { items: [task] };
    return { items: [] };
  });
  const view = (current = scope, readOnly = false) => <OperationsPanel section="experiences" revision={0} scope={current}
    projectName="研究手册" taskChannelName="讨论" members={[]} experienceDrafts={drafts} request={send as ApiRequest} readOnly={readOnly} />;
  return { ...render(view()), view, send, drafts };
}

async function fill() {
  click("新建经验");
  expect(screen.queryByLabelText("适用或失效条件")).toBeNull();
  change("问题", "  " + body.problem + "  ");
  change("确认的结论", body.decision + "  ");
  change("适用组件", body.component);
  change("适用版本", body.applicable_version);
  expect(screen.getByRole("heading", { name: /新建经验.*尚未保存/ })).toBeVisible();
  click("添加适用或失效条件");
  expect(screen.getByLabelText("适用或失效条件")).toHaveFocus();
  change("适用或失效条件", "  " + body.conditions + "\n");
  await screen.findByRole("option", { name: /复核第 6 行/ });
  change("原始消息", message.id);
  click("添加确认消息（选填）");
  change("确认消息", message.id);
  const links = screen.getByText("关联任务与报告", { selector: "summary" });
  fireEvent.click(links);
  await screen.findByRole("option", { name: task.title });
  change("来源任务", task.id);
  await screen.findByRole("option", { name: /保留原行号/ });
  change("任务报告", report.id);
  fireEvent.click(links);
  return links;
}

it("返回、卸载与跨项目切换不串用文字、消息和收起后的关联，取消丢弃不写入", async () => {
  const { send, rerender, view } = setup();
  await fill();
  click("返回经验列表");
  for (const other of [{ ...scope, channel_id: "other" }, { ...scope, project_id: "other" }]) {
    rerender(view(other));
    click("新建经验");
    expect(screen.getByLabelText("问题")).toHaveValue("");
    expect(screen.getByLabelText("原始消息")).toHaveValue("");
    expect(screen.queryByLabelText("任务报告")).toBeNull();
  }
  rerender(view());
  click("继续编辑经验");
  expect(screen.getByLabelText("问题")).toHaveValue("  引用次序  ");
  expect(screen.getByLabelText("适用或失效条件")).toHaveValue("  " + body.conditions + "\n");
  expect(screen.getByLabelText("确认消息")).toHaveValue(message.id);
  expect(screen.getByText("关联任务与报告", { selector: "summary" })).toHaveTextContent(report.report);
  const form = new FormData(screen.getByLabelText("问题").closest("form")!);
  expect([form.get("task_id"), form.get("report_id")]).toEqual([task.id, report.id]);
  expect(form.getAll("problem")).toEqual(["  引用次序  "]);
  expect(form.getAll("decision")).toEqual([body.decision + "  "]);
  expect(form.getAll("conditions")).toEqual(["  " + body.conditions + "\n"]);
  click("丢弃草稿");
  expect(screen.getByRole("button", { name: "继续编辑" })).toHaveFocus();
  click("继续编辑");
  expect(screen.getByLabelText("问题")).toHaveValue("  引用次序  ");
  rerender(view(scope, true));
  expect(screen.getByLabelText("问题")).toBeDisabled();
  expect(screen.getByRole("button", { name: "保存项目经验" })).toBeDisabled();
  rerender(view());
  click("丢弃草稿");
  click("确认丢弃");
  click("新建经验");
  expect(screen.getByLabelText("问题")).toHaveValue("");
  expect(send.mock.calls.filter(([, o]) => o?.method === "POST")).toEqual([]);
});

it("未提交时拦截全空白和合成输入，等待时只提交一次且迟到结果不夺回详情", async () => {
  const { send } = setup();
  await fill();
  const field = screen.getByLabelText("问题");
  change("问题", "  ");
  expect(field).toBeInvalid();
  click("保存项目经验");
  change("问题", body.problem);
  const decision = screen.getByLabelText<HTMLTextAreaElement>("确认的结论");
  change("确认的结论", "  \n ");
  expect(decision.validationMessage).toBe("请填写确认的结论。");
  change("确认的结论", body.decision);
  expect(decision).toBeValid();
  fireEvent.compositionStart(field);
  fireEvent.submit(field.closest("form")!);
  fireEvent.compositionEnd(field);
  const posts = () => send.mock.calls.filter(([, o]) => o?.method === "POST");
  expect(posts()).toEqual([]);
  let release!: (value: unknown) => void;
  send.mockImplementationOnce(() => new Promise(resolve => { release = resolve; }));
  click("保存项目经验");
  expect(field).toBeDisabled();
  const form = field.closest("form")!;
  expect(within(form).queryByRole("status")).toBeNull();
  expect(field).toHaveValue(body.problem);
  fireEvent.submit(form);
  expect(posts()).toEqual([[path, { method: "POST", body }]]);
  click("返回经验列表");
  await act(async () => release(record));
  expect(screen.queryByRole("region", { name: "经验详情" })).toBeNull();
  expect(screen.getByText("项目经验已保存。")).toHaveTextContent(body.problem);
  click("新建经验");
  expect(screen.queryByText("项目经验已保存。")).toBeNull();
  expect(screen.getByLabelText("问题")).toHaveValue("");
});

it.each([false, true])("待确认请求只清理未修改的同频道草稿，期间修改=%s", async changed => {
  const { send, drafts } = setup();
  await fill();
  send.mockRejectedValueOnce({ status: 503, problem: { message: "写入状态未知" } });
  click("保存项目经验");
  expect(await screen.findByRole("alert")).toHaveTextContent("写入状态未知");
  const submitted = send.mock.calls.find(([, options]) => options?.method === "POST")![1]!.body as typeof body;
  expect(submitted).toEqual(body);
  if (changed) change("问题", "更新后的标题");
  click("返回经验列表");
  act(() => drafts.clear("other", submitted));
  expect(screen.getByRole("button", { name: "继续编辑经验" })).toBeEnabled();
  act(() => drafts.clear(scope.project_id, submitted));
  click(changed ? "继续编辑经验" : "新建经验");
  expect(screen.getByLabelText("问题")).toHaveValue(changed ? "更新后的标题" : "");
});

it("保存与日志重试都逐字段核对原经验和来源，拒绝错配并复用同一请求", async () => {
  const changes = [{ id: "" }, { project_id: "other" }, ...Object.keys(body).map(field => ({ [field]: "other" }))];
  const replies = [...changes.map(change => ({ ...record, ...change })), record];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  for (const _ of changes) {
    await expect(request(path, { method: "POST", body })).rejects.toMatchObject({ status: 0 });
    expect(pendingWrites()).toHaveLength(1);
  }
  const confirmed = vi.fn();
  render(<Journal onRetry={confirmed} />);
  const row = screen.getByRole("article", { name: /原项目.*原频道.*项目经验.*保存经验/ });
  expect(row).toHaveTextContent(body.problem);
  expect(within(row).queryByText("请求详情")).toBeNull();
  expect(row).not.toHaveTextContent(/original|r1|field|talk/);
  const original = pendingWrites()[0];
  click("重试原请求");
  await screen.findByText("已收到项目经验请求的回执。");
  expect(confirmed).toHaveBeenCalledWith(original, record);
  expect(pendingWrites()).toEqual([]);
  expect(send.mock.calls.map(([url, init]) => [url, new Headers(init.headers).get("Idempotency-Key"), JSON.parse(String(init.body))]))
    .toEqual(Array(changes.length + 1).fill([path, original.key, body]));
});
