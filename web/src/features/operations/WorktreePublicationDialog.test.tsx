import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { pendingWrites, request as apiRequest } from "../../api/client";
import type { Publication } from "../../api/publication";
import { stubDialogMethods } from "../../test/dialog";
import { writeDetails } from "../workspace/writeDetails";
import type { ApiRequest } from "./shared";

stubDialogMethods();
afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.removeItem("aw:v1:writes");
});

const scope = { project_id: "p", channel_id: "c" };
const task = { ...scope, id: "t", title: "修复导出", revision: 2, status: "completed", completed_attempt_id: "a/1" };
const attempt = { ...scope, id: "a/1", task_id: task.id, task_revision: task.revision, state: "succeeded",
  worktree: { state: "released" }, updated_at: "2026-12-20T12:00:00Z" };
const taskPath = "/api/v1/projects/p/channels/c/tasks/t";
const path = "/api/v1/projects/p/attempts/a%2F1/worktree/publication";
const head = "b".repeat(40);
const ready: Publication = {
  ...scope, task_id: task.id, task_revision: task.revision, attempt_id: attempt.id, revision: "sealed",
  repository_key: "root", repository: "owner/project", branch: "worktree/t", base: "main", title: task.title, head,
  status: "ready", can_merge: false, unresolved: 0, imported: 0, version: 0,
};
const pushed: Publication = { ...ready, status: "succeeded", action: "push", version: 2,
  remote_base: "a".repeat(40), remote_head: head, published_head: head, repository_id: "repo" };
const open: Publication = {
  ...pushed, action: "create", version: 4, pull_request: 42, pr_state: "OPEN", merge_method: "MERGE",
  ci: "SUCCESS", review: "APPROVED", merge_state: "CLEAN", can_merge: true,
};
const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const find = (name: string) => screen.findByRole("button", { name });
const publication = () => within(screen.getByRole("dialog", { name: "GitHub 发布" }));

const secondPath = "/api/v1/projects/p/attempts/b%2F2/worktree/publication";
const paired = { ...attempt, repository_worktrees: [
  { id: attempt.id, name: "接口仓", repository_id: "p", worktree: attempt.worktree },
  { id: "b/2", name: "网页仓", repository_id: "web", worktree: { state: "active" } },
] };

const syncID = "synced";
const syncedPath = "/api/v1/projects/p/attempts/" + syncID + "/worktree";
const syncedOwner = { ...paired, worktree_syncs: [{ attempt_id: attempt.id, repository_id: "web", tree_id: syncID, previous_tree_id: "b/2",
  target_commit: head, revision: "synced-seal", status: "current", worktree: { state: "active" } }] };

async function show(snapshot: Publication, preview: object = {}, readOnly = false, second = false,
  copy?: "当前副本" | "原始副本", changed: boolean | (() => boolean) = false) {
  const endpoint = copy === "当前副本" ? syncedPath + "/publication" : second ? secondPath : path;
  const request = vi.fn(async (url: string, options?: Parameters<ApiRequest>[1]) => {
    if (url === taskPath) return second ? { ...task, repository_ids: ["p", "web"] } : task;
    if (url === taskPath + "2") return { ...task, id: "t2", title: "另一任务" };
    if (url === taskPath + "/attempts?limit=100") return { items: [copy ? syncedOwner : second ? paired : attempt] };
    if (url === syncedPath + "?revision=synced-seal") {
      const hasChanges = typeof changed === "function" ? changed() : changed;
      return { branch: "main", revision: "synced-seal",
        files: hasChanges ? [{ key: "doc", path: "报告.txt", type: "modify" }] : [], apply_allowed: hasChanges, applied: false };
    }
    if (url === endpoint && options?.method === "POST") return apiRequest(url, options);
    if (url === endpoint) return snapshot;
    if (url.startsWith(endpoint + "?action=")) return { ...snapshot, preview: url.split("=")[1], confirmation: "temporary-grant", ...preview };
    return { items: [] };
  });
  const panel = (id: string, revision: number) => <OperationsPanel section="tasks" scope={scope} members={[]}
    focusedTask={id} revision={revision} request={request as ApiRequest} readOnly={readOnly} />;
  const { rerender } = render(panel("t", 1));
  fireEvent.click(await find("更多任务操作"));
  fireEvent.click(screen.getByRole("menuitem", { name: "工作树" }));
  await act(() => vi.dynamicImportSettled());
  expect(screen.getByRole("dialog", { name: "任务工作树" })).toBeVisible();
  const trigger = second ? within(await screen.findByRole("article", { name: new RegExp("网页仓.*" + (copy ?? "")) })).getByRole("button", { name: "GitHub 发布" }) :
    await find("GitHub 发布");
  expect(request.mock.calls.some(([url]) => url.startsWith(endpoint))).toBe(false);
  fireEvent.click(trigger);
  return {
    trigger, refresh: () => rerender(panel("t", 2)), switchTask: () => rerender(panel("t2", 3)),
    update: (record: Publication, plan: object) => { snapshot = record; preview = plan; },
    writes: () => request.mock.calls.filter(([, options]) => options?.method === "POST"),
  };
}

