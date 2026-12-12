import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

const root = "/api/v1";
const channel = root + "/projects/project/channels/channel";
const scope = { project_id: "project", channel_id: "channel" };
const runPath = root + "/me/agent-runs";
const at = (seconds: number) => `2026-12-02T00:00:${String(seconds).padStart(2, "0")}Z`;
const page = (...items: unknown[]) => ({ items, next_cursor: "" });
const run = { ...scope, id: "turn", member_id: "worker", member_name: "数据成员", state: "running", created_at: at(2), trust: "trusted_local", skills: [], operations: [] };

function api(routes: Record<string, unknown>) {
  return vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) =>
    routes[(options?.method ?? "GET") + " " + path.replace(/\?limit=100$/, "")] ?? page());
}

it("运行日志按全局记录的成员名称分组并通过稳定 ID 筛选", async () => {
  const team = { ...run, id: "other", member_id: "other", member_name: "规划成员" };
  const request = api({ ["GET " + runPath]: page(run, team), ["GET " + runPath + "?member_id=worker"]: page(run) });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  const list = within(screen.getByRole("region", { name: "运行列表" }));
  await list.findAllByRole("button", { name: /运行中/ });
  expect(list.queryByRole("heading", { name: "数据成员" })).not.toBeNull();
  expect(list.queryByRole("heading", { name: "规划成员" })).not.toBeNull();
  fireEvent.change(list.getByLabelText("按成员筛选"), { target: { value: "worker" } });
  await list.findByRole("heading", { name: "数据成员" });
  expect(request.mock.calls.some(([path]) => path === runPath + "?member_id=worker")).toBe(true);
  expect(list.queryByRole("heading", { name: "规划成员" })).toBeNull();
});

it("运行时间线按服务端时间交错展示触发、Agent 发言、动作和回执", async () => {
  const detail = {
    ...run, state: "unknown", updated_at: at(9),
    trigger: { id: "trigger", content: "开始核对", created_at: at(1) },
    reply: { id: "reply", content: "已回复结果", created_at: at(8) },
    messages: [{ id: "progress", content: "发现新资料", created_at: at(4) }],
    reads: [{ id: "read", path: "sample.txt", sha256: "read-sha", size: 4, created_at: at(3) }],
    operations: [{ id: "op", path: "update.txt", kind: "replace", outcome: "unknown", created_at: at(5), finished_at: at(6) }],
    public_explanation: "依据已公开", public_explanation_at: at(7),
    receipt: { state: "unknown", text: "等待核对回执", finished_at: at(9) },
  };
  const request = api({ ["GET " + runPath]: page(run), ["GET " + runPath + "/turn"]: detail });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  expect(await screen.findByText("依据已公开")).toBeInTheDocument();
  const timeline = screen.queryByRole("list", { name: "运行时间线" });
  expect(timeline).not.toBeNull();
  const entries = within(timeline!).getAllByRole("listitem");
  expect(entries.map(entry => entry.querySelector("time")?.dateTime)).toEqual([1, 2, 3, 4, 5, 7, 8, 9].map(at));
  expect(entries.map(entry => entry.textContent)).toEqual(expect.arrayContaining([
    expect.stringContaining("开始核对"), expect.stringContaining("读取文件"), expect.stringContaining("发现新资料"),
    expect.stringContaining("替换文件"), expect.stringContaining("结果未知"), expect.stringContaining("等待核对回执"),
  ]));
  fireEvent.click(within(entries[4]).getByText("替换文件"));
  expect(within(entries[4]).getByText("update.txt")).toBeVisible();
});

