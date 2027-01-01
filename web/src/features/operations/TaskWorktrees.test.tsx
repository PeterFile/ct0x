import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { pendingWrites, request as apiRequest } from "../../api/client";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import type { ApiRequest } from "./shared";

stubDialogMethods();

const scope = { project_id: "p", channel_id: "c" };
const task = { ...scope, id: "t", title: "修复导出", revision: 2, status: "completed" };
const taskPath = "/api/v1/projects/p/channels/c/tasks/t";
const attempts = taskPath + "/attempts?limit=100";
const endpoint = "/api/v1/projects/p/attempts/a%2F1";
const attempt = { ...scope, id: "a/1", task_id: "t", task_revision: 2, state: "succeeded",
  worktree: { state: "active" }, updated_at: "2026-12-20T12:00:00Z" };
const released = { ...attempt, worktree: { state: "released" } };
const author = { name: "作者", email: "writer@example.invalid" };
const preview = {
  revision: "rev1", branch: "master", apply_allowed: true, applied: false, commit_message: task.title, commit_author: author,
  files: [{ path: "报告.txt", key: "first", type: "modify" }],
};
const discard = { task_title: task.title, revision: "inventory-1", confirmation: "丢弃", file_count: 2, paths: ["本地草稿.txt"] };
const file = endpoint + "/worktree/file?revision=rev1&key=first";
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const click = (name: string | RegExp) => fireEvent.click(button(name));

async function openList(handle: (url: string, method: string, options?: Parameters<ApiRequest>[1]) => unknown, readOnly = false,
  repository_ids?: string[]) {
  const request = vi.fn(async (url: string, options?: Parameters<ApiRequest>[1]) => {
    if (url === taskPath) return { ...task, repository_ids };
    if (url === taskPath + "2") return { ...task, id: "t2", title: "另一任务" };
    return handle(url, options?.method ?? "GET", options) ?? (url === attempts ? { items: [attempt] } :
      url === endpoint + "/worktree" ? preview : url === file ? { patch: "原始差异", partial: true } : { items: [] });
  });
  const panel = (focusedTask: string, revision: number) => <OperationsPanel section="tasks" scope={scope} members={[]}
    focusedTask={focusedTask} revision={revision} request={request as ApiRequest} readOnly={readOnly} />;
  const { rerender } = render(panel(task.id, 1));
  const trigger = await screen.findByRole("button", { name: "更多任务操作" });
  fireEvent.click(trigger);
  expect(request.mock.calls.some(([url]) => url.includes("/attempts"))).toBe(false);
  fireEvent.click(screen.getByRole("menuitem", { name: "工作树" }));
  await act(() => vi.dynamicImportSettled());
  await screen.findByRole("dialog", { name: "任务工作树" });
  return {
    trigger,
    refresh: () => rerender(panel(task.id, 2)),
    switchTask: () => rerender(panel("t2", 2)),
    writes: () => request.mock.calls.filter(([, options]) => options?.method === "POST"),
  };
}

async function openReview(handle: Parameters<typeof openList>[0], readOnly = false) {
  const list = await openList(handle, readOnly);
  fireEvent.click(await screen.findByRole("button", { name: "查看本轮变更" }));
  await screen.findByRole("dialog", { name: "审阅工作树变更" });
  return list;
}

it("按需汇总本任务各页工作树，只能释放选中且已停止的轮次", async () => {
  const { trigger, writes } = await openList(url => {
    if (url === attempts) return { items: [{ ...attempt, id: "no-tree", worktree: undefined }, released], next_cursor: "older" };
    if (url === attempts + "&before=older") return { items: [
      ...["running", "cancel_requested", "unknown"].map(state => ({ ...attempt, state, id: state })),
      { ...attempt, id: "other" },
    ] };
    if (url.endsWith("/release-worktree")) return { ...released, id: "other" };
  });
  const selected = await screen.findByRole("article", { name: "第 1 轮" });
  expect(selected).not.toHaveTextContent(/other|执行标识/);
  const row = within(selected);
  expect(screen.getAllByRole("article")).toHaveLength(5);
  expect(screen.getAllByRole("button", { name: "安全释放工作树" })).toHaveLength(1);
  expect(screen.getAllByRole("button", { name: /丢弃工作树/ })).toHaveLength(1);
  fireEvent.click(row.getByRole("button", { name: "安全释放工作树" }));
  expect(writes()).toEqual([]);
  click("确认安全释放");
  expect(await row.findByText("工作树 · 已释放")).toBeVisible();
  expect(writes()).toEqual([["/api/v1/projects/p/attempts/other/release-worktree", { method: "POST", body: null }]]);
  click("关闭任务工作树");
  expect(trigger).toHaveFocus();
});

it("工作树列表读取失败、任务不匹配和成功空结果有不同反馈", async () => {
  let step = 0;
  const { writes } = await openList(url => {
    if (url !== attempts) return;
    if (!step++) throw { status: 503 };
    if (step === 2) return { items: [{ ...attempt, task_id: "foreign" }] };
    return { items: [{ ...attempt, worktree: undefined }] };
  });
  expect(await screen.findByRole("alert")).toHaveTextContent("工作树读取失败");
  click("重新读取工作树");
  await screen.findByText("执行记录与当前任务不符。");
  expect(screen.queryByText("查看本轮变更")).toBeNull();
  click("重新读取工作树");
  expect(await screen.findByText("本任务暂无工作树。")).toBeVisible();
  expect(writes()).toEqual([]);
});

