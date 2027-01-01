import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { pendingWrites, request } from "../../api/client";
import { stubDialogMethods } from "../../test/dialog";
import { Journal } from "../workspace/Journal";

stubDialogMethods();

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.removeItem("aw:v1:writes");
});

const scope = { project_id: "p", channel_id: "c" };
const channel = "/api/v1/projects/p/channels/c";
const taskPath = channel + "/tasks/t";
const catalog = taskPath + "/attempts?limit=100";
const endpoint = "/api/v1/projects/p/attempts/";
const owner = "owner";
const original = "web/1";
const sync = "web/2";
const source = endpoint + encodeURIComponent(original) + "/worktree";
const target = endpoint + encodeURIComponent(sync) + "/worktree";
const task = { ...scope, id: "t", title: "修复导出", status: "completed", revision: 2, completed_attempt_id: owner };
const base = "a".repeat(40);
const head = "b".repeat(40);
const tree = { state: "active", base_commit: base };
const attempt = { ...scope, id: owner, task_id: "t", task_revision: 2, state: "succeeded", worktree: tree, updated_at: "2026-12-20T12:00:00Z" };
const repositories = [
  { id: owner, name: "接口仓", repository_id: "p", worktree: tree },
  { id: original, name: "网页仓", repository_id: "web", worktree: tree },
];
const review = { branch: "main", revision: "sealed", apply_allowed: false, applied: false, sync_preview: true,
  files: [{ key: "doc", path: "报告.txt", type: "modify" }] };
const plan = { state: "ready", branch: "main", version: "plan", base_commit: base, target_commit: head, sync_allowed: true, paths: [] };
const receipt = { attempt_id: owner, repository_id: "web", previous_tree_id: original, tree_id: sync, target_commit: head, revision: "new" };
const copy = { ...receipt, worktree: { ...tree, base_commit: head }, status: "current" };
const find = (name: string) => screen.findByRole("button", { name });
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
const dialog = () => within(screen.getByRole("dialog", { name: "审阅工作树变更" }));

async function openReview(options: { single?: boolean; failed?: boolean; plan?: object; reply?: (url: string) => unknown } = {}) {
  const root = options.single ? endpoint + owner + "/worktree" : source;
  const execution = { ...attempt, repository_worktrees: options.single ? undefined : repositories };
  const failed = { ...attempt, id: "interrupted", state: "not_started", worktree: undefined };
  const current = { ...task, repository_ids: options.single ? undefined : ["p", "web"],
    ...(options.failed ? { status: "failed", active_attempt_id: failed.id, completed_attempt_id: undefined } : {}) };
  const writes: { url: string; key: string | null; body: unknown }[] = [];
  const reads: string[] = [];
  const fixture = { copies: [] as object[], plan: { ...plan, ...options.plan } };
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (init.method === "POST") writes.push({ url, key: new Headers(init.headers).get("Idempotency-Key"), body: JSON.parse(String(init.body)) });
    else reads.push(url);
    const before = await options.reply?.(url);
    if (before instanceof Response) return before;
    if (before != null) return Response.json(before);
    if (url === taskPath) return Response.json(current);
    if (url === channel + "/task-graph") return Response.json({ nodes: [{ ...current, depends_on: [], editable: false }] });
    if (url === taskPath + "/restore") return Response.json({ ...task, status: "queued" });
    if (url === catalog) return Response.json({ items: [...(options.failed ? [failed] : []), { ...execution, worktree_syncs: fixture.copies }] });
    if (url === root) return Response.json(review);
    if (url === root + "/file?revision=sealed&key=doc") return Response.json({ patch: "原稿", partial: true });
    if (url === root + "/three-way?revision=sealed") return Response.json(fixture.plan);
    if (url === root + "/sync") {
      const result = options.single ? { ...receipt, repository_id: "p", previous_tree_id: owner } : receipt;
      fixture.copies = [{ ...copy, ...result }];
      return Response.json(result);
    }
    if (url === target) return Response.json({ ...review, revision: copy.revision, apply_allowed: true, sync_preview: false });
    if (url === target + "/file?revision=new&key=doc") return Response.json({ patch: "同步后的内容", partial: true });
    return Response.json({ items: [] });
  });
  const panel = (revision: number) => <OperationsPanel section="tasks" scope={scope} focusedTask={task.id}
    revision={revision} request={request} members={[]} />;
  const { rerender, unmount } = render(panel(1));
  fireEvent.click(await find("更多任务操作"));
  fireEvent.click(screen.getByRole("menuitem", { name: "工作树" }));
  await act(() => vi.dynamicImportSettled());
  const row = within(await screen.findByRole("article", { name: options.single ? /第 1 轮/ : /第 1 轮.*网页仓/ }));
  fireEvent.click(row.getByRole("button", { name: "查看本轮变更" }));
  await screen.findByText("原稿");
  return { fixture, writes, reads, refresh: () => rerender(panel(2)), unmount };
}