it("运行时间线显示实际读取的成果版本，重新打开详情后仍可核对回执", async () => {
  const detail = {
    ...run,
    artifact_reads: [{ id: "read-receipt", artifact_id: "opened-artifact", version_id: "opened-version", created_at: at(3) }],
    receipt: { state: "succeeded", finished_at: at(4) },
  };
  const request = api({ ["GET " + runPath]: page(run), ["GET " + runPath + "/turn"]: detail });
  const openReceipt = async () => {
    const panel = render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
    fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
    const timeline = within(await screen.findByRole("list", { name: "运行时间线" }));
    const read = timeline.getByText("读取成果");
    fireEvent.click(read);
    const evidence = within(read.closest("li")!);
    expect(evidence.getByText("已读取")).toBeVisible();
    expect(evidence.getByText("opened-artifact")).toBeVisible();
    expect(evidence.getByText("opened-version")).toBeVisible();
    expect(evidence.getByText("read-receipt")).toBeVisible();
    expect(timeline.getAllByRole("listitem").map(entry => entry.querySelector("time")?.dateTime)).toEqual([2, 3, 4].map(at));
    panel.unmount();
  };
  await openReceipt();
  await openReceipt();
});

it("运行时间线在失败回执旁保留已登记的独立验证结论", async () => {
  const verification = {
    id: "verdict", outcome: "passed", evidence: "固定提交与验收要求一致",
    submission_id: "pinned-submission", request_id: "verification-request", created_at: at(4),
    artifacts: [{ artifact_id: "artifact", version_id: "verified-version" }],
  };
  const detail = {
    ...run, state: "failed", verification, activity_next_cursor: "earlier",
    receipt: { state: "failed", finished_at: at(5) },
  };
  const request = api({
    ["GET " + runPath]: page(detail),
    ["GET " + runPath + "/turn"]: detail,
    ["GET " + runPath + "/turn/activity?before=earlier&limit=200"]: {
      verification, messages: [{ id: "progress", content: "核对固定成果", created_at: at(3) }],
    },
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /^失败/ }));
  const timeline = within(await screen.findByRole("list", { name: "运行时间线" }));
  const heading = timeline.getByText("独立验证结论");
  const entry = within(heading.closest("li")!);
  expect(entry.getByText("验证通过")).toBeVisible();
  expect(entry.getByText("固定提交与验收要求一致")).toBeVisible();
  fireEvent.click(heading);
  expect(entry.getByText("pinned-submission")).toBeVisible();
  expect(entry.getByText("verification-request")).toBeVisible();
  expect(entry.getByText("verified-version", { exact: false })).toBeVisible();
  const receipt = within(timeline.getByText("执行回执").closest("li")!);
  expect(receipt.getByText("失败")).toBeVisible();
  expect(timeline.getAllByRole("listitem").map(item => item.querySelector("time")?.dateTime)).toEqual([2, 4, 5].map(at));
  fireEvent.click(screen.getByRole("button", { name: "更早的活动" }));
  expect(await screen.findByText("核对固定成果")).toBeVisible();
  const earlier = within(screen.getByRole("list", { name: "运行时间线" }));
  expect(earlier.getAllByText("独立验证结论")).toHaveLength(1);
  expect(earlier.getAllByRole("listitem").map(item => item.querySelector("time")?.dateTime)).toEqual([2, 3, 4, 5].map(at));
});