it("第二仓发布使用实际完成执行判定，预览、确认和导回均指向第二棵树", async () => {
  const web = { ...open, attempt_id: "b/2", repository: "owner/web", repository_key: "web" };
  const { writes, update } = await show(web, {}, false, true);
  const imported: Publication = { ...web, version: 6, imported: 1, action: "import" };
  vi.stubGlobal("fetch", async (_url: string, options: RequestInit) => {
    const value = JSON.parse(String(options.body)).action === "import" ? imported :
      { ...imported, action: "merge" as const, version: 8, pr_state: "MERGED" as const };
    update(value, {});
    return Response.json(value);
  });
  await publication().findByText("owner/web");
  click("导回未解决评论");
  await publication().findByText("已导回 1 条新评论。");
  await waitFor(() => expect(button("合并 PR")).toBeEnabled());
  click("合并 PR");
  await find("确认合并 PR");
  expect(writes()).toHaveLength(1);
  click("确认合并 PR");
  await publication().findByText(/已合并/);
  expect(writes()).toMatchObject([
    [secondPath, { body: { action: "import" } }],
    [secondPath, { body: { action: "merge", confirmation: "temporary-grant" } }],
  ]);
});

it("第二仓不能把首仓的发布回执当作同仓旧轮次继续操作", async () => {
  const { writes } = await show(open, {}, false, true);
  await publication().findByText(/发布记录与当前任务不符/);
  expect(publication().queryByRole("button", { name: "导回未解决评论" })).toBeNull();
  expect(writes()).toEqual([]);
});

it("已释放的工作树按需读取发布记录，取消、刷新和切换任务都撤销原确认", async () => {
  const { trigger, refresh, switchTask, writes } = await show(open);
  expect(await publication().findByRole("link", { name: "#42" })).toHaveAttribute("href", "https://github.com/owner/project/pull/42");
  click("合并 PR");
  await find("确认合并 PR");
  expect(button("取消")).toHaveFocus();
  click("取消");
  await waitFor(() => expect(button("合并 PR")).toHaveFocus());
  click("关闭 GitHub 发布");
  expect(trigger).toHaveFocus();
  fireEvent.click(trigger);
  fireEvent.click(await find("合并 PR"));
  await find("确认合并 PR");
  refresh();
  await find("合并 PR");
  expect(screen.queryByText("确认合并 PR")).toBeNull();
  await waitFor(() => expect(button("合并 PR")).toBeEnabled());
  click("合并 PR");
  await find("确认合并 PR");
  switchTask();
  expect(screen.queryByRole("dialog", { name: "GitHub 发布" })).toBeNull();
  expect(writes()).toEqual([]);
});

it("显示其他轮次的发布记录，推送确认必须改用本轮提交", async () => {
  const old = { ...open, attempt_id: "older", task_revision: 1, revision: "old" };
  const { writes } = await show(old, { ...open, head: "c".repeat(40), can_merge: false });
  await publication().findByText(/其他工作树的发布记录/);
  expect(screen.queryByText("合并 PR")).toBeNull();
  click("推送分支");
  await find("确认推送分支");
  expect(publication().getByText("c".repeat(40))).toBeVisible();
  expect(publication().getByText("远端提交")).toBeVisible();
  click("取消");
  expect(writes()).toEqual([]);
});

