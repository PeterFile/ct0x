import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Attempt, Member, Policy, PolicyInput, Scope, WorktreeDiscardPreview, WorktreeThreeWayPlan, WorkspaceGrant } from "../../api/types";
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
const investigator: Member = {
  ...channelScope, created_at, id: "researcher", name: "频道调查员", status: "active", join_kind: "manual",
};
const investigationPolicy: Policy = {
  ...scope, created_at, id: "investigation-policy", revision: 5, tier: "read_only_collab", enabled: true,
  allow_preparation: true, allow_auto_text: true, allow_workspace_changes: false, allow_zero_member_preset: true,
  allow_zero_member_create: false, max_admissions: 2, max_invite_hops: 1, max_members: 10, discussion_budget: 20,
};
const investigationPath = channel + "/policy";
const directoryPage = channel + "/workspace-grants?limit=100";
const pendingInChannel = "/api/v1/me/pending-decisions?project_id=project%2FA&channel_id=channel";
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

function investigationGrant(id: string, root: string, overrides: Partial<WorkspaceGrant> = {}): WorkspaceGrant {
  return { ...channelScope, id, root, resolved_root: root, resource_key: id, node_id: "local", created_at,
    member_id: investigator.id, scope: "read_only", status: "active", ...overrides };
}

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
  const task = { id: "task", title: "修复导出", kind: "coding", status: "accepted", revision: 3 };
  const attempt = { ...channelScope, id: "attempt", state: "succeeded", task_revision: 3,
    worktree: { state: "active", path: "/private/worktrees/hidden", base_commit: "hidden-base-commit" } };
  const paneRequest = stub({
    ["GET " + tasks]: { ...empty, items: [task] },
    ["GET " + path]: task,
    ["GET " + path + "/attempts"]: { ...empty, items: [attempt] },
    ["GET " + path + "/work-inputs"]: empty,
    ["GET " + path + "/submissions"]: empty,
    ["GET " + path + "/reviews"]: empty,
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
  fireEvent.click(await screen.findByRole("button", { name: "修复导出 · 已接纳" }));
  fireEvent.click(await screen.findByText("执行记录与工作树"));
  fireEvent.click(await screen.findByRole("button", { name: "查看变更" }));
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
  fireEvent.click(dialog.getByRole("button", { name: "合回分支" }));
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
  const task = { id: "task", title: "修复导出", kind: "coding", status: "accepted", revision: 3 };
  const request = stub({
    ["GET " + tasks]: { ...empty, items: [task] },
    ["GET " + path]: task,
    ["GET " + path + "/attempts"]: () => ({ ...empty, items: attempts }),
    ["GET " + path + "/work-inputs"]: empty,
    ["GET " + path + "/submissions"]: empty,
    ["GET " + path + "/reviews"]: empty,
    ...routes,
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[member]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "修复导出 · 已接纳" }));
  fireEvent.click(await screen.findByText("执行记录与工作树"));
  return request;
}

async function openDiscardDialog() {
  fireEvent.click(await screen.findByRole("button", { name: "丢弃工作树" }));
  return within(await screen.findByRole("dialog", { name: "丢弃工作树" }));
}