it("时钟回拨后运行时间线在裁决前展示验证依据，保留迟读的显示位置", async () => {
  const artifact = { artifact_id: "artifact", version_id: "pinned-version" };
  const otherArtifact = { artifact_id: "other-artifact", version_id: "other-version" };
  const verification = { id: "verdict", outcome: "passed", evidence: "固定版本已核对", created_at: at(4),
    submission_id: "pinned-submission", artifacts: [artifact, otherArtifact] };
  const detail = { ...run, verification, activity_next_cursor: "earlier", artifact_reads: [
    { ...artifact, id: "late-read", created_at: at(5) },
    { ...artifact, id: "proof-read", created_at: at(9), supports_verdict: true },
  ] };
  const request = api({
    ["GET " + runPath]: page(run), ["GET " + runPath + "/turn"]: detail,
    ["GET " + runPath + "/turn/activity?before=earlier&limit=200"]: { verification,
      artifact_reads: [{ ...otherArtifact, id: "earlier-proof", created_at: at(8), supports_verdict: true }] },
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  const timeline = within(await screen.findByRole("list", { name: "运行时间线" }));
  const entries = timeline.getAllByRole("listitem");
  expect(entries.map(entry => entry.querySelector("time")?.dateTime)).toEqual([2, 9, 4, 5].map(at));
  expect(within(entries[1]).getByText("读取成果")).toBeVisible();
  expect(within(entries[2]).getByText("独立验证结论")).toBeVisible();
  expect(within(entries[3]).getByText("读取成果")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "更早的活动" }));
  expect(await screen.findByText("earlier-proof")).toBeInTheDocument();
  const earlier = within(screen.getByRole("list", { name: "运行时间线" }));
  expect(earlier.getAllByRole("listitem").map(entry => entry.querySelector("time")?.dateTime)).toEqual([2, 8, 4].map(at));
});