const followup = { ...open, parent: head, head: "c".repeat(40), can_merge: false };
const failedPush: Publication = { ...followup, version: 5, status: "failed", action: "push", message: "远端权限不足" };

it("续做推送失败、刷新仍失败时，核对父提交后只能用新预览再次确认", async () => {
  const old = { ...open, attempt_id: "older", task_revision: 1, revision: "old" };
  const { writes, update } = await show(old, followup);
  const responses: Publication[] = [
    failedPush,
    { ...failedPush, version: 6, action: "refresh", message: "远端任务分支与发布提交不一致" },
    { ...followup, version: 8, action: "push", published_head: followup.head, remote_head: followup.head },
  ];
  vi.stubGlobal("fetch", async () => {
    const result = responses.shift()!;
    update(result, { confirmation: "renewed-" + result.version });
    return Response.json(result);
  });
  fireEvent.click(await find("推送分支"));
  fireEvent.click(await find("确认推送分支"));
  await publication().findByText("推送分支 · 操作失败");
  expect(button("推送分支")).toBeEnabled();
  click("刷新 GitHub 状态");
  await publication().findByText("刷新 GitHub 状态 · 操作失败");
  click("推送分支");
  await find("确认推送分支");
  expect(publication().getByText(head)).toBeVisible();
  expect(publication().getByText(followup.head)).toBeVisible();
  expect(writes()).toHaveLength(2);
  click("确认推送分支");
  await publication().findByText("推送分支 · 已完成");
  expect(writes().map(([, options]) => options?.body)).toEqual([
    { action: "push", confirmation: "temporary-grant" }, { action: "refresh" }, { action: "push", confirmation: "renewed-6" },
  ]);
});

it.each<Partial<Publication>>([
  { parent: undefined }, { parent: "d".repeat(40) }, { remote_head: "d".repeat(40) }, { published_head: "d".repeat(40) },
  { head }, { status: "pending" }, { status: "uncertain" }, { pr_state: "MERGED" }, { pr_state: "CLOSED" },
])("续做未核对或基线不符时不提供重推 %j", async change => {
  const { writes } = await show({ ...failedPush, ...change });
  await find("刷新 GitHub 状态");
  expect(screen.queryByText("推送分支")).toBeNull();
  expect(writes()).toEqual([]);
});

it("重推预览更换父提交后不能确认", async () => {
  const { writes } = await show(failedPush, { parent: "d".repeat(40) });
  fireEvent.click(await find("推送分支"));
  await publication().findByRole("alert");
  expect(screen.queryByText("确认推送分支")).toBeNull();
  expect(writes()).toEqual([]);
});

it("前一次预检失败后换仓，保留记录版本也只能预览新推送", async () => {
  const { writes } = await show({ ...ready, version: 1, updated_at: "2026-12-20T12:00:00Z" });
  fireEvent.click(await find("推送分支"));
  await find("确认推送分支");
  click("取消");
  expect(screen.queryByText("上次更新")).toBeNull();
  expect(screen.queryByText("刷新 GitHub 状态")).toBeNull();
  expect(writes()).toEqual([]);
});

it.each([
  { repository: "owner/other" }, { repository_key: "other" }, { repository_id: "other" },
  { task_id: "other" }, { attempt_id: "other" }, { head: "c".repeat(40) }, { base: "next" },
  { preview: "push" }, { confirmation: "" }, { pull_request: 99 }, { can_merge: false }, { review: "CHANGES_REQUESTED" },
  { remote_base: "c".repeat(40) }, { merge_method: "SQUASH" },
])("预览范围或合并条件变化后不能确认 %j", async changed => {
  const { writes } = await show(open, changed);
  fireEvent.click(await find("合并 PR"));
  await publication().findByRole("alert");
  expect(screen.queryByText("确认合并 PR")).toBeNull();
  expect(writes()).toEqual([]);
});

it.each<Partial<Publication>>([
  { ci: "FAILURE" }, { review: "REVIEW_REQUIRED" }, { unresolved: 1 }, { remote_head: "d".repeat(40) },
  { status: "uncertain" }, { status: "pending" }, { pr_state: "MERGED" }, { can_merge: false },
])("未核对或无法合并时仅提供核对入口 %j", async changed => {
  await show({ ...open, ...changed });
  expect(await find("刷新 GitHub 状态")).toBeEnabled();
  expect(screen.queryByText("合并 PR")).toBeNull();
});