it("归档只读仍可审阅，关闭时返回原轮次", async () => {
  const { writes } = await openReview(() => undefined, true);
  await screen.findByText("原始差异");
  expect(screen.queryByText("选择合回方式")).toBeNull();
  click("关闭审阅");
  expect(button("查看本轮变更")).toHaveFocus();
  expect(screen.queryByText("安全释放工作树")).toBeNull();
  expect(screen.queryByText(/丢弃工作树/)).toBeNull();
  expect(writes()).toEqual([]);
});

it("退场中重开审阅不会复用上次确认，也不会被旧回调关闭", async () => {
  const { writes } = await openReview(() => undefined);
  await screen.findByText("原始差异");
  click("选择合回方式");
  const first = screen.getByRole("dialog", { name: "审阅工作树变更" });
  const message = within(first).getByRole("textbox", { name: "提交说明" });
  fireEvent.compositionStart(message);
  expect(fireEvent.keyDown(message, { key: "Escape" })).toBe(false);
  fireEvent(first, new Event("cancel", { cancelable: true }));
  expect(message).toBeVisible();
  fireEvent.compositionEnd(message);
  const finish = holdDialogExit(first);
  fireEvent(first, new Event("cancel", { cancelable: true }));
  expect(first).toBeInTheDocument();
  expect(button("查看本轮变更")).toHaveFocus();
  click("查看本轮变更");
  await act(async () => finish());
  expect(await screen.findByText("原始差异")).toBeVisible();
  expect(button("选择合回方式")).toBeEnabled();
  expect(screen.queryByRole("button", { name: "确认合回" })).toBeNull();
  expect(writes()).toEqual([]);
});

it("逐页审阅绑定原版本和文件，失效翻页不再允许合回", async () => {
  const { writes } = await openReview(url => {
    if (url === endpoint + "/worktree") return { ...preview, next_file: 1 };
    if (url === file) return { patch: "起始片段", partial: true, next_cursor: "20:digest" };
    if (url === file + "&cursor=20%3Adigest") return { patch: "后续片段", partial: true };
    if (url === endpoint + "/worktree?start=1&revision=rev1") return { ...preview, revision: "rev2" };
  });
  await screen.findByText("起始片段");
  click("下一段差异");
  await screen.findByText("后续片段");
  click("下一页文件");
  expect(await screen.findByRole("alert")).toHaveTextContent("版本已变化");
  expect(screen.queryByText("选择合回方式")).toBeNull();
  expect(writes()).toEqual([]);
});

it("工作树空页播报后保留上一页入口，不允许合回空页", async () => {
  const pages: string[] = [];
  const { writes } = await openReview(url => {
    if (url.startsWith(endpoint + "/worktree?")) pages.push(url);
    if (url === endpoint + "/worktree" || url === endpoint + "/worktree?revision=rev1") return { ...preview, next_file: 1 };
    if (url === endpoint + "/worktree?start=1&revision=rev1") return { ...preview, files: [] };
  });
  await screen.findByText("原始差异");
  click("下一页文件");
  const review = within(screen.getByRole("dialog", { name: "审阅工作树变更" }));
  await waitFor(() => expect(review.getByRole("status")).toHaveTextContent("当前页没有文件变更。"));
  expect(review.queryByRole("button", { name: "选择合回方式" })).toBeNull();
  click("上一页文件");
  await review.findByText("原始差异");
  expect(pages).toEqual([endpoint + "/worktree?start=1&revision=rev1", endpoint + "/worktree?revision=rev1"]);
  expect(review.queryByText("当前页没有文件变更。")).toBeNull();
  expect(writes()).toEqual([]);
});

it("读取文件失败时禁止合回，刷新失败保留可见差异并撤销确认", async () => {
  let failed = true;
  let stale = false;
  const { writes } = await openReview(url => {
    if ((url === file && failed) || (url === endpoint + "/worktree" && stale)) throw { status: 503, problem: { message: "临时不可用" } };
  });
  await screen.findByText(/文件差异读取失败/);
  expect(button("选择合回方式")).toBeDisabled();
  failed = false;
  click("重试读取文件差异");
  await screen.findByText("原始差异");
  click("选择合回方式");
  expect(button("确认合回")).toBeEnabled();
  stale = true;
  click("重新读取变更");
  await screen.findByText(/变更更新失败/);
  expect(screen.getByText("原始差异")).toBeVisible();
  expect(screen.queryByText("确认合回")).toBeNull();
  expect(screen.queryByText("导出 .patch")).toBeNull();
  expect(writes()).toEqual([]);
});