it("时间线按登记顺序区分裁决前后的重读和证据读取", async () => {
  const artifact = { artifact_id: "artifact", version_id: "pinned-version" };
  const otherArtifact = { artifact_id: "other-artifact", version_id: "other-version" };
  const verification = { id: "verdict", outcome: "passed", evidence: "固定版本已核对", created_at: at(4),
    submission_id: "pinned-submission", artifacts: [artifact, otherArtifact] };
  const reads = [
    { ...artifact, id: "after-verdict", created_at: at(3), verdict_position: "after" },
    { ...artifact, id: "reread-before-verdict", created_at: at(8), verdict_position: "before" },
    { ...artifact, id: "proof-read", created_at: at(9), verdict_position: "before", supports_verdict: true },
  ];
  const request = api({
    ["GET " + runPath]: page(run),
    ["GET " + runPath + "/turn"]: { ...run, verification, artifact_reads: reads, activity_next_cursor: "older" },
    ["GET " + runPath + "/turn/activity?before=older&limit=200"]: { verification, artifact_reads: [
      { ...otherArtifact, id: "older-proof", created_at: at(7), verdict_position: "before", supports_verdict: true },
    ] },
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  const timeline = () => within(screen.getByRole("list", { name: "运行时间线" }));
  const displayedTimes = () => timeline().getAllByRole("listitem").map(entry => entry.querySelector("time")?.dateTime);
  await screen.findByText("固定版本已核对");
  expect(displayedTimes()).toEqual([2, 9, 8, 4, 3].map(at));
  expect(timeline().getAllByRole("listitem")[3]).toHaveTextContent("独立验证结论");

  fireEvent.click(screen.getByRole("button", { name: "更早的活动" }));
  await screen.findByText("older-proof");
  expect(displayedTimes()).toEqual([2, 7, 4].map(at));
});

it("第 201 条成员发言可沿同一运行时间线回看", async () => {
  const messages = Array.from({ length: 201 }, (_, i) => ({
    id: `message-${201 - i}`, content: `本轮记录 ${201 - i}`, created_at: at(4),
  }));
  const request = api({
    ["GET " + runPath]: page(run),
    ["GET " + runPath + "/turn"]: { ...run, messages: messages.slice(0, 200), activity_next_cursor: "earlier" },
    ["GET " + runPath + "/turn/activity?before=earlier&limit=200"]: { messages: messages.slice(200) },
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  const current = within(await screen.findByRole("list", { name: "运行时间线" }));
  expect(current.getAllByText("成员发言")).toHaveLength(200);
  const older = screen.getByRole("button", { name: "更早的活动" });
  expect(current.getAllByRole("listitem").map(entry => entry.querySelector("p")?.textContent).slice(1))
    .toEqual(messages.slice(0, 200).reverse().map(message => message.content));
  fireEvent.click(older);
  expect(await screen.findByText("本轮记录 1")).toBeVisible();
  expect(screen.queryByRole("button", { name: "更早的活动" })).toBeNull();
  expect(within(screen.getByRole("list", { name: "运行时间线" })).getAllByText("成员发言")).toHaveLength(1);
  fireEvent.click(screen.getByRole("button", { name: "较新的活动" }));
  expect(await screen.findByText("本轮记录 201")).toBeVisible();
});

it("运行时间线翻页后展示该页的文件读取证据", async () => {
  const reads = Array.from({ length: 201 }, (_, i) => {
    const number = 201 - i;
    return { id: `read-${number}`, path: `sample-${number}.txt`, sha256: `sha-${number}`,
      size: number, grant_id: "read-grant", resource_key: "directory", created_at: number === 1 ? at(3) : at(6) };
  });
  const request = api({
    ["GET " + runPath]: page(run),
    ["GET " + runPath + "/turn"]: {
      ...run, reads: reads.slice(0, 200), activity_next_cursor: "earlier",
      operations: [{ id: "write", kind: "create", outcome: "done", path: "result.txt", created_at: at(7) }],
      receipt: { state: "succeeded", finished_at: at(8) },
    },
    ["GET " + runPath + "/turn/activity?before=earlier&limit=200"]: {
      reads: reads.slice(200),
      messages: [{ id: "progress", content: "调查进展", created_at: at(4) }],
      artifact_reads: [{ id: "artifact-read", artifact_id: "artifact", version_id: "version", created_at: at(5) }],
    },
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  const timeline = () => within(screen.getByRole("list", { name: "运行时间线" }));
  await screen.findByRole("list", { name: "运行时间线" });
  expect(timeline().getAllByText("读取文件")).toHaveLength(200);
  expect(timeline().queryByText("sample-1.txt")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "更早的活动" }));
  await screen.findByText("调查进展");
  expect(timeline().getAllByText("读取文件")).toHaveLength(1);
  expect(timeline().queryByText("sample-201.txt")).toBeNull();
  const firstRead = timeline().getByText("读取文件");
  fireEvent.click(firstRead);
  const evidence = within(firstRead.closest("li")!);
  expect(evidence.getByText("sample-1.txt")).toBeVisible();
  expect(evidence.getByText("sha-1")).toBeVisible();
  expect(evidence.getByText("1")).toBeVisible();
  expect(evidence.getByText("read-grant")).toBeVisible();
  expect(timeline().getAllByRole("listitem").map(entry => entry.querySelector("time")?.dateTime)).toEqual([2, 3, 4, 5, 7, 8].map(at));
  expect(timeline().getByText("创建文件")).toBeVisible();
  expect(timeline().getByText("执行回执")).toBeVisible();
  expect(screen.queryByRole("button", { name: "更早的活动" })).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "较新的活动" }));
  expect(timeline().getAllByText("读取文件").map(read => read.closest("li")?.querySelector("dd")?.textContent))
    .toEqual(reads.slice(0, 200).reverse().map(read => read.path));
});

it("已请求取消的运行可以直接提交核验", async () => {
  const process = { pid: 18, pgid: 18, started_at: at(2), boot_id: "boot" };
  const cancelling = { ...run, state: "cancel_requested", cancel_requested_at: at(3), process };
  const resolve = root + "/projects/project/attempts/turn/reconcile";
  const request = api({
    ["GET " + runPath]: page(cancelling), ["GET " + runPath + "/turn"]: cancelling,
    ["POST " + resolve]: { audit_id: "receipt", attempt: { state: "failed_reconciled" } },
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /已请求取消/ }));
  await screen.findByText(at(3));
  const reconcile = screen.queryByText("取消请求对账");
  expect(reconcile).not.toBeNull();
  fireEvent.click(reconcile!);
  fireEvent.click(screen.getByRole("button", { name: "一级对账 · 核验进程" }));
  const audit = await screen.findByText("receipt");
  expect(audit).not.toBeVisible();
  fireEvent.click(within(audit.closest("details")!).getByText("查看技术标识"));
  expect(audit).toBeVisible();
  expect(request).toHaveBeenCalledWith(resolve, { method: "POST", body: { process, mode: "one_click_no_write_ops" } });
});