it("拒绝外部网址冒充仓库", async () => {
  await show({ ...open, repository: "owner/../redirect?to=example.invalid" });
  expect(await publication().findByRole("alert")).toHaveTextContent("发布记录与当前任务不符");
  expect(publication().queryByRole("link")).toBeNull();
  expect(screen.queryByText("合并 PR")).toBeNull();
});

it("只读时保留历史记录和可信链接", async () => {
  await show(open, {}, true);
  await publication().findByRole("link", { name: "#42" });
  expect(button("刷新 GitHub 状态")).toBeDisabled();
  expect(button("合并 PR")).toBeDisabled();
  expect(button("导回未解决评论")).toBeDisabled();
});

it("另一页面出现未确认的写入时，原合并确认立即失效", async () => {
  const { writes } = await show(open);
  fireEvent.click(await find("合并 PR"));
  await find("确认合并 PR");
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ path, method: "POST", body: { action: "merge" }, key: "other-tab" }]));
  act(() => { window.dispatchEvent(new Event("storage")); });
  await publication().findByText(/有操作尚未确认/);
  expect(screen.queryByText("确认合并 PR")).toBeNull();
  expect(screen.queryByText("合并 PR")).toBeNull();
  expect(button("刷新 GitHub 状态")).toBeEnabled();
  expect(writes()).toEqual([]);
});

it("导回评论只显示本次新增数量，不发送远端授权", async () => {
  const { writes } = await show(open);
  for (const imported of [2, 0]) {
    vi.stubGlobal("fetch", async () => Response.json({ ...open, action: "import", version: 5, imported }));
    await waitFor(() => expect(button("导回未解决评论")).toBeEnabled());
    click("导回未解决评论");
    await publication().findByText(new RegExp("已导回 " + imported + " 条新评论"));
  }
  expect(writes().map(([, options]) => options?.body)).toEqual([{ action: "import" }, { action: "import" }]);
});

it.each(["断线", "错仓回执"])("%s 后不保存确认凭据，不重发创建请求，只用刷新核对", async mode => {
  const fetch = vi.fn(async (_url: string, options: RequestInit) => {
    const body = JSON.parse(String(options.body));
    if (body.action === "refresh") return Response.json({ ...open, action: "refresh" });
    if (mode === "断线") throw new Error("offline");
    return Response.json({ ...open, repository: "owner/other" });
  });
  vi.stubGlobal("fetch", fetch);
  const { writes } = await show(pushed);
  fireEvent.click(await find("创建 PR"));
  fireEvent.click(await find("确认创建 PR"));
  await publication().findByText(/有操作尚未确认/);
  const [record] = pendingWrites();
  expect(record).toMatchObject({ path, method: "POST", body: { action: "create" } });
  expect(localStorage.getItem("aw:v1:writes")).not.toContain("temporary-grant");
  expect(writeDetails(record, {})).toMatchObject({ action: "创建 PR", blocked: expect.stringContaining("不重发") });
  expect(screen.queryByText("创建 PR")).toBeNull();
  await waitFor(() => expect(button("刷新 GitHub 状态")).toBeEnabled());
  click("刷新 GitHub 状态");
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(writes().map(([, options]) => options?.body)).toEqual([{ action: "create", confirmation: "temporary-grant" }, { action: "refresh" }]);
  expect(fetch).toHaveBeenCalledTimes(2);
});

it("后端返回失败时显示具体原因，不把 HTTP 成功当成发布成功", async () => {
  vi.stubGlobal("fetch", async () => Response.json({ ...ready, action: "push", version: 1, status: "failed", message: "无法核对 GitHub 状态" }));
  await show(ready);
  fireEvent.click(await find("推送分支"));
  fireEvent.click(await find("确认推送分支"));
  expect(await publication().findByRole("alert")).toHaveTextContent("无法核对 GitHub 状态");
  expect(publication().queryByText(/推送分支成功/)).toBeNull();
  expect(pendingWrites()).toEqual([]);
});

const previous = { ...pushed, attempt_id: "b/2", parent: "a".repeat(40), published_head_tree_id: syncID };
const previousPR = { ...previous, ...open, attempt_id: "b/2" };