it("三方冲突按计划版本读取，切换到新分支只提交本次确认", async () => {
  const { writes } = await openReview(url => {
    if (url === endpoint + "/worktree") return { ...preview, current_blocked: "源分支已前进", suggested_branch: "worktree/a" };
    if (url === endpoint + "/worktree/three-way?revision=rev1") return {
      state: "conflict", version: "plan1", branch: "master", paths: [{ path: "报告.txt", key: "k", type: "content" }],
    };
    if (url === endpoint + "/worktree/three-way/diff?revision=rev1&version=plan1&file=k") return { patch: "冲突片段", partial: true };
    if (url === endpoint + "/apply-worktree") return { applied: true, branch: "refs/heads/review/fix" };
  });
  await screen.findByText("原始差异");
  click("选择合回方式");
  const mode = screen.getByLabelText("合入方式");
  expect(mode).toHaveValue("new_branch");
  fireEvent.change(mode, { target: { value: "three_way" } });
  await screen.findByText("冲突片段");
  expect(button(/报告\.txt.*内容冲突/)).toHaveAttribute("aria-pressed", "true");
  expect(button("确认合回")).toBeDisabled();
  expect(screen.getByRole("link", { name: "导出 .patch" })).toHaveAttribute("href", endpoint + "/worktree/patch?revision=rev1");
  fireEvent.change(mode, { target: { value: "new_branch" } });
  await screen.findByText("原始差异");
  const branch = screen.getByLabelText("新分支名称");
  expect(branch).toHaveAccessibleDescription("新分支从审阅基线创建，源工作区保持原状。");
  fireEvent.change(branch, { target: { value: "review/fix" } });
  const email = screen.getByLabelText("作者邮箱");
  expect(email).toBeRequired();
  fireEvent.change(email, { target: { value: "writer" } });
  expect(email).toBeInvalid();
  fireEvent.change(email, { target: { value: author.email } });
  expect(email).toBeValid();
  fireEvent.change(screen.getByLabelText("提交说明"), { target: { value: "修复字段" } });
  click("确认合回");
  await screen.findByText("已合回 review/fix。");
  expect(writes()).toEqual([[endpoint + "/apply-worktree", {
    method: "POST", body: { revision: "rev1", mode: "new_branch", new_branch: "review/fix", message: "修复字段", author },
  }]]);
});

it.each([
  { branch: "different", version: "plan", state: "ready" },
  { branch: "master", version: "", state: "ready" },
  { branch: "master", version: "plan", state: "dirty" },
  { branch: "master", version: "plan", state: "unchanged" },
])("三方计划 $state 分支 $branch 版本 $version 不允许合回", async plan => {
  const { writes } = await openReview(url => url.includes("three-way") ? plan : undefined);
  await screen.findByText("原始差异");
  click("选择合回方式");
  fireEvent.change(screen.getByLabelText("合入方式"), { target: { value: "three_way" } });
  await screen.findByText(/目标分支或合并版本不符|源工作区有未提交的改动|当前分支已包含等效变更/);
  expect(button("确认合回")).toBeDisabled();
  expect(writes()).toEqual([]);
});

it("三方合回只发送确认的计划，遇到并发改动必须重新确认", async () => {
  let revision = "rev1";
  const { writes } = await openReview(url => {
    if (url === endpoint + "/worktree") return { ...preview, revision };
    if (url.endsWith("/worktree/three-way?revision=rev1")) return { state: "ready", version: "plan1", branch: "master" };
    if (url.endsWith("/apply-worktree")) {
      revision = "rev2";
      throw { status: 409, problem: { message: "目标已改变" } };
    }
    if (url.endsWith("/worktree/file?revision=rev2&key=first")) return { patch: "更新后的差异", partial: true };
  });
  await screen.findByText("原始差异");
  click("选择合回方式");
  fireEvent.change(screen.getByLabelText("合入方式"), { target: { value: "three_way" } });
  await screen.findByText(/仍需确认/);
  click("确认合回");
  await screen.findByText("更新后的差异");
  expect(within(screen.getByRole("dialog", { name: "审阅工作树变更" })).getByRole("alert")).toHaveTextContent("目标已改变");
  expect(screen.queryByText("确认合回")).toBeNull();
  expect(writes()).toEqual([[endpoint + "/apply-worktree", {
    method: "POST", worktreeBranch: "master", body: { revision: "rev1", mode: "three_way", merge_version: "plan1", message: task.title, author },
  }]]);
});

it("未确认合回先只读刷新，用户确认后才按原版本对账", async () => {
  const { writes } = await openReview(url => {
    if (url === endpoint + "/worktree") return { ...preview, files: null, apply_allowed: false, reconcile_needed: true };
    if (url.endsWith("/apply-worktree")) return { applied: true, branch: "master" };
  });
  await screen.findByText(/核对可能继续写入/);
  click("重新读取变更");
  await screen.findByRole("button", { name: "核对并完成原合回" });
  expect(writes()).toEqual([]);
  click("核对并完成原合回");
  await screen.findByText("已合回 master。");
  expect(writes()).toEqual([[endpoint + "/apply-worktree", { method: "POST", worktreeBranch: "master", body: { revision: "rev1" } }]]);
});