it.each([false, true])("合回受限仍可预览和确认同步，单仓路径为 %s", async single => {
  const { writes, reads } = await openReview({ single, plan: { state: single ? "unchanged" : "ready" } });
  expect(screen.queryByText("选择合回方式")).toBeNull();
  click("预览同步");
  const confirm = await find("确认同步");
  expect(writes).toHaveLength(0);
  expect(dialog().getByText(/保留.*副本/)).toBeVisible();
  expect(dialog().queryByText(/bbbbbbbbbb/)).toBeNull();
  expect(dialog().getByText(/源分支.*模型.*发布/)).toBeVisible();
  if (single) expect(dialog().getByText(/已包含/)).toBeVisible();
  fireEvent.click(confirm);
  const row = within(await screen.findByRole("article", { name: /当前副本/ }));
  expect(writes).toEqual([{ url: (single ? endpoint + owner + "/worktree" : source) + "/sync",
    key: expect.any(String), body: { revision: review.revision, merge_version: plan.version } }]);
  expect(pendingWrites()).toEqual([]);
  fireEvent.click(row.getByRole("button", { name: "查看本轮变更" }));
  expect(await screen.findByText("同步后的内容")).toBeVisible();
  expect(reads).toContain(target);
  expect(await find("选择合回方式")).toBeEnabled();
});

it("答复后中断的执行在原尝试同步，用户重试时提交失败尝试", async () => {
  const { writes } = await openReview({ failed: true });
  click("预览同步");
  fireEvent.click(await find("确认同步"));
  const row = await screen.findByRole("article", { name: /网页仓.*当前副本/ });
  expect(row).not.toHaveAccessibleName(/owner|bbbbbbbbbb/);
  expect(row).not.toHaveTextContent(/owner|bbbbbbbbbb/);
  expect(writes).toHaveLength(1);
  click("关闭任务工作树");
  click("任务依赖图");
  fireEvent.click(await find("重试任务"));
  await screen.findByText("已提交恢复请求");
  expect(writes).toMatchObject([
    { url: source + "/sync", body: { revision: "sealed", merge_version: "plan" } },
    { url: taskPath + "/restore", body: { active_attempt_id: "interrupted" } },
  ]);
});

it("取消预览和任务刷新均撤销确认，不采用迟到的旧计划", async () => {
  let reply: ((result: unknown) => void) | undefined;
  const { writes, refresh } = await openReview({ reply: url => {
    if (url.includes("/three-way?") && !reply) return new Promise(resolve => { reply = resolve; });
  } });
  click("预览同步");
  await screen.findByText(/正在预览/);
  expect(await find("返回审阅")).toHaveFocus();
  click("返回审阅");
  await waitFor(() => expect(screen.getByRole("button", { name: "预览同步" })).toHaveFocus());
  await act(async () => reply?.(plan));
  expect(screen.queryByText("确认同步")).toBeNull();
  click("预览同步");
  await find("确认同步");
  refresh();
  await find("预览同步");
  expect(screen.queryByText("确认同步")).toBeNull();
  expect(writes).toEqual([]);
});

it("取消同步预览只返回审阅，遮罩再关闭审阅", async () => {
  const { writes } = await openReview();
  click("预览同步");
  await find("确认同步");
  const review = screen.getByRole("dialog", { name: "审阅工作树变更" });
  fireEvent(review, new Event("cancel", { cancelable: true }));
  await waitFor(() => expect(screen.getByRole("button", { name: "预览同步" })).toHaveFocus());
  fireEvent.pointerDown(review);
  fireEvent.click(review, { detail: 1 });
  expect(screen.getByRole("dialog", { name: "任务工作树" })).toBeVisible();
  expect(screen.queryByRole("dialog", { name: "审阅工作树变更" })).toBeNull();
  expect(writes).toEqual([]);
});

