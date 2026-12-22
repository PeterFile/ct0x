import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Attempt, Member, Scope, WorktreeDiscardPreview, WorktreeThreeWayPlan } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

stubDialogMethods();

const channelScope = { project_id: "project/A", channel_id: "channel" };
const scope: Scope = channelScope;
const project = "/api/v1/projects/project%2FA";
const channel = project + "/channels/channel";
const empty = { items: [], next_cursor: "" };
const created_at = "2026-12-02T00:00:00Z";
const member: Member = { ...channelScope, created_at, id: "worker", name: "研发成员", status: "active", join_kind: "manual" };
const worktreePatch = `diff --git a/server.go b/server.go
index 1111111..2222222 100644
--- a/server.go
+++ b/server.go
@@ -2 +2 @@
-first removed line
+first visible change
@@ -31 +31 @@
-second removed line
+second visible change
diff --git a/notes.txt b/notes.txt
index 1111111..2222222 100644
--- a/notes.txt
+++ b/notes.txt
@@ -1 +1 @@
-previous note
+updated note
`;

function stub(routes: Record<string, unknown | ((options?: Parameters<ApiRequest>[1]) => unknown)>) {
  return vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    const route = routes[(options?.method ?? "GET") + " " + path];
    if (!(Object.prototype.hasOwnProperty.call(routes, (options?.method ?? "GET") + " " + path))) throw new Error(path);
    return typeof route === "function" ? route(options) : route;
  });
}

type WorktreeFixture = { revision: string; patch: string };
const reviewerAuthor = { name: "仓库作者", email: "repo@example.invalid" };
const reviewDefaults = { commit_message: "修复导出", commit_author: reviewerAuthor, suggested_branch: "worktree/attempt" };