it("切换任务忽略迟到的执行与差异，不复用原合回确认", async () => {
  let resolve!: (value: unknown) => void;
  const { writes, switchTask } = await openReview(url => {
    if (url.endsWith("/worktree/three-way?revision=rev1")) return new Promise(done => { resolve = done; });
  });
  await screen.findByText("原始差异");
  click("选择合回方式");
  fireEvent.change(screen.getByLabelText("合入方式"), { target: { value: "three_way" } });
  expect(button("确认合回")).toBeDisabled();
  switchTask();
  await act(async () => resolve({ state: "ready", version: "old", branch: "master" }));
  await screen.findByText("另一任务");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(writes()).toEqual([]);
});

it("丢弃确认单独退回原仓库，退场中重开会重新核对范围并清空输入", async () => {
  let reads = 0;
  const { writes } = await openList(url => {
    if (url === attempts) return { items: [pair] };
    if (url === secondEndpoint + "/worktree/discard") return { ...discard, revision: "scope-" + ++reads };
  }, false, ["p", "b"]);
  const list = screen.getByRole("dialog", { name: "任务工作树" });
  const row = within(await screen.findByRole("article", { name: /网页仓/ }));
  const trigger = row.getByRole("button", { name: /丢弃工作树/ });
  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "丢弃工作树" });
  const input = await within(dialog).findByLabelText("确认文字");
  const cancel = () => fireEvent(dialog, new Event("cancel", { cancelable: true }));
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: discard.confirmation } });
  cancel();
  expect(dialog).toBeVisible();
  expect(list).not.toBeVisible();
  fireEvent.compositionEnd(input);
  expect(button("确认丢弃本轮工作树")).toBeEnabled();
  const finish = holdDialogExit(dialog);
  cancel();
  expect(list).toBeVisible();
  expect(trigger).toHaveFocus();
  expect(dialog).toBeInTheDocument();
  fireEvent.click(trigger);
  await act(async () => finish());
  expect(await screen.findByLabelText("确认文字")).toHaveValue("");
  expect(button("确认丢弃本轮工作树")).toBeDisabled();
  expect(reads).toBe(2);
  expect(writes()).toEqual([]);
});

it("丢弃范围必须匹配任务，更新或冲突后重新输入完整确认文字", async () => {
  let stage = 0;
  const { writes, refresh } = await openList((url, method) => {
    if (!url.endsWith("/worktree/discard")) return;
    if (method === "GET") {
      if (!stage++) return { ...discard, task_title: "别的任务" };
      return { ...discard, revision: "inventory-" + stage };
    }
    if (stage === 3) throw { status: 409, problem: { message: "范围已变化" } };
    return released;
  });
  fireEvent.click(await screen.findByRole("button", { name: /丢弃工作树/ }));
  await screen.findByText(/任务或删除范围不完整/);
  expect(screen.queryByLabelText("确认文字")).toBeNull();
  click("重新读取范围");
  await screen.findByText("本地草稿.txt");
  expect(screen.getByText(/待删除内容/)).toHaveTextContent("共 2 项 · 仅预览 1 项");
  const confirm = () => button("确认丢弃本轮工作树");
  const type = (value: string) => fireEvent.change(screen.getByLabelText("确认文字"), { target: { value } });
  type("丢弃 ");
  expect(confirm()).toBeDisabled();
  const input = screen.getByLabelText("确认文字");
  expect(input).toHaveAccessibleDescription("逐字输入 丢弃");
  fireEvent.compositionStart(input);
  type("丢弃");
  expect(confirm()).toBeDisabled();
  fireEvent.compositionEnd(input);
  expect(confirm()).toBeEnabled();
  refresh();
  expect(await screen.findByLabelText("确认文字")).toHaveValue("");
  await waitFor(() => expect(screen.queryByText(/当前无法确认本轮状态/)).toBeNull());
  expect(confirm()).toBeDisabled();
  type("丢弃");
  fireEvent.click(confirm());
  expect(await within(screen.getByRole("dialog", { name: "丢弃工作树" })).findByRole("alert")).toHaveTextContent("范围已变化");
  expect(confirm()).toBeDisabled();
  click("重新读取范围");
  expect(await screen.findByLabelText("确认文字")).toHaveValue("");
  type("丢弃");
  fireEvent.click(confirm());
  await screen.findByText("工作树 · 已释放");
  expect(writes()).toEqual(["inventory-3", "inventory-4"].map(revision => [
    endpoint + "/worktree/discard", { method: "POST", body: { revision, confirmation: "丢弃" } },
  ]));
});

it("工作树列表刷新失败时旧范围不能触发写入", async () => {
  let offline = false;
  const { writes, refresh } = await openList(url => {
    if (url === attempts && offline) throw { status: 503 };
    if (url.endsWith("/worktree/discard")) return discard;
  });
  fireEvent.click(await screen.findByRole("button", { name: /丢弃工作树/ }));
  await screen.findByLabelText("确认文字");
  offline = true;
  refresh();
  fireEvent.change(await screen.findByLabelText("确认文字"), { target: { value: "丢弃" } });
  expect(button("确认丢弃本轮工作树")).toBeDisabled();
  click("取消");
  await screen.findByText(/工作树更新失败/);
  expect(screen.queryByText("安全释放工作树")).toBeNull();
  expect(writes()).toEqual([]);
});