it("未启动取消恢复不显示执行对账，仅正式对账展示审计证据", async () => {
  const unstarted = {
    ...run, id: "unstarted-turn", state: "aborted_after_crash", updated_at: at(5),
    cancel_requested_at: at(3), reason: "已取消，提供方未启动",
  };
  const process = { pid: 18, pgid: 18, started_at: at(2), boot_id: "boot-evidence" };
  const reconciled = {
    ...run, id: "reconciled-turn", state: "aborted_after_crash", updated_at: at(6),
    cancel_requested_at: at(3), reason: "已核对进程与文件证据",
    reconciliation: { audit_id: "audit-rec-1", mode: "one_click_no_write_ops", process, created_at: at(6) },
  };
  const request = api({
    ["GET " + runPath]: page(unstarted, reconciled),
    ["GET " + runPath + "/unstarted-turn"]: unstarted,
    ["GET " + runPath + "/reconciled-turn"]: reconciled,
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  const buttons = await screen.findAllByRole("button", { name: /崩溃后确认终止/ });
  fireEvent.click(buttons[0]);
  const unstartedTimeline = within(await screen.findByRole("list", { name: "运行时间线" }));
  expect(unstartedTimeline.queryByText("执行对账")).toBeNull();
  expect(unstartedTimeline.getByText("重启恢复（未启动）")).toBeVisible();
  expect(unstartedTimeline.getByText("已取消，提供方未启动")).toBeVisible();

  fireEvent.click(buttons[1]);
  const reconciledTimeline = within(await screen.findByRole("list", { name: "运行时间线" }));
  const entry = await reconciledTimeline.findByText("执行对账");
  fireEvent.click(entry);
  const evidence = within(entry.closest("li")!);
  expect(evidence.getByText("audit-rec-1")).toBeVisible();
  expect(evidence.getByText("boot-evidence")).toBeVisible();
});

const policy = { ...scope, id: "policy", tier: "chat_only", revision: 7, max_admissions: 4, max_members: 10, max_invite_hops: 2, discussion_budget: 1 };
const decision = {
  ...scope, id: "need-write", kind: "authorization", status: "open", version: 2, source_message_id: "message",
  question: { text: "允许保存计划吗？", action: "authorize_work", policy_revision: 7, options: [{ label: "授权本次", effect: "authorize" }, { label: "永久放行", effect: "authorize_permanent" }], requested_task: { title: "保存计划", acceptance: "计划写入授权目录", workspace_write: true } },
};

it("在策略影子预览上直接按原事项版本作答", async () => {
  const pending = root + "/me/pending-decisions?project_id=project&channel_id=channel";
  const answer = root + "/me/decisions/need-write/answer";
  const request = api({
    ["GET " + channel + "/policy"]: policy, ["GET " + pending]: page(decision),
    ["POST " + answer]: { ...decision, status: "answered", answer_text: "永久放行" },
  });
  render(<OperationsPanel section="policy" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  const preview = within(screen.getByRole("region", { name: "越级授权预览" }));
  await preview.findByText("计划写入授权目录");
  const choice = preview.queryByRole("radio", { name: "永久放行" });
  expect(choice).not.toBeNull();
  fireEvent.click(choice!);
  fireEvent.click(preview.getByRole("button", { name: "提交答复" }));
  expect(await preview.findByText("答复已保存 · 永久放行")).toBeVisible();
  expect(request).toHaveBeenCalledWith(answer, expect.objectContaining({ method: "POST", body: { version: 2, option_index: 1 } }));
});

it("保存频道策略时以模板名称选择首选预设", async () => {
  const request = api({
    ["GET " + channel + "/policy"]: policy,
    ["GET " + root + "/agent-profiles"]: page({ id: "research", name: "调研模板" }, { id: "old", name: "已删模板", archived_at: at(1) }),
    ["PUT " + channel + "/policy"]: { ...policy, revision: 8 },
  });
  render(<OperationsPanel section="policy" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  await screen.findByRole("button", { name: "保存频道策略" });
  const submit = await screen.findByRole("button", { name: "保存频道策略" });
  fireEvent.click(screen.getByText("默认配置与容量"));
  const template = await screen.findByRole("combobox", { name: "首选预设" });
  expect(within(template).queryByRole("option", { name: "已删模板" })).toBeNull();
  const label = await within(template).findByRole("option", { name: "调研模板" });
  fireEvent.change(template, { target: { value: (label as HTMLOptionElement).value } });
  fireEvent.click(submit);
  expect(await screen.findByText("已保存策略版本 8。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(channel + "/policy", expect.objectContaining({
    method: "PUT", body: expect.objectContaining({ preferred_profile_id: "research" }),
  }));
});

it("运行正常结束仍能核对失败和未决操作，日志只展示一次已发送的答复", async () => {
  const text = "尚未联系上队友。";
  const detail = { ...run, state: "succeeded", reply: { id: "answer", content: text, created_at: at(7) },
    receipt: { state: "succeeded", text, finished_at: at(6), tools: [
      { index: 1, kind: "read", state: "succeeded", source: "native", name: "read", summary: "notes.md", started_at: at(3) },
      { index: 2, kind: "connector", operation: "send_message", source: "platform", state: "failed", started_at: at(4) },
      { index: 3, kind: "command", source: "native", state: "running", uncertain: true, started_at: at(5) },
    ] },
  };
  const request = api({ ["GET " + runPath]: page(detail), ["GET " + runPath + "/turn"]: detail });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /已完成.*有操作失败/ }));
  const timeline = await screen.findByRole("list", { name: "运行时间线" });
  expect(within(timeline).getAllByText(text)).toHaveLength(1);
  expect(timeline).toHaveTextContent(/读取文件.*notes.md.*操作失败.*发送消息.*未能确认送达.*结果待核对.*运行命令/);
  expect(within(timeline).getByText("send_message")).not.toBeVisible();
  fireEvent.click(within(timeline).getByText("发送消息"));
  expect(within(timeline).getByText("send_message")).toBeVisible();
  expect(timeline).not.toHaveTextContent(/已收到|已验收/);
});