async function openWorktreeReview(
  preview: () => WorktreeFixture,
  apply: (options?: Parameters<ApiRequest>[1]) => unknown,
  mergeReads?: Record<string, unknown>,
) {
  const tasks = channel + "/tasks";
  const path = tasks + "/task";
  const endpoint = project + "/attempts/attempt";
  const task = { ...channelScope, id: "task", title: "修复导出", kind: "coding", status: "completed", revision: 3 };
  const attempt = { ...channelScope, id: "attempt", state: "succeeded", task_revision: 3,
    worktree: { state: "active", path: "/private/worktrees/hidden", base_commit: "hidden-base-commit" } };
  const paneRequest = stub({
    ["GET " + tasks]: { ...empty, items: [task] },
    ["GET " + path]: task,
    ["GET " + path + "/attempts"]: { ...empty, items: [attempt] },
    ["GET " + path + "/work-inputs"]: empty,
    ["POST " + endpoint + "/apply-worktree"]: apply,
    ...Object.fromEntries(Object.entries(mergeReads ?? {}).map(([path, result]) => ["GET " + endpoint + "/worktree/three-way" + path, result])),
  });
  const request = vi.fn(async (uri: string, options?: Parameters<ApiRequest>[1]) => {
    if (uri === endpoint + "/worktree") {
      const { patch, ...metadata } = preview();
      return { ...reviewDefaults, ...metadata, files: patch ? [
        { key: "server-key", path: "server.go", type: "modify" },
        { key: "notes-key", path: "notes.txt", type: "modify" },
      ] : [] };
    }
    if (uri.startsWith(endpoint + "/worktree/file?")) {
      const { revision, patch } = preview();
      if (uri === endpoint + `/worktree/file?revision=${revision}&key=server-key`) {
        return { patch: patch.slice(0, patch.indexOf("diff --git a/notes.txt")) };
      }
      if (uri === endpoint + `/worktree/file?revision=${revision}&key=notes-key`) {
        return { patch: patch.slice(patch.indexOf("diff --git a/notes.txt")) };
      }
    }
    return paneRequest(uri, options);
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[member]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "修复导出 · 已完成" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  fireEvent.click(await screen.findByText("执行记录与工作树"));
  fireEvent.click(await screen.findByRole("button", { name: "查看本轮变更" }));
  await act(() => vi.dynamicImportSettled());
  const dialog = within(await screen.findByRole("dialog", { name: "审阅工作树变更" }));
  return { request, endpoint, dialog };
}

const advancedPreview = {
  branch: "master", revision: "reviewed-revision", patch: worktreePatch, apply_allowed: true, applied: false,
  current_blocked: "源分支已前进。",
};
const readyMerge = {
  state: "ready", version: "merge-version-1", branch: "refs/heads/master", base_commit: "base", target_commit: "target", paths: [],
} satisfies WorktreeThreeWayPlan;
const mergeQuery = "?revision=reviewed-revision";

function previewThreeWay(dialog: ReturnType<typeof within>) {
  fireEvent.click(dialog.getByRole("button", { name: "选择合回方式" }));
  expect(dialog.getByLabelText("合入方式")).toHaveValue("new_branch");
  fireEvent.change(dialog.getByLabelText("合入方式"), { target: { value: "three_way" } });
}

const discardEndpoint = project + "/attempts/discard-attempt/worktree/discard";
const discardPreview: WorktreeDiscardPreview = {
  revision: "discard-revision-1", task_title: "修复导出", confirmation: "丢弃 修复导出", file_count: 3,
  paths: ["output/new.txt", ".cache/ignored.txt"],
};

function discardAttempt(state: Attempt["state"] = "succeeded"): Attempt {
  return {
    ...channelScope, id: "discard-attempt", task_id: "task", task_revision: 3, actor_id: member.id, state,
    worktree: { state: "active" }, created_at, updated_at: created_at,
  };
}

async function showDiscardAttempts(attempts: Attempt[], routes: Parameters<typeof stub>[0] = {}) {
  const tasks = channel + "/tasks";
  const path = tasks + "/task";
  const task = { ...channelScope, id: "task", title: "修复导出", kind: "coding", status: "completed", revision: 3 };
  const request = stub({
    ["GET " + tasks]: { ...empty, items: [task] },
    ["GET " + path]: task,
    ["GET " + path + "/attempts"]: () => ({ ...empty, items: attempts }),
    ["GET " + path + "/work-inputs"]: empty,
    ...routes,
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[member]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "修复导出 · 已完成" }));
  fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
  fireEvent.click(await screen.findByText("执行记录与工作树"));
  return request;
}

async function openDiscardDialog() {
  fireEvent.click(await screen.findByRole("button", { name: "丢弃工作树 · 先核对范围" }));
  await act(() => vi.dynamicImportSettled());
  return within(await screen.findByRole("dialog", { name: "丢弃工作树" }));
}

describe("工作树丢弃", () => {
  it.each([409, 412, 428])("范围失效 %s 必须先重读再核对新短语", async status => {
    let preview = discardPreview;
    const request = await showDiscardAttempts([discardAttempt()], {
      ["GET " + discardEndpoint]: () => preview,
      ["POST " + discardEndpoint]: () => {
        preview = { ...discardPreview, revision: "changed", confirmation: "新的确认文字", file_count: 0, paths: null };
        throw { status, problem: { message: "本轮文件有变化" } };
      },
    });
    const dialog = await openDiscardDialog();
    const input = await dialog.findByRole("textbox", { name: "确认文字" });
    const submit = dialog.getByRole("button", { name: "确认丢弃本轮工作树" });
    fireEvent.change(input, { target: { value: discardPreview.confirmation } });
    fireEvent.compositionStart(input);
    expect(submit).toBeDisabled();
    fireEvent.compositionEnd(input);
    fireEvent.keyDown(input, { key: "Enter" });
    expect(request.mock.calls.some(([, options]) => options?.method === "POST")).toBe(false);
    fireEvent.click(submit);
    expect(await dialog.findByRole("alert")).toHaveTextContent(/本轮文件有变化.*重新读取范围/);
    expect(input).toBeDisabled();
    fireEvent.click(dialog.getByRole("button", { name: "重新读取范围" }));
    const fresh = await dialog.findByRole("textbox", { name: "确认文字" });
    expect(fresh).toHaveValue("");
    expect(fresh).toHaveAccessibleDescription("逐字输入 新的确认文字");
    expect(dialog.getByRole("heading", { name: "待删除内容 · 共 0 项" })).toBeVisible();
    expect(dialog.getByText(/包括未跟踪和已忽略的内容/)).toBeVisible();
    fireEvent.change(fresh, { target: { value: discardPreview.confirmation } });
    expect(dialog.getByRole("button", { name: "确认丢弃本轮工作树" })).toBeDisabled();
  });

  it("待核对且无路径时不虚报空范围，异轮释放回执不能完成当前操作", async () => {
    await showDiscardAttempts([discardAttempt()], {
      ["GET " + discardEndpoint]: { ...discardPreview, file_count: 0, paths: [], pending: true },
      ["POST " + discardEndpoint]: { ...discardAttempt(), id: "unrelated", worktree: { state: "released" } },
    });
    const dialog = await openDiscardDialog();
    const input = await dialog.findByRole("textbox", { name: "确认文字" });
    expect(dialog.getByText(/上次丢弃仍待核对/)).toBeVisible();
    expect(dialog.queryByRole("region", { name: "待删除内容" })).toBeNull();
    fireEvent.change(input, { target: { value: discardPreview.confirmation } });
    fireEvent.click(dialog.getByRole("button", { name: "确认丢弃本轮工作树" }));
    expect(await dialog.findByRole("alert")).toHaveTextContent(/尚未收到本轮工作树已释放的回执/);
    expect(input).toBeDisabled();
    expect(screen.queryByText(/本轮工作树已丢弃/)).toBeNull();
  });

  it("预览目标和当前任务不同时保留关闭和重读路径", async () => {
    await showDiscardAttempts([discardAttempt()], {
      ["GET " + discardEndpoint]: { ...discardPreview, task_title: "其他任务" },
    });
    const dialog = await openDiscardDialog();
    expect(await dialog.findByRole("alert")).toHaveTextContent("任务或删除范围不完整");
    expect(dialog.queryByRole("textbox")).toBeNull();
    expect(dialog.getByRole("button", { name: "确认丢弃本轮工作树" })).toBeDisabled();
    expect(dialog.getByRole("button", { name: "重新读取范围" })).toBeEnabled();
    expect(dialog.getByRole("button", { name: "关闭丢弃确认" })).toBeEnabled();
  });

  it("同版本同时间的执行按轮次区分，只释放选中的已完成工作树", async () => {
    const done = { ...discardAttempt(), id: "done-suffix" };
    const unknown = { ...discardAttempt("unknown"), id: "live-suffix" };
    const endpoint = project + "/attempts/done-suffix/release-worktree";
    const request = await showDiscardAttempts([done, unknown], {
      ["POST " + endpoint]: { ...done, worktree: { state: "released" } },
    });
    const card = within(await screen.findByRole("article", { name: "执行 done-suffix · 已完成" }));
    const live = within(screen.getByRole("article", { name: "执行 live-suffix · 结果未知" }));
    expect(card.getByText("任务版本 3")).toBeVisible();
    expect(card.getByText("立即申请，检查通过后移除")).toBeVisible();
    expect(live.getByRole("button", { name: "查看本轮变更" })).toBeVisible();
    expect(live.queryByRole("button", { name: /释放|丢弃|取消/ })).toBeNull();
    fireEvent.click(card.getByRole("button", { name: "安全释放工作树" }));
    expect(await card.findByText("工作树 · 已释放")).toBeVisible();
    expect(card.queryByRole("button", { name: /释放|丢弃|查看/ })).toBeNull();
    expect(live.getByText("工作树 · 使用中")).toBeVisible();
    expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toEqual([
      [endpoint, { method: "POST", body: null }],
    ]);
  });

  it.each(["cancel_requested", "aborted"] as const)("取消仅操作本轮，按实际 %s 回执说明阶段", async state => {
    const current = discardAttempt("starting");
    const endpoint = project + "/attempts/discard-attempt/cancel";
    const request = await showDiscardAttempts([current], {
      ["POST " + endpoint]: { ...current, state, cancel_requested_at: created_at },
    });
    fireEvent.click(await screen.findByRole("button", { name: "请求取消本轮执行" }));
    expect(await screen.findByText(state === "aborted" ? "任务版本 3 · 本轮已终止。" : "任务版本 3 · 本轮取消请求已提交，等待执行终态回执。")).toBeVisible();
    expect(screen.queryByRole("button", { name: "请求取消本轮执行" })).toBeNull();
    expect(screen.getByText(/请求取消于/)).toBeVisible();
    expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toEqual([
      [endpoint, { method: "POST", body: null }],
    ]);
  });

  it("保护正在执行、等待取消和结果未知的工作树", async () => {
    const states = ["starting", "running", "cancel_requested", "unknown"] as const;
    const attempts = states.map(state => ({ ...discardAttempt(state), id: state }));
    const request = await showDiscardAttempts(attempts);

    expect(await screen.findAllByRole("button", { name: "查看本轮变更" })).toHaveLength(states.length);
    expect(screen.queryByRole("button", { name: "丢弃工作树 · 先核对范围" })).toBeNull();
    expect(request.mock.calls.some(([path]) => path.endsWith("/worktree/discard"))).toBe(false);
  });

  it("显示丢弃范围，收到确切的确认文字和释放回执才完成", async () => {
    const attempts = [discardAttempt()];
    const request = await showDiscardAttempts(attempts, {
      ["GET " + discardEndpoint]: discardPreview,
      ["POST " + discardEndpoint]: () => {
        const released = { ...attempts[0], worktree: { state: "released" as const } };
        attempts[0] = released;
        return released;
      },
    });
    const dialog = await openDiscardDialog();

    expect(await dialog.findByText("output/new.txt")).toBeVisible();
    expect(dialog.getByText(".cache/ignored.txt")).toBeVisible();
    expect(dialog.getByRole("heading", { name: "待删除内容 · 共 3 项 · 仅预览 2 项" })).toBeVisible();
    expect(dialog.queryByText(discardPreview.revision)).toBeNull();
    expect(dialog.queryByText(attempts[0].id)).toBeNull();
    const confirmation = dialog.getByRole("textbox", { name: "确认文字" });
    const submit = dialog.getByRole("button", { name: "确认丢弃本轮工作树" });
    expect(submit).toBeDisabled();
    fireEvent.change(confirmation, { target: { value: discardPreview.confirmation + " " } });
    fireEvent.click(submit);
    expect(submit).toBeDisabled();
    expect(request.mock.calls.some(([, options]) => options?.method === "POST")).toBe(false);

    fireEvent.change(confirmation, { target: { value: discardPreview.confirmation } });
    fireEvent.click(submit);
    expect(await screen.findByText(/修复导出.*更新于.*本轮工作树已丢弃。/)).toBeVisible();
    expect(request).toHaveBeenCalledWith(discardEndpoint, {
      method: "POST", body: { revision: discardPreview.revision, confirmation: discardPreview.confirmation },
    });
    expect(await screen.findByText("工作树 · 已释放")).toBeVisible();
    expect(screen.queryByRole("dialog", { name: "丢弃工作树" })).toBeNull();
  });

  it("收到范围变更后要求重新阅读并输入确认文字", async () => {
    let preview = discardPreview;
    const request = await showDiscardAttempts([discardAttempt()], {
      ["GET " + discardEndpoint]: () => preview,
      ["POST " + discardEndpoint]: () => {
        preview = { ...preview, revision: "discard-revision-2", paths: ["new-file.txt"], file_count: 1 };
        throw { status: 409, problem: { message: "工作树内容已变化，请重新读取范围。" } };
      },
    });
    const dialog = await openDiscardDialog();
    await dialog.findByText("output/new.txt");
    fireEvent.change(dialog.getByRole("textbox", { name: "确认文字" }), { target: { value: discardPreview.confirmation } });
    fireEvent.click(dialog.getByRole("button", { name: "确认丢弃本轮工作树" }));

    expect(await dialog.findByRole("alert")).toHaveTextContent("工作树内容已变化，请重新读取范围。");
    expect(dialog.getByRole("button", { name: "确认丢弃本轮工作树" })).toBeDisabled();
    fireEvent.click(dialog.getByRole("button", { name: "重新读取范围" }));
    expect(await dialog.findByText("new-file.txt")).toBeVisible();
    const confirmation = dialog.getByRole("textbox", { name: "确认文字" });
    expect(confirmation).toHaveValue("");
    expect(dialog.getByRole("button", { name: "确认丢弃本轮工作树" })).toBeDisabled();

    fireEvent.change(confirmation, { target: { value: discardPreview.confirmation } });
    fireEvent.click(dialog.getByRole("button", { name: "确认丢弃本轮工作树" }));
    await waitFor(() => expect(request).toHaveBeenCalledWith(discardEndpoint, {
      method: "POST", body: { revision: "discard-revision-2", confirmation: discardPreview.confirmation },
    }));
  });
});
describe("运维面板出站请求", () => {
  it("上一轮失败后可为编码任务重新启动执行", async () => {
    const tasks = channel + "/tasks";
    const path = tasks + "/task";
    const task = { ...channelScope, id: "task", title: "修复导出", kind: "coding", status: "failed", revision: 3, active_attempt_id: "previous", startable: true };
    const request = stub({
      ["GET " + tasks]: { ...empty, items: [task] },
      ["GET " + path]: task,
      ["GET " + path + "/attempts"]: { ...empty, items: [{ id: "previous", state: "failed" }] },
      ["GET " + path + "/work-inputs"]: empty,
      ["POST " + path + "/attempts"]: { ...channelScope, id: "attempt-new", task_id: "task", state: "starting" },
    });
    const onClose = vi.fn();
    render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[member]} request={request as ApiRequest} onClose={onClose} />);
    fireEvent.click(await screen.findByRole("button", { name: "修复导出 · 执行失败" }));
    fireEvent.click(await screen.findByRole("button", { name: "任务管理" }));
    fireEvent.click(await screen.findByText("执行记录与工作树"));
    expect(screen.queryByLabelText("使用 Git 工作树")).toBeNull();
    expect(screen.queryByLabelText("基础提交")).toBeNull();
    fireEvent.click(await screen.findByRole("button", { name: "重试执行" }));
    await waitFor(() => expect(screen.getByText("执行记录与工作树").closest("details")).not.toHaveAttribute("open"));
    expect(screen.queryByText("执行状态：正在启动。")).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent("“修复导出”已发起新一轮执行。");
    expect(request).toHaveBeenCalledWith(path + "/attempts", {
      method: "POST", body: {},
    });
    fireEvent.click(screen.getByRole("button", { name: "关闭任务" }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(request.mock.calls.some(([endpoint]) => endpoint.endsWith("/cancel"))).toBe(false);
  });

  it("在完整审阅界面展示多文件和多段差异，并提交实际确认的版本", async () => {
    const confirmation = { revision: "opaque-preview-1", mode: "current", new_branch: undefined, message: "修复导出", author: reviewerAuthor };
    const preview = { branch: "master", ...confirmation, patch: worktreePatch, apply_allowed: true, applied: false };
    const { request, endpoint, dialog } = await openWorktreeReview(() => preview, () => {
      preview.applied = true;
      return { branch: "master", applied: true };
    });
    await dialog.findByText("first visible change");
    expect(dialog.getByText("second visible change")).toBeVisible();
    expect(dialog.getByText("原行 2 · 新行 2")).toBeVisible();
    expect(dialog.getByText("原行 31 · 新行 31")).toBeVisible();
    expect(screen.queryByText("/private/worktrees/hidden")).toBeNull();
    expect(screen.queryByText("hidden-base-commit")).toBeNull();
    expect(dialog.queryByText(confirmation.revision)).toBeNull();
    expect(request.mock.calls.some(([path]) => path.includes("key=notes-key"))).toBe(false);
    fireEvent.click(dialog.getByRole("button", { name: /notes\.txt/ }));
    expect(await dialog.findByText("updated note")).toBeVisible();
    expect(dialog.getByRole("link", { name: "导出 .patch" })).toHaveAttribute("href", endpoint + "/worktree/patch?revision=opaque-preview-1");
    const fileReads = () => request.mock.calls.filter(([path]) => path.includes("/worktree/file?")).length;
    const readsBeforeApply = fileReads();

    fireEvent.click(dialog.getByRole("button", { name: "选择合回方式" }));
    expect(request.mock.calls.some(([path]) => path.endsWith("/apply-worktree"))).toBe(false);
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("已合回 master。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint + "/apply-worktree", { method: "POST", body: confirmation });
    expect(fileReads()).toBe(readsBeforeApply);
    expect(dialog.queryByRole("button", { name: "确认合回" })).toBeNull();
  });

  it("刷新失败时保留选中的旧差异并停用版本操作，重新读取后仍核对同一文件", async () => {
    let unavailable = false;
    const preview = { ...advancedPreview };
    const { dialog, endpoint } = await openWorktreeReview(() => {
      if (unavailable) throw { status: 503, problem: { message: "当前执行不可用。" } };
      return preview;
    }, vi.fn());
    expect(await dialog.findByText("修复导出")).toBeVisible();
    fireEvent.click(await dialog.findByRole("button", { name: /notes\.txt/ }));
    await dialog.findByText("updated note");
    unavailable = true;
    fireEvent.click(dialog.getByRole("button", { name: "重新读取变更" }));
    expect(await dialog.findByRole("alert")).toHaveTextContent("变更更新失败，仍显示上次预览：当前执行不可用。");
    expect(dialog.getByText("updated note")).toBeVisible();
    expect(dialog.queryByRole("button", { name: "选择合回方式" })).toBeNull();
    expect(dialog.queryByRole("button", { name: "复制补丁" })).toBeNull();
    expect(dialog.queryByRole("link", { name: "导出 .patch" })).toBeNull();
    unavailable = false;
    preview.revision = "fresh";
    preview.patch = worktreePatch.replace("updated note", "current note");
    fireEvent.click(dialog.getByRole("button", { name: "重新读取变更" }));
    expect(await dialog.findByText("current note")).toBeVisible();
    expect(dialog.getByRole("button", { name: /notes\.txt/ })).toHaveAttribute("aria-pressed", "true");
    expect(dialog.getByRole("link", { name: "导出 .patch" })).toHaveAttribute("href", endpoint + "/worktree/patch?revision=fresh");
  });

  it("合回条件冲突后重新读差异并要求用户重新确认", async () => {
    const preview = { branch: "master", revision: "previous-preview", patch: worktreePatch, apply_allowed: true, applied: false };
    const { request, endpoint, dialog } = await openWorktreeReview(() => ({ ...preview }), options => {
      if ((options?.body as { revision: string }).revision === "previous-preview") {
        preview.revision = "updated-preview";
        preview.patch = worktreePatch.replace("first visible change", "newly reviewed change");
        throw { status: 409 };
      }
      preview.applied = true;
      return { branch: "master", applied: true };
    });
    await dialog.findByText("first visible change");
    fireEvent.click(dialog.getByRole("button", { name: "选择合回方式" }));
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("合回条件已变化。请重新核对当前变更。")).toBeVisible();
    expect(await dialog.findByText("newly reviewed change")).toBeVisible();
    expect(dialog.queryByRole("button", { name: "确认合回" })).toBeNull();
    fireEvent.click(dialog.getByRole("button", { name: "选择合回方式" }));
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("已合回 master。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint + "/apply-worktree", {
      method: "POST", body: { revision: "updated-preview", mode: "current", new_branch: undefined, message: "修复导出", author: reviewerAuthor },
    });
  });

  it("返回审阅保留填写项，版本变化撤回确认，重新选择后才允许新版本合回", async () => {
    const preview = { ...advancedPreview, current_blocked: "" };
    const apply = vi.fn(() => ({ applied: true, branch: "changed" }));
    const { dialog } = await openWorktreeReview(() => ({ ...preview }), apply);
    const begin = () => fireEvent.click(dialog.getByRole("button", { name: "选择合回方式" }));
    await dialog.findByText("first visible change");
    begin();
    for (const name of ["提交作者", "作者邮箱", "提交说明"]) expect(dialog.getByLabelText(name)).toBeRequired();
    fireEvent.change(dialog.getByLabelText("提交作者"), { target: { value: "修订作者" } });
    fireEvent.change(dialog.getByLabelText("作者邮箱"), { target: { value: "  " } });
    expect(dialog.getByRole("button", { name: "确认合回" })).toBeDisabled();
    expect(dialog.getByText("请填写作者邮箱")).toBeVisible();
    fireEvent.click(dialog.getByRole("button", { name: "返回审阅" }));
    expect(dialog.getByText(/填写内容保留到关窗/)).toBeVisible();
    begin();
    expect(dialog.getByLabelText("提交作者")).toHaveValue("修订作者");
    preview.revision = "new-version";
    preview.branch = "changed";
    fireEvent.click(dialog.getByRole("button", { name: "重新读取变更" }));
    await dialog.findByText(/原确认已失效/);
    expect(dialog.queryByRole("button", { name: "确认合回" })).toBeNull();
    expect(apply).not.toHaveBeenCalled();
    begin();
    expect(dialog.getByLabelText("提交作者")).toHaveValue("修订作者");
    fireEvent.change(dialog.getByLabelText("作者邮箱"), { target: { value: "new@example.invalid" } });
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("已合回 changed。")).toBeVisible();
    expect(apply).toHaveBeenCalledExactlyOnceWith({ method: "POST", body: {
      revision: "new-version", mode: "current", new_branch: undefined, message: "修复导出",
      author: { name: "修订作者", email: "new@example.invalid" },
    } });
  });

  it.each([{ branch: "other" }, { version: "" }])("三方就绪仍需有效版本和同一分支 %o", async invalid => {
    const apply = vi.fn();
    const { dialog } = await openWorktreeReview(() => advancedPreview, apply, { [mergeQuery]: { ...readyMerge, ...invalid } });
    await dialog.findByText(advancedPreview.current_blocked);
    previewThreeWay(dialog);
    expect(await dialog.findByRole("alert")).toHaveTextContent("目标分支或合并版本不符");
    const restriction = dialog.getByText("直接合回当前分支的限制");
    expect(dialog.getByText(advancedPreview.current_blocked)).not.toBeVisible();
    fireEvent.click(restriction);
    expect(dialog.getByText(advancedPreview.current_blocked)).toBeVisible();
    expect(dialog.queryByLabelText("提交说明")).toBeNull();
    expect(dialog.getByRole("button", { name: "确认合回" })).toBeDisabled();
    expect(apply).not.toHaveBeenCalled();
  });

  it("无有效版本先重读，缺少最终分支名不猜为原目标", async () => {
    const preview = { ...advancedPreview, reconcile_needed: true, revision: "", branch: "pending/target", patch: "" };
    const apply = vi.fn(() => ({ applied: true }));
    const { dialog } = await openWorktreeReview(() => ({ ...preview }), apply);
    expect(await dialog.findByText(/缺少已确认版本/)).toBeVisible();
    expect(dialog.getByText(/待核对目标分支/)).toHaveTextContent("pending/target");
    expect(dialog.queryByRole("button", { name: "核对并完成原合回" })).toBeNull();
    preview.revision = "prior-version";
    fireEvent.click(dialog.getByRole("button", { name: "重新读取变更" }));
    const button = await dialog.findByRole("button", { name: "核对并完成原合回" });
    expect(dialog.getByText(/可能继续写入/)).toBeVisible();
    expect(apply).not.toHaveBeenCalled();
    fireEvent.click(button);
    expect(await dialog.findByText("已合回 目标分支。")).toBeVisible();
    expect(dialog.queryByText("pending/target")).toBeNull();
    expect(apply).toHaveBeenCalledExactlyOnceWith({ method: "POST", body: { revision: preview.revision } });
  });

  it("源分支变化后推荐新分支并发送编辑后的作者和提交说明", async () => {
    const preview = {
      branch: "master", revision: "reviewed-revision", patch: worktreePatch, apply_allowed: true, applied: false,
      current_blocked: "源分支或当前检出版本已变化，可以合入新分支。",
    };
    const { request, endpoint, dialog } = await openWorktreeReview(() => preview, () => {
      preview.applied = true;
      return { branch: "reviewed/fix", applied: true };
    });
    await dialog.findByText("first visible change");
    fireEvent.click(dialog.getByRole("button", { name: "选择合回方式" }));
    expect(dialog.getByLabelText("合入方式")).toHaveValue("new_branch");
    expect(dialog.getByLabelText("提交作者")).toHaveValue("仓库作者");
    expect(dialog.getByLabelText("提交说明")).toHaveValue("修复导出");
    fireEvent.change(dialog.getByLabelText("新分支名称"), { target: { value: "reviewed/fix" } });
    fireEvent.change(dialog.getByLabelText("提交作者"), { target: { value: "修复作者" } });
    fireEvent.change(dialog.getByLabelText("作者邮箱"), { target: { value: "author@example.invalid" } });
    fireEvent.change(dialog.getByLabelText("提交说明"), { target: { value: "复核后的修复" } });
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("已合回 reviewed/fix。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint + "/apply-worktree", { method: "POST", body: {
      revision: "reviewed-revision", mode: "new_branch", new_branch: "reviewed/fix", message: "复核后的修复",
      author: { name: "修复作者", email: "author@example.invalid" },
    } });
  });

  it("按审阅版本预演三方合并，将可合并计划和编辑后的说明一并提交", async () => {
    const preview = { ...advancedPreview };
    const { request, endpoint, dialog } = await openWorktreeReview(() => preview, () => {
      preview.applied = true;
      return { branch: "master", applied: true };
    }, { [mergeQuery]: readyMerge });
    await dialog.findByText(advancedPreview.current_blocked);
    expect(request.mock.calls.some(([path]) => path.includes("/three-way"))).toBe(false);
    previewThreeWay(dialog);
    const confirm = dialog.getByRole("button", { name: "确认合回" });
    expect(confirm).toBeDisabled();
    expect(await dialog.findByText(/可合入.*仍需确认/)).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint + "/worktree/three-way" + mergeQuery, { signal: expect.any(AbortSignal) });
    expect(request.mock.calls.some(([path]) => path.endsWith("/apply-worktree"))).toBe(false);
    fireEvent.change(dialog.getByLabelText("提交说明"), { target: { value: "合并后的说明" } });
    fireEvent.click(confirm);
    expect(await dialog.findByText("已合回 master。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint + "/apply-worktree", { method: "POST", body: {
      revision: "reviewed-revision", mode: "three_way", merge_version: "merge-version-1", new_branch: undefined,
      message: "合并后的说明", author: reviewerAuthor,
    } });
  });

  it("按需加载及翻阅冲突片段，保留合入新分支和补丁导出", async () => {
    function conflictPatch(line: number, text: string) {
      return `diff --git a/server.go b/server.go\nindex 1111111..2222222 100644\n--- a/server.go\n+++ b/server.go\n@@ -${line} +${line},3 @@\n existing line\n+<<<<<<< 目标分支\n+${text}\n`;
    }
    const paths = [
      { key: "source-key", path: "server.go", type: "content" },
      { key: "asset-key", path: "image.bin", type: "binary" },
    ];
    const apply = vi.fn(() => ({ branch: "worktree/attempt", applied: true }));
    const conflictPath = "/diff?revision=reviewed-revision&version=merge-version-1&file=";
    const { dialog, request, endpoint } = await openWorktreeReview(() => advancedPreview, apply, {
      [mergeQuery]: { ...readyMerge, state: "conflict", paths },
      [conflictPath + "source-key"]: { patch: conflictPatch(4, "目标分支改动"), next_cursor: "next" },
      [conflictPath + "source-key&cursor=next"]: { patch: conflictPatch(15, "任务工作树改动") },
      [conflictPath + "asset-key"]: { patch: "" },
    });
    await dialog.findByText(advancedPreview.current_blocked);
    previewThreeWay(dialog);
    const files = within(await dialog.findByRole("navigation", { name: "冲突文件" }));
    const diff = within(dialog.getByRole("region", { name: "冲突差异" }));
    expect(await diff.findByText("目标分支改动")).toBeVisible();
    expect(diff.getByText("<<<<<<< 目标分支")).toBeVisible();
    expect(dialog.getByRole("button", { name: "确认合回" })).toBeDisabled();
    expect(dialog.queryByLabelText("提交说明")).toBeNull();
    expect(apply).not.toHaveBeenCalled();
    expect(request.mock.calls.some(([path]) => path.includes("file=asset-key"))).toBe(false);
    fireEvent.click(diff.getByRole("button", { name: "下一段差异" }));
    expect(await diff.findByText("任务工作树改动")).toBeVisible();
    fireEvent.click(files.getByRole("button", { name: "image.bin 二进制冲突" }));
    expect(await dialog.findByText("此文件没有可显示的文本差异。")).toBeVisible();
    expect(dialog.getByRole("link", { name: "导出 .patch" })).toHaveAttribute("href", endpoint + "/worktree/patch" + mergeQuery);
    fireEvent.change(dialog.getByLabelText("合入方式"), { target: { value: "new_branch" } });
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("已合回 worktree/attempt。")).toBeVisible();
    expect(apply).toHaveBeenCalledWith({ method: "POST", body: {
      revision: "reviewed-revision", mode: "new_branch", new_branch: "worktree/attempt", message: "修复导出", author: reviewerAuthor,
    } });
  });

  it("三方合并计划失效后要求重新预览和确认", async () => {
    const preview = { ...advancedPreview };
    let plan = { ...readyMerge };
    const { dialog, request, endpoint } = await openWorktreeReview(() => preview, options => {
      if ((options?.body as { merge_version: string }).merge_version === readyMerge.version) {
        plan = { ...plan, version: "merge-version-2", target_commit: "new-target" };
        throw { status: 409 };
      }
      preview.applied = true;
      return { branch: "master", applied: true };
    }, { [mergeQuery]: () => plan });
    await dialog.findByText(advancedPreview.current_blocked);
    previewThreeWay(dialog);
    await dialog.findByText(/可合入.*仍需确认/);
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("合回条件已变化。请重新核对当前变更。")).toBeVisible();
    expect(dialog.queryByRole("button", { name: "确认合回" })).toBeNull();
    await dialog.findByText(advancedPreview.current_blocked);
    previewThreeWay(dialog);
    expect(dialog.getByRole("button", { name: "确认合回" })).toBeDisabled();
    await dialog.findByText(/可合入.*仍需确认/);
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("已合回 master。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint + "/apply-worktree", { method: "POST", body: expect.objectContaining({
      revision: "reviewed-revision", merge_version: "merge-version-2",
    }) });
  });

  it.each(["dirty", "unchanged"] as const)("三方预览为 %s 时保留导出，不确认合回", async state => {
    const apply = vi.fn();
    const message = state === "dirty" ? "源工作区有未跟踪文件。" : "当前分支已包含相同变更。";
    const { dialog } = await openWorktreeReview(() => advancedPreview, apply, {
      [mergeQuery]: { ...readyMerge, state, message },
    });
    await dialog.findByText(advancedPreview.current_blocked);
    previewThreeWay(dialog);
    expect(await dialog.findByText(message)).toBeVisible();
    expect(dialog.getByRole("button", { name: "确认合回" })).toBeDisabled();
    expect(dialog.getByRole("link", { name: "导出 .patch" })).toBeVisible();
    expect(apply).not.toHaveBeenCalled();
  });

  it("展示服务端的合回条件，允许继续审阅当前差异", async () => {
    const { dialog } = await openWorktreeReview(() => ({
      branch: "master", revision: "preview", patch: worktreePatch, apply_allowed: false, applied: false,
      apply_reason: "本次任务仍有待处理的工作或待核对的写入",
    }), vi.fn());
    expect(await dialog.findByText("本次任务仍有待处理的工作或待核对的写入")).toBeVisible();
    expect(await dialog.findByText("second visible change")).toBeVisible();
    expect(dialog.queryByRole("button", { name: "选择合回方式" })).toBeNull();
  });

  it("差异与新合回权限不可用时，按已确认版本对账并展示回执", async () => {
    const revision = "opaque-saved-review";
    const preview = { branch: "master", revision, patch: "", apply_allowed: false, applied: false, reconcile_needed: true };
    const { request, endpoint, dialog } = await openWorktreeReview(() => ({ ...preview }), () => {
      preview.applied = true;
      preview.reconcile_needed = false;
      return { branch: "master", applied: true };
    });
    expect(await dialog.findByText("已确认的合回尚无最终回执。核对可能继续写入原目标分支，或创建原定的新分支。")).toBeVisible();
    expect(dialog.queryByText(revision)).toBeNull();
    expect(dialog.queryByRole("button", { name: "选择合回方式" })).toBeNull();
    expect(dialog.queryByRole("button", { name: "确认合回" })).toBeNull();
    expect(dialog.queryByText("当前没有文件变更。")).toBeNull();
    fireEvent.click(dialog.getByRole("button", { name: "核对并完成原合回" }));
    expect(await dialog.findByText("已合回 master。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint + "/apply-worktree", { method: "POST", body: { revision } });
    expect(dialog.queryByRole("button", { name: "核对并完成原合回" })).toBeNull();
  });

  it("核对原生执行变更，版本更新时重新确认，进程失效时丢弃证据", async () => {
    const process = { pid: 8, pgid: 8, started_at: "2026-11-30", boot_id: "boot" };
    const attempt = { id: "attempt", project_id: scope.project_id, channel_id: scope.channel_id, state: "unknown", process };
    const missing = { ...attempt, id: "missing-identity", process: { pid: 0, pgid: 0, started_at: "", boot_id: "" } };
    const path = project + "/attempts/attempt/reconcile";
    let version = 0;
    const request = stub({
      "GET /api/v1/me/unknown-attempts": { ...empty, items: [attempt, missing] },
      ["POST " + path]: () => {
        if (++version < 3) throw { status: 428, problem: {
          native_review: { revision: "r" + version, paths: ["变更" + version + ".txt"], count: 3 },
        } };
        throw { status: 412 };
      },
    });
    render(<OperationsPanel section="reconcile" revision={0} members={[]} request={request as ApiRequest} />);
    const held = await screen.findByText("缺少可核验的进程身份，已有执行锁会保留。");
    expect(within(held.closest("article") as HTMLElement).queryByText("核对未知结果")).toBeNull();
    expect(await screen.findByText("先核验进程，可能直接结算并释放执行锁")).toBeVisible();
    fireEvent.click(screen.getByText("核对未知结果"));
    fireEvent.click(screen.getByRole("button", { name: "一级对账 · 核验进程" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("核对原生执行变更");
    expect(screen.getByText("变更1.txt")).toBeVisible();
    expect(screen.getByText(/此处显示前 1 项/)).toBeVisible();
    const check = () => screen.getByRole("checkbox", { name: /已复核原生执行变更/ });
    const confirm = () => fireEvent.click(screen.getByRole("button", { name: "确认二级对账" }));
    confirm();
    expect(request.mock.calls.filter(([endpoint]) => endpoint === path)).toHaveLength(1);
    fireEvent.click(check());
    confirm();
    expect(await screen.findByText("变更2.txt")).toBeVisible();
    expect(check()).not.toBeChecked();
    expect(screen.queryByText("变更1.txt")).toBeNull();
    fireEvent.click(check());
    confirm();
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("进程身份或写入证据已变化"));
    expect(request).toHaveBeenCalledWith(path, { method: "POST", body: {
      process, mode: "secondary_write_hash_confirmed", native_revision: "r2",
    } });
    expect(screen.queryByRole("button", { name: "确认二级对账" })).toBeNull();
  });

  it("核对时验证目标和实际结算状态，离开待核对列表仍保留审计回执", async () => {
    const process = { pid: 33, pgid: 33, started_at: created_at, boot_id: "boot" };
    const attempt = { ...scope, id: "attempt", task_id: "task", actor_id: "a", state: "unknown", updated_at: created_at, process };
    let stage = 0;
    const request = stub({
      "GET /api/v1/me/unknown-attempts": () => ({ ...empty, items: stage === 3 ? [] : [attempt] }),
      ["POST " + project + "/attempts/attempt/reconcile"]: () => {
        stage++;
        return { attempt: { ...attempt, id: stage === 1 ? "other" : "attempt", state: stage === 2 ? "unknown" : "failed_reconciled" }, mode: "one_click_no_write_ops", audit_id: "receipt" };
      },
    });
    render(<OperationsPanel section="reconcile" revision={0} members={[]} request={request as ApiRequest}
      attemptSubject={() => ({ project: "设计", task: "导出", actor: "小林" })} />);
    expect(await screen.findByRole("heading", { name: "设计 · 导出 · 小林" })).toBeVisible();
    fireEvent.click(screen.getByText("核对未知结果"));
    expect(screen.getByText(/一级核验通过将结算本次运行并释放执行锁/)).toBeVisible();
    fireEvent.click(screen.getByText("进程诊断"));
    fireEvent.click(screen.getByText("进程启动时间").nextElementSibling!.querySelector("button")!);
    expect(screen.getByText(created_at)).toBeVisible();
    for (let i = 0; i < 2; i++) {
      fireEvent.click(screen.getByRole("button", { name: "一级对账 · 核验进程" }));
      expect(await screen.findByRole("alert")).toHaveTextContent("未收到对应执行的结算回执");
      expect(screen.queryByText("receipt")).toBeNull();
    }
    fireEvent.click(screen.getByRole("button", { name: "一级对账 · 核验进程" }));
    await screen.findByText("没有待对账的执行。");
    expect(screen.getByText("执行 attempt · 对账后确认失败")).toBeVisible();
    expect(screen.getAllByRole("status").filter(item => item.textContent?.includes("对账后确认失败"))).toHaveLength(1);
    fireEvent.click(screen.getByText("查看对账审计标识"));
    expect(screen.getByText("receipt")).toBeVisible();
    expect(stage).toBe(3);
  });

  it("会话只显示服务端确认的压缩状态，并按 SSE 修订读取", async () => {
    const path = channel + "/sessions";
    const session = { id: "session", member_id: member.id, provider_id: "codex", compaction_state: "idle" };
    const request = stub({
      ["GET " + path]: { ...empty, items: [session] },
      ["GET " + path + "/session/context?limit=10"]: { ...empty, session_id: "session" },
      ["POST " + path + "/session/compact"]: { ...session, compaction_state: "requested" },
    });
    const props = { section: "sessions" as const, scope, members: [member], request: request as ApiRequest };
    const { rerender } = render(<OperationsPanel {...props} revision={0} />);
    fireEvent.click(await screen.findByRole("button", { name: "请求压缩会话" }));
    expect(await screen.findByText("压缩请求已送达。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(path + "/session/compact", { method: "POST", body: null });
    rerender(<OperationsPanel {...props} revision={3} />);
    await waitFor(() => expect(request.mock.calls.filter(([endpoint]) => endpoint === path).length).toBeGreaterThanOrEqual(3));
  });
});