it("异轮回执不能把本轮工作树标成已释放", async () => {
  await openList(url => url.endsWith("/release-worktree") ? { ...released, id: "different" } : undefined);
  fireEvent.click(await screen.findByRole("button", { name: "安全释放工作树" }));
  click("确认安全释放");
  expect(await screen.findByRole("alert")).toHaveTextContent("尚未收到本轮工作树已释放的回执");
  expect(screen.getByText("工作树 · 已保留")).toBeVisible();
});

const secondEndpoint = "/api/v1/projects/p/attempts/tree%2F2";
const firstTree = { id: attempt.id, name: "接口仓", repository_id: "p", worktree: attempt.worktree };
const secondTree = { id: "tree/2", name: "网页仓", repository_id: "b", worktree: attempt.worktree };
const pair = { ...attempt, repository_worktrees: [firstTree, secondTree] };
const secondReleased = { ...pair, repository_worktrees: [firstTree, { ...secondTree, worktree: released.worktree }] };

it("一轮两仓的审阅、补丁和三方策略只使用所选工作树，不重复首仓", async () => {
  const { writes } = await openList(url => {
    if (url === attempts) return { items: [pair] };
    if (url === secondEndpoint + "/worktree") return { ...preview, current_blocked: "源分支已前进", suggested_branch: "review/web" };
    if (url === secondEndpoint + "/worktree/file?revision=rev1&key=first") return { patch: "网页变更", partial: true };
    if (url === secondEndpoint + "/worktree/three-way?revision=rev1") return {
      state: "ready", version: "web-plan", branch: "master", paths: [],
    };
    if (url === secondEndpoint + "/apply-worktree") return { applied: true, branch: "master" };
  }, false, ["p", "b"]);
  const row = within(await screen.findByRole("article", { name: /第 1 轮.*网页仓/ }));
  expect(screen.getAllByRole("article")).toHaveLength(2);
  expect(row.getByText("网页仓 · 已保留")).toBeVisible();
  expect(screen.getByRole("article", { name: /第 1 轮.*接口仓/ })).toHaveTextContent("已保留");
  fireEvent.click(row.getByRole("button", { name: "查看本轮变更" }));
  await screen.findByText("网页变更");
  click("补丁");
  const download = screen.getByRole("link", { name: "导出 .patch" });
  expect(download).toHaveAttribute("href", secondEndpoint + "/worktree/patch?revision=rev1");
  expect(download).toHaveFocus();
  fireEvent.keyDown(download, { key: "Escape" });
  expect(button("补丁")).toHaveAttribute("aria-expanded", "false");
  expect(button("补丁")).toHaveFocus();
  expect(writes()).toEqual([]);
  click("选择合回方式");
  fireEvent.change(screen.getByLabelText("合入方式"), { target: { value: "three_way" } });
  await waitFor(() => expect(button("确认合回")).toBeEnabled());
  click("确认合回");
  await screen.findByText("已合回 master。");
  expect(writes()).toMatchObject([[secondEndpoint + "/apply-worktree", { body: { merge_version: "web-plan" } }]]);
});

it.each(["release-worktree", "worktree/discard"])("按目标树核对 %s 的整轮回执，重放时保留仓库和执行归属", async action => {
  const target = secondEndpoint + "/" + action;
  const responses = [
    { ...released, repository_worktrees: [{ ...firstTree, worktree: released.worktree }, secondTree] },
    { ...secondReleased, task_id: "other" },
    { ...secondReleased, repository_worktrees: [firstTree, { ...secondTree, repository_id: "other", worktree: released.worktree }] },
    secondReleased,
  ];
  const fetcher = vi.fn(async () => Response.json(responses.shift()));
  vi.stubGlobal("fetch", fetcher);
  try {
    await openList((url, method, options) => {
      if (url === attempts) return { items: [pair] };
      if (url === target) return method === "POST" ? apiRequest(url, options) : discard;
    }, false, ["p", "b"]);
    const row = within(await screen.findByRole("article", { name: /网页仓/ }));
    if (action === "release-worktree") {
      fireEvent.click(row.getByRole("button", { name: "安全释放工作树" }));
      fireEvent.click(row.getByRole("button", { name: "确认安全释放" }));
    } else {
      fireEvent.click(row.getByRole("button", { name: /丢弃工作树/ }));
      fireEvent.change(await screen.findByLabelText("确认文字"), { target: { value: discard.confirmation } });
      click("确认丢弃本轮工作树");
    }
    await waitFor(() => expect(fetcher).toHaveBeenCalledOnce());
    if (action === "worktree/discard") {
      const dialog = within(screen.getByRole("dialog", { name: "丢弃工作树" }));
      expect(await dialog.findByRole("alert")).toHaveTextContent("尚未收到本轮工作树已释放的回执");
      fireEvent.click(dialog.getByRole("button", { name: "取消" }));
    }
    await row.findByText(/本轮有写入尚未确认/);
    expect(row.getByText(/已保留/)).toBeVisible();
    expect(within(screen.getByRole("article", { name: /接口仓/ })).getByRole("button", { name: "安全释放工作树" })).toBeEnabled();
    const [saved] = pendingWrites();
    expect(saved.path).toBe(target);
    for (let i = 0; i < 2; i++) {
      await expect(apiRequest(target, saved)).rejects.toMatchObject({ status: 0 });
      expect(pendingWrites()).toEqual([saved]);
    }
    await expect(apiRequest(target, saved)).resolves.toEqual(secondReleased);
    expect(pendingWrites()).toHaveLength(0);
  } finally {
    vi.unstubAllGlobals();
    localStorage.removeItem("aw:v1:writes");
  }
});