it("显示冲突片段、计划版本和禁止原因，不允许确认同步", async () => {
  const { writes, reads } = await openReview({ plan: { state: "conflict", sync_allowed: false, sync_reason: "原工作树已保留",
    paths: [{ key: "conflict", path: "报告.txt", type: "content" }] },
    reply: url => url.includes("/three-way/diff?") ? { patch: "需要解决的内容", partial: true } : undefined });
  click("预览同步");
  await screen.findByText("需要解决的内容");
  expect(reads).toContain(source + "/three-way/diff?revision=sealed&version=plan&file=conflict");
  expect(dialog().getByText("原工作树已保留")).toBeVisible();
  expect(screen.queryByText("确认同步")).toBeNull();
  click("返回审阅");
  await screen.findByText("原稿");
  expect(writes).toEqual([]);
});

it.each([
  { sync_allowed: false }, { sync_allowed: undefined }, { version: "" }, { state: "dirty" },
  { state: "conflict" }, { branch: "other" }, { base_commit: head }, { target_commit: base }, { target_commit: "" },
])("计划缺少同步许可或与审阅版本不符时不可确认 %#", async invalid => {
  const { writes } = await openReview({ plan: invalid });
  click("预览同步");
  await screen.findByText(/无法核实同步条件/);
  expect(screen.queryByText("确认同步")).toBeNull();
  expect(writes).toEqual([]);
});

it.each(["串仓", "错误树", "断线", "待确认", "刷新失败"])("%s 后保留同一个请求，核实当前副本后才清除", async mode => {
  let first = true;
  let readFailed = false;
  const { fixture, writes, unmount } = await openReview({ reply: url => {
    if (mode === "刷新失败" && !first && !readFailed && url === catalog) {
      readFailed = true;
      return Response.json({ error: { code: "unavailable", message: "暂不可读" } }, { status: 503 });
    }
    if (url !== source + "/sync" || !first) return;
    first = false;
    fixture.copies = mode === "待确认" ? [{ ...copy, status: "pending", revision: "" }] : [copy];
    if (mode === "断线") throw new Error("offline");
    if (mode === "待确认") return Response.json({ error: { code: "conflict", message: "同步副本待确认" } }, { status: 409 });
    if (mode === "刷新失败") return receipt;
    return mode === "串仓" ? { ...receipt, repository_id: "p" } : { ...receipt, tree_id: "other" };
  } });
  click("预览同步");
  fireEvent.click(await find("确认同步"));
  await dialog().findByRole("alert");
  expect(screen.queryByText("确认同步")).toBeNull();
  expect(pendingWrites()).toHaveLength(1);
  click("关闭审阅");
  await screen.findByRole("article", { name: mode === "待确认" ? /网页仓.*待确认副本/ : /网页仓.*当前副本/ });
  expect(screen.queryByText("工作树已同步，原副本已保留。")).toBeNull();
  unmount();
  render(<Journal onRetry={vi.fn()} />);
  const journal = within(screen.getByRole("article", { name: /同步工作树/ }));
  expect(journal.getByText("仓库 网页仓")).toBeVisible();
  expect(journal.queryByText(/bbbbbbbbbb|web\/1/)).toBeNull();
  fireEvent.click(journal.getByRole("button", { name: "重试原请求" }));
  await screen.findByText("已收到同步工作树请求的回执。");
  expect(pendingWrites()).toEqual([]);
  expect(writes).toHaveLength(2);
  expect(writes[1]).toEqual(writes[0]);
});