describe("工作树丢弃", () => {
  it("保护正在执行、等待取消和结果未知的工作树", async () => {
    const states = ["starting", "running", "cancel_requested", "unknown"] as const;
    const attempts = states.map(state => ({ ...discardAttempt(state), id: state }));
    const request = await showDiscardAttempts(attempts);

    expect(await screen.findAllByRole("button", { name: "查看变更" })).toHaveLength(states.length);
    expect(screen.queryByRole("button", { name: "丢弃工作树" })).toBeNull();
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
    expect(dialog.getByText("共 3 项。此处预览 2 项。")).toBeVisible();
    expect(dialog.queryByText(discardPreview.revision)).toBeNull();
    expect(dialog.queryByText(attempts[0].id)).toBeNull();
    const confirmation = dialog.getByRole("textbox", { name: "确认文字" });
    const submit = dialog.getByRole("button", { name: "确认丢弃" });
    expect(submit).toBeDisabled();
    fireEvent.change(confirmation, { target: { value: discardPreview.confirmation + " " } });
    fireEvent.click(submit);
    expect(submit).toBeDisabled();
    expect(request.mock.calls.some(([, options]) => options?.method === "POST")).toBe(false);

    fireEvent.change(confirmation, { target: { value: discardPreview.confirmation } });
    fireEvent.click(submit);
    expect(await screen.findByText("工作树已丢弃。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(discardEndpoint, {
      method: "POST", body: { revision: discardPreview.revision, confirmation: discardPreview.confirmation },
    });
    expect(await screen.findByText("已释放")).toBeVisible();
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
    fireEvent.click(dialog.getByRole("button", { name: "确认丢弃" }));

    expect(await dialog.findByRole("alert")).toHaveTextContent("工作树内容已变化，请重新读取范围。");
    expect(dialog.getByRole("button", { name: "确认丢弃" })).toBeDisabled();
    fireEvent.click(dialog.getByRole("button", { name: "重新读取范围" }));
    expect(await dialog.findByText("new-file.txt")).toBeVisible();
    const confirmation = dialog.getByRole("textbox", { name: "确认文字" });
    expect(confirmation).toHaveValue("");
    expect(dialog.getByRole("button", { name: "确认丢弃" })).toBeDisabled();

    fireEvent.change(confirmation, { target: { value: discardPreview.confirmation } });
    fireEvent.click(dialog.getByRole("button", { name: "确认丢弃" }));
    await waitFor(() => expect(request).toHaveBeenCalledWith(discardEndpoint, {
      method: "POST", body: { revision: "discard-revision-2", confirmation: discardPreview.confirmation },
    }));
  });
});
describe("运维面板出站请求", () => {
  it("只移除已撤销的调查授权，保留其他授权和编辑中的关键词", async () => {
    const invalid = investigationGrant("old", "/original");
    const retained = investigationGrant("retained", "/retained");
    let grants = [invalid, retained];
    let saved: Policy = { ...investigationPolicy, investigation: {
      keywords: ["只有表头"], member_id: investigator.id, read_grant_ids: [invalid.id, retained.id],
    } };
    const request = stub({
      ["GET " + investigationPath]: () => saved,
      ["GET " + pendingInChannel]: empty,
      "GET /api/v1/agent-profiles?limit=100": empty,
      ["GET " + directoryPage]: () => ({ ...empty, items: grants }),
      ["PUT " + investigationPath]: (options: Parameters<ApiRequest>[1]) =>
        (saved = { ...scope, created_at, id: saved.id, revision: saved.revision + 1, ...(options?.body as PolicyInput) }),
    });
    const view = (revision: number) => <OperationsPanel section="policy" scope={scope} members={[investigator]}
      request={request as ApiRequest} revision={revision} />;
    const { rerender } = render(view(0));
    const keywords = await screen.findByRole("textbox", { name: "调查条件（每行一个）" });
    fireEvent.change(keywords, { target: { value: "只有表头\n文件为空" } });
    grants = [{ ...invalid, status: "revoked" }, retained];
    rerender(view(1));
    expect(await screen.findByText(/失效/, { selector: "[role='alert']" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "移除失效授权" }));
    expect(screen.queryByText(/失效/, { selector: "[role='alert']" })).toBeNull();
    expect(keywords).toHaveValue("只有表头\n文件为空");
    fireEvent.click(screen.getByRole("button", { name: "保存频道策略" }));
    expect(await screen.findByText("已保存策略版本 6。")).toBeVisible();
    expect(saved).toMatchObject({ ...investigationPolicy, revision: 6, investigation: {
      keywords: ["只有表头", "文件为空"], member_id: investigator.id, read_grant_ids: [retained.id],
    } });
  });

  it("调查设置保留已有执行权限，隐藏手工协作参数", async () => {
    const endpoint = channel + "/policy";
    const draft = {
      tier: "read_only_collab", enabled: true, allow_preparation: true, allow_auto_text: false,
      allow_workspace_changes: false, allow_zero_member_preset: true, allow_zero_member_create: false,
      max_admissions: 2, max_invite_hops: 1, max_members: 10, discussion_budget: 20,
    };
    const request = stub({
      ["GET " + endpoint]: { ...draft, id: "channel-policy", revision: 4 },
      "GET /api/v1/me/pending-decisions?project_id=project%2FA&channel_id=channel": empty,
      ["PUT " + endpoint + ""]: { ...draft, revision: 6 },
    });
    render(<OperationsPanel section="policy" scope={scope} revision={0} members={[member]} request={request as ApiRequest} />);
    await screen.findByLabelText("配置只读调查规则");
    for (const label of ["策略层级", "启用协作策略", "提交后自动验证成员", "可选执行成员", "协调成员", "讨论预算", "邀请层数上限"]) {
      expect(screen.queryByLabelText(label)).toBeNull();
    }
    fireEvent.click(screen.getByRole("button", { name: "保存频道策略" }));
    expect(await screen.findByText("已保存策略版本 6。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint, expect.objectContaining({ signal: expect.any(AbortSignal) }));
    expect(request).toHaveBeenCalledWith(endpoint + "", {
      method: "PUT", body: draft,
    });
  });

  it("保留服务端的调查规则、容量和执行成员名单", async () => {
    const endpoint = channel + "/policy";
    const draft = {
      tier: "read_only_collab", enabled: true, allow_preparation: true, allow_auto_text: false,
      allow_workspace_changes: false, allow_zero_member_preset: true, allow_zero_member_create: false,
      max_admissions: 2, max_invite_hops: 1, max_members: 10, discussion_budget: 20,
      allowed_worker_ids: [member.id],
      investigation: { keywords: ["只有表头", "导出异常"], member_id: member.id, read_grant_ids: ["grant-a", "grant-b"] },
    };
    const request = stub({
      ["GET " + endpoint]: { ...draft, id: "channel-policy", revision: 4, auto_verifier_member_id: member.id },
      "GET /api/v1/me/pending-decisions?project_id=project%2FA&channel_id=channel": empty,
      ["PUT " + endpoint]: { ...draft, revision: 5 },
    });
    render(<OperationsPanel section="policy" scope={scope} revision={0} members={[member]} request={request as ApiRequest} />);
    await screen.findByLabelText("配置只读调查规则");
    expect(screen.queryByLabelText("成员数上限")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "保存频道策略" }));
    expect(await screen.findByText("已保存策略版本 5。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint, {
      method: "PUT", body: draft,
    });
  });

  it("只用合格的成员和调查条件创建并移除只读调查规则", async () => {
    let saved = investigationPolicy;
    const request = stub({
      ["GET " + investigationPath]: () => saved,
      ["GET " + pendingInChannel]: empty,
      "GET /api/v1/agent-profiles?limit=100": empty,
      ["GET " + directoryPage]: { items: [
        investigationGrant("revoked", "/revoked", { status: "revoked" }),
        investigationGrant("other-worker", "/other-worker", { member_id: member.id }),
      ], next_cursor: "next" },
      ["GET " + directoryPage + "&before=next"]: { ...empty, items: [
        investigationGrant("read", "/samples"), investigationGrant("write", "/reports", { scope: "read_write" }),
      ] },
      ["PUT " + investigationPath]: (options: Parameters<ApiRequest>[1]) =>
        (saved = { ...scope, created_at, id: saved.id, revision: saved.revision + 1, ...(options?.body as PolicyInput) }),
    });
    render(<OperationsPanel section="policy" scope={channelScope} revision={0} members={[
      investigator,
      { ...investigator, id: member.id, name: "频道成员" },
      { ...investigator, id: "left", name: "已退出成员", status: "left" },
      { ...investigator, id: "task", name: "任务专属成员", task_id: "task-a" },
      { ...investigator, id: "outside", name: "另一频道成员", channel_id: "other" },
    ]}
      request={request as ApiRequest} />);

    const toggle = () => screen.getByRole("checkbox", { name: "配置只读调查规则" });
    fireEvent.click(await screen.findByRole("checkbox", { name: "配置只读调查规则" }));
    fireEvent.change(screen.getByRole("textbox", { name: "调查条件（每行一个）" }), { target: { value: " 导出异常 \n\n只有表头" } });
    const members = screen.getByRole("combobox", { name: "调查成员" });
    expect(within(members).getAllByRole("option").map(option => option.textContent)).toEqual(["选择调查成员", "频道调查员", "频道成员"]);
    fireEvent.change(members, { target: { value: investigator.id } });
    expect(screen.queryByRole("listbox", { name: "调查目录授权" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "保存频道策略" }));

    await screen.findByText("已保存策略版本 6。");
    expect(await screen.findByText("6", { selector: "dd" })).toBeVisible();
    expect(saved.investigation).toEqual({ keywords: ["导出异常", "只有表头"], member_id: investigator.id });
    expect(saved).toMatchObject({ allow_auto_text: true, allow_workspace_changes: false, max_admissions: 2 });
    expect(toggle()).toBeChecked();
    expect(screen.queryByRole("listbox", { name: "调查目录授权" })).toBeNull();

    fireEvent.click(toggle());
    fireEvent.click(screen.getByRole("button", { name: "保存频道策略" }));
    await screen.findByText("已保存策略版本 7。");
    expect(await screen.findByText("7", { selector: "dd" })).toBeVisible();
    expect(saved.investigation).toBeUndefined();
    expect(toggle()).not.toBeChecked();
    expect(request.mock.calls.filter(([, options]) => options?.method)).toEqual([
      [investigationPath, expect.objectContaining({ method: "PUT" })],
      [investigationPath, expect.objectContaining({ method: "PUT" })],
    ]);
  });

  it("刷新频道策略后保留正在编辑的调查条件", async () => {
    let saved: Policy = { ...investigationPolicy, investigation: {
      keywords: ["只有表头"], member_id: investigator.id,
    } };
    const request = stub({
      ["GET " + investigationPath]: () => saved,
      ["GET " + pendingInChannel]: empty,
      "GET /api/v1/agent-profiles?limit=100": empty,
      ["GET " + directoryPage]: empty,
      ["PUT " + investigationPath]: (options: Parameters<ApiRequest>[1]) =>
        (saved = { ...scope, created_at, id: saved.id, revision: saved.revision + 1, ...(options?.body as PolicyInput) }),
    });
    const view = (revision: number) => <OperationsPanel section="policy" scope={scope} members={[investigator]}
      request={request as ApiRequest} revision={revision} />;
    const { rerender } = render(view(0));
    const keywords = await screen.findByRole("textbox", { name: "调查条件（每行一个）" });
    fireEvent.change(keywords, { target: { value: "只有表头\n文件为空" } });
    rerender(view(1));
    expect(keywords).toHaveValue("只有表头\n文件为空");
    fireEvent.click(screen.getByRole("button", { name: "保存频道策略" }));

    expect(await screen.findByText("已保存策略版本 6。")).toBeVisible();
    expect(saved).toMatchObject({ ...investigationPolicy, revision: 6, investigation: {
      keywords: ["只有表头", "文件为空"], member_id: investigator.id,
    } });
  });

  it("上一轮终态后为编码任务提交新的工作树执行", async () => {
    const tasks = channel + "/tasks";
    const path = tasks + "/task";
    const task = { id: "task", title: "修复导出", kind: "coding", status: "open", revision: 3, active_attempt_id: "previous" };
    const request = stub({
      ["GET " + tasks]: { ...empty, items: [task] },
      ["GET " + path]: task,
      ["GET " + path + "/attempts"]: { ...empty, items: [{ id: "previous", state: "succeeded" }] },
      ["GET " + path + "/work-inputs"]: empty,
      ["GET " + path + "/submissions"]: empty,
      ["GET " + path + "/reviews"]: empty,
      ["POST " + path + "/attempts"]: { state: "starting" },
    });
    const onClose = vi.fn();
    render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[member]} request={request as ApiRequest} onClose={onClose} />);
    fireEvent.click(await screen.findByRole("button", { name: "修复导出 · 进行中" }));
    fireEvent.click(await screen.findByText("执行记录与工作树"));
    expect(screen.queryByLabelText("使用 Git 工作树")).toBeNull();
    expect(screen.queryByLabelText("基础提交")).toBeNull();
    fireEvent.click(await screen.findByRole("button", { name: "启动任务执行" }));
    expect(await screen.findByText("执行状态：正在启动。")).toBeVisible();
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

    fireEvent.click(dialog.getByRole("button", { name: "合回分支" }));
    expect(request.mock.calls.some(([path]) => path.endsWith("/apply-worktree"))).toBe(false);
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("已合回 master。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint + "/apply-worktree", { method: "POST", body: confirmation });
    expect(fileReads()).toBe(readsBeforeApply);
    expect(dialog.queryByRole("button", { name: "确认合回" })).toBeNull();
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
    fireEvent.click(dialog.getByRole("button", { name: "合回分支" }));
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("合回条件已变化。请重新核对当前变更。")).toBeVisible();
    expect(await dialog.findByText("newly reviewed change")).toBeVisible();
    expect(dialog.queryByRole("button", { name: "确认合回" })).toBeNull();
    fireEvent.click(dialog.getByRole("button", { name: "合回分支" }));
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("已合回 master。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint + "/apply-worktree", {
      method: "POST", body: { revision: "updated-preview", mode: "current", new_branch: undefined, message: "修复导出", author: reviewerAuthor },
    });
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
    fireEvent.click(dialog.getByRole("button", { name: "合回分支" }));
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
    expect(await dialog.findByText("可以将审阅变更三方合并到当前分支。")).toBeVisible();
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
    await dialog.findByText("可以将审阅变更三方合并到当前分支。");
    fireEvent.click(dialog.getByRole("button", { name: "确认合回" }));
    expect(await dialog.findByText("合回条件已变化。请重新核对当前变更。")).toBeVisible();
    expect(dialog.queryByRole("button", { name: "确认合回" })).toBeNull();
    await dialog.findByText(advancedPreview.current_blocked);
    previewThreeWay(dialog);
    expect(dialog.getByRole("button", { name: "确认合回" })).toBeDisabled();
    await dialog.findByText("可以将审阅变更三方合并到当前分支。");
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
      apply_reason: "请先完成当前提交的人工验收。",
    }), vi.fn());
    expect(await dialog.findByText("请先完成当前提交的人工验收。")).toBeVisible();
    expect(await dialog.findByText("second visible change")).toBeVisible();
    expect(dialog.queryByRole("button", { name: "合回分支" })).toBeNull();
  });

  it("差异与新合回权限不可用时，按已确认版本对账并展示回执", async () => {
    const revision = "opaque-saved-review";
    const preview = { branch: "master", revision, patch: "", apply_allowed: false, applied: false, reconcile_needed: true };
    const { request, endpoint, dialog } = await openWorktreeReview(() => ({ ...preview }), () => {
      preview.applied = true;
      preview.reconcile_needed = false;
      return { branch: "master", applied: true };
    });
    expect(await dialog.findByText("已确认的合回尚无最终回执。对账会核实合回结果。")).toBeVisible();
    expect(dialog.queryByText(revision)).toBeNull();
    expect(dialog.queryByRole("button", { name: "合回分支" })).toBeNull();
    expect(dialog.queryByRole("button", { name: "确认合回" })).toBeNull();
    expect(dialog.queryByText("当前没有文件变更。")).toBeNull();
    fireEvent.click(dialog.getByRole("button", { name: "对账合回" }));
    expect(await dialog.findByText("已合回 master。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint + "/apply-worktree", { method: "POST", body: { revision } });
    expect(dialog.queryByRole("button", { name: "对账合回" })).toBeNull();
  });

  it("预览冲突版本后可授权读取当前版本，不提供版本对比", async () => {
    const path = channel + "/artifacts";
    const versions = path + "/artifact/versions";
    const share = channel + "/artifact-read-grants";
    const latest = { id: "v2", applied: true, created_at, blob_hash: "sha", size: 4 };
    const conflict = { id: "v1", applied: false, created_at };
    const request = stub({
      ["GET " + path]: { ...empty, items: [{ id: "artifact", name: "报告", current_version_id: "v2" }] },
      ["GET " + versions]: { ...empty, items: [latest, conflict] },
      ["GET " + versions + "/v2/content"]: { version: latest, content: "正文", encoding: "utf-8" },
      ["GET " + versions + "/v1/content"]: { version: conflict, content: "冲突正文", encoding: "utf-8" },
      ["POST " + share]: { version_id: "v2" },
    });
    render(<OperationsPanel section="artifacts" scope={scope} revision={0} members={[member]} request={request as ApiRequest} />);
    fireEvent.click(await screen.findByRole("button", { name: "报告" }));
    await screen.findByText("正文");
    fireEvent.click(await screen.findByRole("button", { name: /^冲突版本/ }));
    await screen.findByText("冲突正文");
    expect(screen.queryByRole("button", { name: "查看版本差异" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "对比基准版本" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /^当前版本/ }));
    await screen.findByText("正文");
    fireEvent.click(screen.getByText("授权读取此版本"));
    fireEvent.click(await screen.findByRole("button", { name: "确认只读分享" }));
    await screen.findByText("已授权读取所选版本。");
    expect(request).toHaveBeenCalledWith(share, {
      method: "POST", body: { artifact_id: "artifact", version_id: "v2", recipient_member_id: "worker" },
    });
  });

  it("先执行一级核验，再逐项确认服务端返回的磁盘哈希；412 后丢弃旧证据", async () => {
    const process = { pid: 8, pgid: 8, started_at: "2026-11-30", boot_id: "boot" };
    const attempt = { id: "attempt", project_id: scope.project_id, channel_id: scope.channel_id, state: "unknown", process };
    const missing = { ...attempt, id: "missing-identity", process: { pid: 0, pgid: 0, started_at: "", boot_id: "" } };
    const path = project + "/attempts/attempt/reconcile";
    const writes = [
      { operation_id: "op-1", path: "/one", preimage_hash: "before", preimage_exists: true, observed_hash: "on-disk", observed_exists: true },
      { operation_id: "op-2", path: "/two", preimage_hash: "removed", preimage_exists: true, observed_hash: "", observed_exists: false },
    ];
    const request = stub({
      "GET /api/v1/me/unknown-attempts": { ...empty, items: [attempt, missing] },
      ["POST " + path]: (options?: Parameters<ApiRequest>[1]) => {
        if ((options?.body as { mode: string }).mode === "one_click_no_write_ops") throw { status: 428, problem: { writes } };
        throw { status: 412 };
      },
    });
    render(<OperationsPanel section="reconcile" revision={0} members={[]} request={request as ApiRequest} />);
    const held = await screen.findByText("缺少可核验的进程身份，已有执行锁会保留。");
    expect(within(held.closest("article") as HTMLElement).queryByText("崩溃对账")).toBeNull();
    fireEvent.click(await screen.findByText("崩溃对账"));
    fireEvent.click(screen.getByRole("button", { name: "一级对账 · 核验进程" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("存在未决写入");
    const first = screen.getByRole("checkbox", { name: "已核对 /one 的存在状态及哈希" });
    const second = screen.getByRole("checkbox", { name: "已核对 /two 的存在状态及哈希" });
    const confirm = screen.getByRole("button", { name: "确认二级对账" });
    fireEvent.click(first);
    fireEvent.click(confirm);
    expect(request.mock.calls.filter(([endpoint]) => endpoint === path)).toHaveLength(1);
    const evidence = within(first.closest("article") as HTMLElement);
    expect(evidence.getByText("哈希不同")).toBeVisible();
    expect(evidence.getByText("on-disk")).not.toBeVisible();
    fireEvent.click(evidence.getByText("查看技术标识"));
    expect(evidence.getByText("on-disk")).toBeVisible();
    fireEvent.click(second);
    fireEvent.click(confirm);
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("进程身份或写入证据已变化"));
    expect(request).toHaveBeenCalledWith(path, { method: "POST", body: {
      process, mode: "secondary_write_hash_confirmed",
      confirmations: [
        { operation_id: "op-1", preimage_hash: "before", preimage_exists: true, observed_hash: "on-disk", observed_exists: true },
        { operation_id: "op-2", preimage_hash: "removed", preimage_exists: true, observed_hash: "", observed_exists: false },
      ],
    } });
    expect(screen.queryByRole("button", { name: "确认二级对账" })).toBeNull();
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

describe("工作区访问与撤销", () => {
  it("旧调查权限失效后可单独移除，既有配置与其他改动保留", async () => {
    const oldGrant = investigationGrant("old", "/original");
    const retainedGrant = investigationGrant("retained", "/retained");
    const newGrant = investigationGrant("new", "/replacement");
    let directories = [oldGrant, retainedGrant, newGrant];
    let saved: Policy = { ...investigationPolicy, investigation: {
      keywords: ["只有表头"], member_id: investigator.id, read_grant_ids: [oldGrant.id, retainedGrant.id],
    } };
    const request = stub({
      ["GET " + investigationPath]: () => saved,
      ["GET " + pendingInChannel]: empty,
      "GET /api/v1/agent-profiles?limit=100": empty,
      ["GET " + directoryPage]: () => ({ ...empty, items: directories }),
      ["PUT " + investigationPath]: (options: Parameters<ApiRequest>[1]) =>
        (saved = { ...scope, created_at, id: saved.id, revision: saved.revision + 1, ...(options?.body as PolicyInput) }),
    });
    const view = (revision: number) => <OperationsPanel section="policy" scope={scope} members={[investigator]}
      request={request as ApiRequest} revision={revision} />;
    const { rerender } = render(view(0));
    const keywords = await screen.findByRole("textbox", { name: "调查条件（每行一个）" });
    expect(screen.queryByRole("listbox", { name: "调查目录授权" })).toBeNull();
    fireEvent.change(keywords, { target: { value: "只有表头\n文件为空" } });

    directories = [{ ...oldGrant, status: "revoked" }, retainedGrant, newGrant];
    rerender(view(1));
    expect(await screen.findByText("调查所需的工作区访问已失效。", { selector: "[role='alert']" })).toBeVisible();
    expect(keywords).toHaveValue("只有表头\n文件为空");
    fireEvent.click(screen.getByRole("button", { name: "移除失效授权" }));
    expect(screen.queryByText("调查所需的工作区访问已失效。")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "保存频道策略" }));

    expect(await screen.findByText("已保存策略版本 6。")).toBeVisible();
    expect(saved).toMatchObject({ ...investigationPolicy, revision: 6, investigation: {
      keywords: ["只有表头", "文件为空"], member_id: investigator.id, read_grant_ids: [retainedGrant.id],
    } });
  });

  it("策略面板仅允许撤销已生效的工作区访问", async () => {
    const grant = investigationGrant("original", "/retained", { task_only: true });
    const request = stub({
      ["GET " + investigationPath]: investigationPolicy,
      ["GET " + pendingInChannel]: empty,
      "GET /api/v1/agent-profiles?limit=100": empty,
      ["GET " + directoryPage]: { ...empty, items: [grant, investigationGrant("old", "/old", { status: "revoked" })] },
      ["DELETE " + channel + "/workspace-grants/original"]: { ...grant, status: "revoked" },
    });
    render(<OperationsPanel section="policy" scope={scope} revision={0} members={[investigator]} request={request as ApiRequest} />);
    fireEvent.click(await screen.findByText("工作区访问"));
    expect(screen.getByText("/retained · 仅限已确认的任务")).toBeVisible();
    expect(screen.queryByText(/旧权限|\/old/)).toBeNull();
    expect(screen.queryByRole("button", { name: "新增目录授权" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /频道调查员.*只读/ }));
    fireEvent.click(screen.getByRole("button", { name: "确认撤销访问" }));
    await screen.findByText("工作区访问已撤销。");
    expect(request).toHaveBeenCalledWith(channel + "/workspace-grants/original", { method: "DELETE", body: null });
  });
});