it("释放回执只更新目标工作树，旧快照不重新启用已释放的首仓", async () => {
  const current = { ...released, repository_worktrees: [{ ...firstTree, worktree: released.worktree }, secondTree] };
  await openList(url => {
    if (url === attempts) return { items: [current] };
    if (url === secondEndpoint + "/release-worktree") return secondReleased;
  }, false, ["p", "b"]);
  fireEvent.click(await screen.findByRole("button", { name: "安全释放工作树" }));
  click("确认安全释放");
  expect(await screen.findByText("网页仓 · 已释放")).toBeVisible();
  expect(screen.getByText("接口仓 · 已释放")).toBeVisible();
  expect(screen.queryByRole("button", { name: "查看本轮变更" })).toBeNull();
});

it("未准备好的树不能显示为已释放，仓库与任务不符时拒绝操作", async () => {
  let valid = true;
  const { refresh } = await openList(url => {
    if (url === attempts) return { items: [{ ...pair, state: "running", repository_worktrees: [
      firstTree, { ...secondTree, repository_id: valid ? "b" : "foreign", worktree: null },
    ] }] };
  }, false, ["p", "b"]);
  expect(await screen.findByRole("article", { name: /网页仓/ })).toHaveTextContent("尚未创建");
  expect(screen.queryByText(/已释放/)).toBeNull();
  expect(screen.getByRole("article", { name: /接口仓/ })).toHaveTextContent("使用中");
  valid = false;
  refresh();
  await screen.findByText("执行记录与当前任务不符。");
  expect(screen.queryByText("查看本轮变更")).toBeNull();
});

it("合回收到异分支回执不会显示成功，也不发起第二次合回", async () => {
  const { writes } = await openReview(url => url.endsWith("/apply-worktree") ? { branch: "other", applied: true } : undefined);
  await screen.findByText("原始差异");
  click("选择合回方式");
  click("确认合回");
  const review = within(screen.getByRole("dialog", { name: "审阅工作树变更" }));
  expect(await review.findByRole("alert")).toHaveTextContent("尚未收到目标分支的最终合回回执");
  await review.findByText(/合回结果待核对/);
  expect(review.queryByText(/已合回/)).toBeNull();
  expect(review.queryByText("选择合回方式")).toBeNull();
  expect(writes()).toHaveLength(1);
  expect(writes()[0][1]).toMatchObject({ worktreeBranch: "master" });
});

it("原请求与丢弃范围不符时拒绝重放，禁用同一轮的释放操作", async () => {
  const path = endpoint + "/worktree/discard";
  const body = { revision: "other", confirmation: discard.confirmation };
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ path, method: "POST", body, key: "unconfirmed" }]));
  try {
    const { writes } = await openList(url => url === path ? { ...discard, pending: true } : undefined);
    expect(await screen.findByRole("button", { name: "安全释放工作树" })).toBeDisabled();
    click(/丢弃工作树/);
    await screen.findByText(/与本浏览器中的原请求不符/);
    expect(button("确认丢弃本轮工作树")).toBeDisabled();
    expect(screen.queryByLabelText("确认文字")).toBeNull();
    expect(writes()).toEqual([]);
  } finally {
    localStorage.removeItem("aw:v1:writes");
  }
});

it("缺少审阅版本时只能重新读取，不提供合回或补丁操作", async () => {
  const { writes } = await openReview(url => url === endpoint + "/worktree" ? { ...preview, revision: "" } : undefined);
  expect(await screen.findByRole("alert")).toHaveTextContent("工作树版本或文件列表不完整");
  expect(button("重新读取变更")).toBeEnabled();
  expect(screen.queryByText("导出 .patch")).toBeNull();
  expect(screen.queryByText("选择合回方式")).toBeNull();
  expect(writes()).toEqual([]);
});

it("旧合回缺目标时先读取服务端确认分支，再沿用原请求标识核对", async () => {
  const path = endpoint + "/apply-worktree";
  const body = { revision: "rev1", mode: "three_way", merge_version: "original-plan", message: "原提交", author };
  const original = { path, method: "POST" as const, body, key: "original-key" };
  localStorage.setItem("aw:v1:writes", JSON.stringify([original]));
  const replies = ["other", "master"];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json({ applied: true, branch: replies.shift() }));
  vi.stubGlobal("fetch", send);
  try {
    await expect(apiRequest(path, original)).rejects.toThrow("缺少原目标分支");
    expect(pendingWrites()).toEqual([original]);
    await openReview((url, method, options) => {
      if (url === endpoint + "/worktree") return {
        ...preview, branch: "refs/heads/master", files: null, apply_allowed: false, reconcile_needed: true,
      };
      if (method === "POST") return apiRequest(url, options);
    });
    await screen.findByText(/待核对目标分支/);
    expect(send).not.toHaveBeenCalled();
    click("核对并完成原合回");
    const dialog = within(screen.getByRole("dialog", { name: "审阅工作树变更" }));
    expect(await dialog.findByRole("alert")).toHaveTextContent("尚未收到目标分支的最终合回回执");
    expect(pendingWrites()).toEqual([{ ...original, worktreeBranch: "master" }]);
    fireEvent.click(await dialog.findByRole("button", { name: "核对并完成原合回" }));
    await dialog.findByText("已合回 master。");
    expect(pendingWrites()).toEqual([]);
    expect(send).toHaveBeenCalledTimes(2);
    for (const [url, init] of send.mock.calls) {
      expect(url).toBe(path);
      expect(new Headers(init.headers).get("Idempotency-Key")).toBe(original.key);
      expect(JSON.parse(String(init.body))).toEqual(body);
    }
  } finally {
    vi.unstubAllGlobals();
    localStorage.removeItem("aw:v1:writes");
  }
});