it.each([
  { verifications: [], review: undefined, verified: "独立验证结果未知", accepted: "暂无验收记录" },
  { verifications: ["passed"], review: undefined, verified: "独立验证通过", accepted: "暂无验收记录" },
  { verifications: ["passed"], review: "accepted", verified: "独立验证通过", accepted: "已验收" },
  { verifications: ["failed"], review: "rejected", verified: "独立验证未通过", accepted: "已拒收" },
  { verifications: ["failed", "passed"], review: undefined, verified: "独立验证结论不一致", accepted: "暂无验收记录" },
  { verifications: ["passed", "pending"], review: undefined, verified: "独立验证通过，另有验证待定", accepted: "暂无验收记录" },
])("交付单独展示提交、验证和用户验收 $verified $accepted", async ({ verifications, review, verified, accepted }) => {
  const detail = { ...run, state: "succeeded", submission: { submission_id: "s1", verifications, review } };
  const request = api({ ["GET " + runPath]: page(detail), ["GET " + runPath + "/turn"]: detail });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /已完成/ }));
  const heading = await screen.findByRole("heading", { name: "本次交付" });
  expect(heading.closest("article")).toHaveTextContent("已提交");
  expect(heading.closest("article")).toHaveTextContent(verified);
  expect(heading.closest("article")).toHaveTextContent(accepted);
});