it("计划过期且未创建副本时，保留原稿并重新预览新版本", async () => {
  let stale = true;
  const { fixture, writes } = await openReview({ reply: url => {
    if (url === source + "/sync" && stale) {
      stale = false;
      return Response.json({ error: { code: "conflict", message: "基线已发生变化" } }, { status: 409 });
    }
  } });
  click("预览同步");
  fireEvent.click(await find("确认同步"));
  await dialog().findByText(/基线已发生变化/);
  expect(screen.queryByText("确认同步")).toBeNull();
  expect(pendingWrites()).toEqual([]);
  fixture.plan.version = "rechecked";
  await waitFor(() => expect(dialog().getByRole("button", { name: "预览同步" })).toBeEnabled());
  click("预览同步");
  fireEvent.click(await find("确认同步"));
  await screen.findByRole("article", { name: /网页仓.*当前副本/ });
  expect(writes).toMatchObject([
    { url: source + "/sync", body: { revision: "sealed", merge_version: "plan" } },
    { url: source + "/sync", body: { revision: "sealed", merge_version: "rechecked" } },
  ]);
  expect(writes[1].key).not.toBe(writes[0].key);
});

it.each(["release-worktree", "worktree/discard"])("核对同步副本 %s 的执行归属和目标树，同键重放旧回执不覆盖其他副本", async action => {
  const released = { ...tree, state: "released" };
  const current = { ...attempt, repository_worktrees: repositories, worktree_syncs: [copy] };
  const done = { ...current, worktree_syncs: [{ ...copy, worktree: { ...copy.worktree, state: "released" } }] };
  const replies = [
    { ...current, repository_worktrees: [repositories[0], { ...repositories[1], worktree: released }] },
    { ...done, task_id: "other" },
    { ...done, worktree_syncs: [{ ...done.worktree_syncs[0], previous_tree_id: owner }] },
    done,
  ];
  const fetcher = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", fetcher);
  const path = endpoint + encodeURIComponent(sync) + "/" + action;
  await expect(request(path, { method: "POST", body: action === "release-worktree" ? null : { revision: "inventory", confirmation: "丢弃" },
    worktreeOwner: { ...scope, id: owner, task_id: task.id, task_revision: task.revision, repository_id: "web" } })).rejects.toMatchObject({ status: 0 });
  const [saved] = pendingWrites();
  for (let i = 0; i < 2; i++) {
    await expect(request(path, saved)).rejects.toMatchObject({ status: 0 });
    expect(pendingWrites()).toEqual([saved]);
  }
  await expect(request(path, saved)).resolves.toEqual(done);
  expect(pendingWrites()).toEqual([]);
  expect(fetcher.mock.calls.map(([, init]) => new Headers(init.headers).get("Idempotency-Key"))).toEqual(Array(4).fill(saved.key));
});

it("迟到的历史回执不能覆盖新副本，原键可以核销该次同步", async () => {
  const latest = { ...copy, tree_id: "web/3", previous_tree_id: sync, revision: "later", target_commit: "c".repeat(40),
    worktree: { ...tree, base_commit: "c".repeat(40) } };
  const { fixture, writes, unmount } = await openReview({ reply: url => {
    if (url !== source + "/sync") return;
    fixture.copies = [{ ...copy, status: "superseded" }, latest];
    return receipt;
  } });
  click("预览同步");
  fireEvent.click(await find("确认同步"));
  expect(await dialog().findByRole("alert")).toHaveTextContent("同步回执与原工作树不符");
  click("关闭审阅");
  const currentRow = await screen.findByRole("article", { name: /网页仓.*当前副本/ });
  expect(currentRow).not.toHaveAccessibleName(/cccccccccc/);
  expect(currentRow).not.toHaveTextContent(/cccccccccc/);
  const current = within(currentRow);
  expect(current.getByRole("button", { name: "安全释放工作树" })).toBeDisabled();
  const [saved] = pendingWrites();
  await expect(request(saved.path, { ...saved, body: { revision: "sealed", merge_version: "other" } })).rejects.toMatchObject({ status: 409 });
  await expect(request(saved.path, { ...saved, worktreeOwner: { ...saved.worktreeOwner!, repository_id: "p" } })).rejects.toMatchObject({ status: 409 });
  expect(writes).toHaveLength(1);
  unmount();
  await expect(request(saved.path, { ...saved, syncRepositoryName: "已改名" })).resolves.toEqual(receipt);
  expect(pendingWrites()).toEqual([]);
  expect(writes).toHaveLength(2);
  expect(writes[1]).toEqual(writes[0]);
});