it.each([false, true])("原请求缺目标且尚无待对账标记时，按服务端分支恢复，已合回=%s", async applied => {
  const path = endpoint + "/apply-worktree";
  const body = { revision: "rev1", mode: "current", message: task.title, author };
  const original = { path, method: "POST", body, key: "legacy-key" };
  let readFailed = true;
  localStorage.setItem("aw:v1:writes", JSON.stringify([original]));
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json({ applied: true, branch: "master" }));
  vi.stubGlobal("fetch", send);
  try {
    await openReview((url, method, options) => {
      if (url === endpoint + "/worktree") return { ...preview, applied, apply_allowed: !applied, files: applied ? null : preview.files };
      if (url === file && readFailed) throw { status: 503 };
      if (method === "POST") return apiRequest(url, options);
    });
    if (!applied) {
      await screen.findByText(/文件差异读取失败/);
      expect(screen.queryByText("核对并完成原合回")).toBeNull();
      readFailed = false;
      click("重试读取文件差异");
    }
    expect(await screen.findByText(/原请求缺少目标分支记录/)).toHaveTextContent("可能继续写入 master");
    expect(send).not.toHaveBeenCalled();
    click("核对并完成原合回");
    await waitFor(() => expect(pendingWrites()).toEqual([]));
    expect(send).toHaveBeenCalledTimes(1);
    const [url, init] = send.mock.calls[0];
    expect(url).toBe(path);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(original.key);
    expect(JSON.parse(String(init.body))).toEqual(body);
  } finally {
    vi.unstubAllGlobals();
    localStorage.removeItem("aw:v1:writes");
  }
});

it("任务事件先于合回回执到达时不再请求已合回的文件差异", async () => {
  let finish: (() => void) | undefined;
  const invalidReads: string[] = [];
  const { refresh, writes } = await openReview(url => {
    if (url.endsWith("/apply-worktree")) return new Promise(resolve => {
      finish = () => resolve({ applied: true, branch: "review/fix" });
    });
    if (url === endpoint + "/worktree") return finish ?
      { ...preview, branch: "review/fix", applied: true, apply_allowed: false, files: null } :
      { ...preview, current_blocked: "源分支已前进", suggested_branch: "review/fix" };
    if (url === file && finish) {
      invalidReads.push(url);
      throw { status: 412 };
    }
  });
  await screen.findByText("原始差异");
  click("选择合回方式");
  click("确认合回");
  expect(writes()).toHaveLength(1);
  refresh();
  await screen.findByText("已合回 review/fix。");
  await act(async () => finish?.());
  expect(invalidReads).toEqual([]);
  expect(writes()).toHaveLength(1);
});

it("手动重新读取同一版本仍会请求文件差异，失败时不能合回", async () => {
  let unavailable = false;
  await openReview(url => {
    if (url === file && unavailable) throw { status: 503, problem: { message: "文件暂不可读" } };
  });
  await screen.findByText("原始差异");
  unavailable = true;
  click("重新读取变更");
  await screen.findByText(/文件差异读取失败.*文件暂不可读/);
  expect(button("选择合回方式")).toBeDisabled();
  unavailable = false;
  click("重试读取文件差异");
  await screen.findByText("原始差异");
  expect(button("选择合回方式")).toBeEnabled();
});

const originalID = secondTree.id;
const copied = { attempt_id: attempt.id, repository_id: "b", previous_tree_id: originalID, tree_id: "synced/1",
  target_commit: "b".repeat(40), revision: "first-sync", status: "current", worktree: attempt.worktree };
const nextCopy = { ...copied, previous_tree_id: copied.tree_id, tree_id: "synced/2", revision: "next-sync", target_commit: "c".repeat(40) };
const copyEndpoint = "/api/v1/projects/p/attempts/synced%2F1";