it.each([
  [previous, "创建 PR", "create"],
  [previousPR, "合并 PR", "merge"],
] as const)("同步到已核对的分支头后沿用原发布，逐次确认%s %s", async (snapshot, name, action) => {
  const { writes, update } = await show(snapshot, {}, false, true, "当前副本");
  const result = { ...previousPR, published_head_tree_id: undefined, action, version: 9, pr_state: action === "merge" ? "MERGED" : "OPEN" } as const;
  vi.stubGlobal("fetch", async () => {
    update(result, {});
    return Response.json(result);
  });
  fireEvent.click(await find(name));
  await find("确认" + name);
  expect(writes()).toEqual([]);
  click("取消");
  click(name);
  fireEvent.click(await find("确认" + name));
  await publication().findByText(action === "merge" ? /已合并/ : /开放中/);
  expect(screen.queryByText("推送分支")).toBeNull();
  expect(writes()).toMatchObject([[syncedPath + "/publication", { body: { action, confirmation: "temporary-grant" } }]]);
  expect(pendingWrites()).toEqual([]);
});

it.each([
  { published_head_tree_id: undefined }, { published_head_tree_id: "other" }, { task_revision: 1 }, { attempt_id: "foreign" },
  { branch: "other" }, { status: "pending" }, { status: "failed" }, { repository_id: undefined },
  { remote_head: "d".repeat(40) }, { published_head: "d".repeat(40) }, { pr_state: "CLOSED" }, { pr_state: "MERGED" },
] as const)("同步树的原发布未核对时禁止新写入 %j", async invalid => {
  const { writes } = await show({ ...previousPR, ...invalid }, {}, false, true, "当前副本");
  await publication().findByText(/owner\/project|发布记录与当前任务不符/);
  for (const name of ["推送分支", "创建 PR", "合并 PR"]) expect(screen.queryByRole("button", { name })).toBeNull();
  expect(writes()).toEqual([]);
});

it.each([
  { published_head_tree_id: undefined }, { published_head_tree_id: "other" }, { attempt_id: syncID },
  { revision: "synced-seal" }, { parent: "d".repeat(40) }, { version: 6 }, { branch: "other" }, { task_revision: 1 },
  { status: "uncertain" }, { pull_request: 41 }, { repository_id: "other" }, { head: "d".repeat(40) },
])("同步后的操作预览与原发布不符时撤回确认 %j", async invalid => {
  const { writes } = await show(previousPR, invalid, false, true, "当前副本");
  fireEvent.click(await find("合并 PR"));
  await publication().findByRole("alert");
  expect(screen.queryByText("确认合并 PR")).toBeNull();
  expect(writes()).toEqual([]);
});

it("已被同步替代的原稿不能再次发布或合并", async () => {
  await show({ ...open, attempt_id: "b/2" }, {}, false, true, "原始副本");
  expect(await find("刷新 GitHub 状态")).toBeEnabled();
  expect(screen.queryByText("合并 PR")).toBeNull();
  expect(screen.queryByText("推送分支")).toBeNull();
});

it("核对同步变更失败时只重试读取，不触发发布", async () => {
  const changed = vi.fn().mockImplementationOnce(() => { throw { status: 503, problem: { message: "无法读取当前副本" } }; })
    .mockReturnValue(true);
  const { writes } = await show({ ...previousPR, published_head_tree_id: undefined }, {}, false, true, "当前副本", changed);
  const alert = await publication().findByRole("alert");
  expect(alert).toHaveTextContent("无法读取当前副本");
  expect(publication().queryByRole("button", { name: "推送分支" })).toBeNull();
  fireEvent.click(within(alert).getByRole("button", { name: "重试读取变更" }));
  expect(await find("推送分支")).toBeEnabled();
  expect(changed).toHaveBeenCalledTimes(2);
  expect(writes()).toEqual([]);
});

it("同步后还有新差异时，仅允许预览以原任务分支头为父提交的推送", async () => {
  const { writes } = await show({ ...previousPR, published_head_tree_id: undefined },
    { ...followup, attempt_id: syncID, revision: "synced-seal" }, false, true, "当前副本", true);
  fireEvent.click(await find("推送分支"));
  await find("确认推送分支");
  click("取消");
  expect(writes()).toEqual([]);
});