it.each([true, false])("在途同步收到任务更新时不重读原树，成功=%s", async succeeded => {
  let finish: ((response?: Response) => void) | undefined;
  const { reads, writes, refresh } = await openReview({ reply: url => {
    if (url === source + "/sync") return new Promise<Response | undefined>(resolve => { finish = resolve; });
  } });
  const oldReads = () => reads.filter(url => url === source);
  click("预览同步");
  fireEvent.click(await find("确认同步"));
  expect(finish).toBeDefined();
  const pending = screen.getByRole("dialog", { name: "审阅工作树变更", busy: true });
  expect(within(pending).getByRole("button", { name: "关闭审阅" })).toBeDisabled();
  fireEvent(pending, new Event("cancel", { cancelable: true }));
  fireEvent.pointerDown(pending);
  fireEvent.click(pending, { detail: 1 });
  expect(pending).toBeVisible();
  await act(async () => refresh());
  expect(oldReads()).toHaveLength(1);
  expect(writes).toHaveLength(1);
  await act(async () => finish?.(succeeded ? undefined :
    Response.json({ error: { code: "unavailable", message: "尚未保存同步结果" } }, { status: 503 })));
  if (succeeded) {
    await screen.findByRole("article", { name: /网页仓.*当前副本/ });
    expect(screen.queryByRole("dialog", { name: "审阅工作树变更" })).toBeNull();
    expect(oldReads()).toHaveLength(1);
    expect(pendingWrites()).toEqual([]);
  } else {
    await dialog().findByText("尚未保存同步结果");
    await waitFor(() => expect(oldReads()).toHaveLength(2));
    await dialog().findByText("原稿");
    expect(pendingWrites()).toMatchObject([{ key: writes[0].key, path: source + "/sync", body: writes[0].body }]);
  }
});

const removedResult = "该请求的原始结果已随项目或频道永久删除";
it.each([
  ["not_found", removedResult, true],
  ["not_found", "未找到工作树", false],
  ["unavailable", removedResult, false],
] as const)("仅用同步请求的明确永久删除回执清理暂存记录 %s %s", async (code, message, removed) => {
  const originalWrite = { method: "POST", path: source + "/sync", key: "sync-origin", body: { revision: "sealed", merge_version: "plan" },
    worktreeOwner: { ...scope, id: owner, task_id: task.id, task_revision: task.revision, repository_id: "web",
      sync: { previous_tree_id: original, target_commit: head } } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([originalWrite]));
  vi.stubGlobal("fetch", async (url: string) => url === catalog ? Response.json({ items: removed ? [] : [attempt] }) :
    Response.json({ error: { code, message } }, { status: 404 }));
  render(<Journal onRetry={vi.fn()} />);
  click("重试原请求");
  expect(await screen.findByRole("alert")).toHaveTextContent(message);
  expect(pendingWrites()).toEqual(removed ? [] : [originalWrite]);
  if (removed) expect(screen.getByText("本浏览器暂无待确认的写入")).toBeVisible();
  else expect(screen.getByRole("button", { name: "重试原请求" })).toBeEnabled();
});

it("任务内只查原合回结果，异分支回执不清理，确认后不再次提交", async () => {
  const path = endpoint + owner + "/apply-worktree";
  const body = { revision: "sealed", mode: "new_branch", new_branch: "review/final" };
  const original = { method: "POST", key: "original", path, body };
  localStorage.setItem("aw:v1:writes", JSON.stringify([original]));
  const branches = ["other", "refs/heads/review/final"];
  const { writes } = await openReview({ single: true, reply: url =>
    url === path + "/receipt" ? { branch: branches.shift(), applied: true } : undefined });
  click("仅查看合回结果");
  expect(await dialog().findByRole("alert")).toHaveTextContent("尚未确认合回结果");
  expect(pendingWrites()).toEqual([original]);
  click("仅查看合回结果");
  expect(await dialog().findByText("已合回 review/final。")).toBeVisible();
  expect(pendingWrites()).toEqual([]);
  expect(writes).toEqual(Array(2).fill({ url: path + "/receipt", key: original.key, body }));
  expect(dialog().queryByRole("button", { name: "仅查看合回结果" })).toBeNull();
});