it("第二仓当前副本单独释放，历史副本和原稿仅可审阅、导出和清理", async () => {
  const owner = { ...pair, worktree_syncs: [{ ...copied, status: "superseded" }, nextCopy] };
  const target = "/api/v1/projects/p/attempts/synced%2F2/release-worktree";
  const { writes } = await openList(url => {
    if (url === attempts) return { items: [owner] };
    if (url === target) return { ...owner, worktree_syncs: [owner.worktree_syncs[0], { ...nextCopy, worktree: released.worktree }] };
    if (url.endsWith("/worktree")) return { ...preview, sync_preview: true };
    if (url.includes("/worktree/file?")) return { patch: "保留草稿", partial: true };
  }, false, ["p", "b"]);
  const current = within(await screen.findByRole("article", { name: /网页仓.*当前副本/ }));
  fireEvent.click(current.getByRole("button", { name: "安全释放工作树" }));
  click("确认安全释放");
  expect(await current.findByText("网页仓 · 当前副本 · 已释放")).toBeVisible();
  expect(current.queryByText("查看本轮变更")).toBeNull();
  for (const [name, url] of [[/网页仓.*原始副本/, secondEndpoint], [/网页仓.*历史副本/, copyEndpoint]] as const) {
    const row = within(screen.getByRole("article", { name }));
    expect(await row.findByRole("button", { name: "安全释放工作树" })).toBeEnabled();
    fireEvent.click(row.getByRole("button", { name: "查看本轮变更" }));
    await screen.findByText("保留草稿");
    expect(screen.queryByText("选择合回方式")).toBeNull();
    expect(screen.queryByText("预览同步")).toBeNull();
    click("补丁");
    expect(screen.getByRole("link", { name: "导出 .patch" })).toHaveAttribute("href", url + "/worktree/patch?revision=rev1");
    click("关闭审阅");
  }
  expect(writes()).toMatchObject([[target, { worktreeOwner: { id: attempt.id, repository_id: "b" } }]]);
});

it("待确认的副本只阻止所属仓库的写入，清理后才恢复上一个已确认副本", async () => {
  let pending = { ...nextCopy, status: "pending", revision: "" };
  const { refresh } = await openList(url => {
    if (url === attempts) return { items: [{ ...pair, worktree_syncs: [copied, pending] }] };
    if (url.endsWith("/worktree")) return { ...preview, sync_preview: true, revision: url.startsWith(copyEndpoint) ? copied.revision : preview.revision };
    if (url.includes("/worktree/file?")) return { patch: "保存的改动", partial: true };
  }, false, ["p", "b"]);
  const unconfirmed = within(await screen.findByRole("article", { name: /网页仓.*待确认副本/ }));
  expect(unconfirmed.getByRole("button", { name: /丢弃工作树/ })).toBeEnabled();
  expect(unconfirmed.queryByRole("button", { name: "查看本轮变更" })).toBeNull();
  expect(unconfirmed.queryByRole("button", { name: "GitHub 发布" })).toBeNull();
  expect(within(screen.getByRole("article", { name: /网页仓.*原始副本/ })).getByRole("button", { name: "查看本轮变更" })).toBeEnabled();
  const current = within(screen.getByRole("article", { name: /网页仓.*当前副本/ }));
  fireEvent.click(current.getByRole("button", { name: "查看本轮变更" }));
  await screen.findByText("保存的改动");
  expect(screen.queryByText("选择合回方式")).toBeNull();
  expect(screen.queryByText("预览同步")).toBeNull();
  click("关闭审阅");
  fireEvent.click(within(screen.getByRole("article", { name: /接口仓/ })).getByRole("button", { name: "查看本轮变更" }));
  await screen.findByText("保存的改动");
  expect(button("选择合回方式")).toBeEnabled();
  click("关闭审阅");
  pending = { ...pending, worktree: released.worktree };
  refresh();
  await unconfirmed.findByText(/已释放/);
  fireEvent.click(current.getByRole("button", { name: "查看本轮变更" }));
  await screen.findByText("保存的改动");
  expect(button("选择合回方式")).toBeEnabled();
});

it.each([
  [{ ...copied, attempt_id: "foreign" }],
  [{ ...copied, repository_id: "p" }],
  [{ ...copied, tree_id: firstTree.id }],
  [{ ...copied, previous_tree_id: firstTree.id }],
  [copied, nextCopy],
  [{ ...copied, status: "pending" }],
  [{ ...copied, status: "superseded" }],
])("同步清单归属、版本或状态不一致时禁止操作 %#", async (...worktree_syncs) => {
  await openList(url => url === attempts ? { items: [{ ...pair, worktree_syncs }] } : undefined, false, ["p", "b"]);
  await screen.findByText("执行记录与当前任务不符。");
  expect(screen.queryByText("查看本轮变更")).toBeNull();
});

it("工作树列表退场中重新选择工作树，每轮只读取一次，旧动画不会关闭新列表", async () => {
  let reads = 0;
  const { trigger, writes } = await openList(url => {
    if (url === attempts) reads++;
  });
  await screen.findByRole("button", { name: "查看本轮变更" });
  const list = screen.getByRole("dialog", { name: "任务工作树" });
  const finish = holdDialogExit(list);
  click("关闭任务工作树");
  expect(trigger).toHaveFocus();
  expect(list).toBeInTheDocument();
  fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("menuitem", { name: "工作树" }));
  await act(async () => finish());
  expect(await screen.findByRole("button", { name: "查看本轮变更" })).toBeEnabled();
  expect(screen.getAllByRole("dialog")).toHaveLength(1);
  expect(reads).toBe(2);
  expect(writes()).toEqual([]);
});
