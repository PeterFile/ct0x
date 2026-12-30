import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { RunChanges, WorkspaceChanges } from "../../api/types";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import type { ApiRequest, PanelContext } from "../operations/shared";
import { ProjectChanges } from "./ChangeHistory";
import { ChatChanges } from "./ChatChanges";
import { extractDiffPreview } from "./diffPreview";

stubDialogMethods();

class MockEventSource {
  static instances: MockEventSource[] = [];
  url: string;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  closed = false;
  listeners = new Map<string, Set<(event: MessageEvent<string>) => void>>();

  constructor(url: string) {
    this.url = url;
    MockEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: (event: MessageEvent<string>) => void) {
    if (!this.listeners.has(type)) this.listeners.set(type, new Set());
    this.listeners.get(type)!.add(listener);
  }

  emit(type: string, payload: unknown) {
    const event = { data: JSON.stringify(payload) } as MessageEvent<string>;
    for (const fn of this.listeners.get(type) ?? []) fn(event);
  }

  close() {
    this.closed = true;
  }
}

const scope = { project_id: "p", channel_id: "chat" };

const settledWorkspace: WorkspaceChanges = {
  project_id: "p",
  is_git: true,
  branch: "feat/checkout",
  live: false,
  sequence: 5,
  files: [
    {
      key: "k1",
      path: "src/cart/total.ts",
      action: "edited",
      additions: 48,
      deletions: 22,
      preview: {
        start_line: 41,
        lines: [
          { kind: "context", old_line: 41, new_line: 41, text: "export function cartTotal(cart: Cart) {" },
          { kind: "del", old_line: 42, text: "  const sub = sum(cart.items);" },
          { kind: "add", new_line: 42, text: "  const sub = subtotal(cart.items);" },
          { kind: "add", new_line: 43, text: "  return roundCents(sub);" },
        ],
      },
    },
    {
      key: "k2",
      path: "src/cart/discounts.ts",
      action: "created",
      additions: 71,
      deletions: 0,
    },
    {
      key: "k3",
      path: "src/lib/legacy-coupons.ts",
      action: "deleted",
      additions: 0,
      deletions: 23,
    },
    {
      key: "k4",
      path: "src/tmp/scratch.ts",
      action: "reverted",
      additions: 15,
      deletions: 4,
    },
  ],
};

const sharedRun: RunChanges = {
  ...scope, run_id: "turn", run_state: "succeeded", attempt_id: "tree-0", task_id: "task",
  member_id: "m", member_name: "小林", trigger_message_id: "t", reply_message_id: "r",
  created_at: "2026-12-25T09:00:00Z", source: "worktree",
  files: ["接口仓", "网页仓"].map((name, i) => ({
    key: "key-" + i, path: "shared.txt", type: "modify" as const, additions: 1, deletions: 1,
    tree_id: "tree-" + i, repository_id: "repo-" + i, repository_name: name,
  })),
};
const sharedPatch = "diff --git a/shared.txt b/shared.txt\n--- a/shared.txt\n+++ b/shared.txt\n@@ -1 +1 @@\n-base\n+task-1\n";

function panel(request: ApiRequest, extra: Partial<PanelContext> = {}): PanelContext {
  return { scope, request, revision: 0, members: [], onMessageJump: vi.fn(), ...extra };
}

afterEach(() => {
  MockEventSource.instances = [];
  vi.unstubAllGlobals();
});

describe("extractDiffPreview", () => {
  it("extracts the last hunk's trailing changed lines with accurate line numbers", () => {
    const patch = [
      "diff --git a/src/a.ts b/src/a.ts",
      "--- a/src/a.ts",
      "+++ b/src/a.ts",
      "@@ -1,3 +1,3 @@",
      "-first",
      "+FIRST",
      " keep",
      "@@ -41,4 +41,5 @@",
      " export function cartTotal(cart: Cart) {",
      "-  const sub = sum(cart.items);",
      "-  return sub - cart.coupon;",
      "+  const sub = subtotal(cart.items);",
      "+  const off = applyDiscounts(sub, cart);",
      "+  return roundCents(sub - off);",
    ].join("\n");
    const preview = extractDiffPreview(patch, 6);
    expect(preview).toEqual({
      start_line: 41,
      truncated: false,
      lines: [
        { kind: "context", old_line: 41, new_line: 41, text: "export function cartTotal(cart: Cart) {" },
        { kind: "del", old_line: 42, text: "  const sub = sum(cart.items);" },
        { kind: "del", old_line: 43, text: "  return sub - cart.coupon;" },
        { kind: "add", new_line: 42, text: "  const sub = subtotal(cart.items);" },
        { kind: "add", new_line: 43, text: "  const off = applyDiscounts(sub, cart);" },
        { kind: "add", new_line: 44, text: "  return roundCents(sub - off);" },
      ],
    });
  });
});

it("主动查看项目历史后按来源跳转，权限变化清除已打开的差异，聊天定位仍能返回文件", async () => {
  vi.stubGlobal("EventSource", MockEventSource);
  const record = { ...sharedRun, channel_id: "docs", channel_name: "文档", task_title: "核对账单",
    files: [{ ...sharedRun.files[0], binary: true }] };
  const history = vi.fn().mockResolvedValueOnce({ items: [record, { ...record, project_id: "other", member_name: "越界" }] })
    .mockResolvedValue({ items: [] });
  const request = vi.fn(async (path: string) => path.includes("/workspace-changes") ? settledWorkspace : history(path));
  const context = panel(request as ApiRequest);
  const { rerender } = render(<ProjectChanges context={context} />);
  await screen.findByText("feat/checkout");
  expect(history).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "历史记录" }));
  const list = within(screen.getByRole("region", { name: "项目变更记录" }));
  expect(await list.findByText("#文档 核对账单")).toBeVisible();
  expect(history).toHaveBeenCalledExactlyOnceWith("/api/v1/projects/p/changes?limit=10");
  expect(list.getAllByRole("article")).toHaveLength(1);
  fireEvent.click(list.getByRole("button", { name: "定位成员消息" }));
  expect(context.onMessageJump).toHaveBeenLastCalledWith({ project_id: "p", channel_id: "docs", message_id: "r" });
  fireEvent.click(list.getByRole("button", { name: "定位触发消息" }));
  expect(context.onMessageJump).toHaveBeenLastCalledWith({ project_id: "p", channel_id: "docs", message_id: "t" });
  fireEvent.click(list.getByRole("button", { name: /1 个文件有变更/ }));
  await screen.findByRole("dialog", { name: "本次变更" });
  rerender(<ProjectChanges context={{ ...context, changesAccessRevision: 2 }} />);
  expect(await screen.findByText("本页暂无可见的文件变更")).toBeVisible();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByText("#文档 核对账单")).toBeNull();
  rerender(<ProjectChanges context={{ ...context, changesAccessRevision: 2,
    focusedChange: { run: sharedRun, file: sharedRun.files[0], ticket: 1 } }} />);
  expect(await screen.findByText("正在查看聊天历史轮次的变更")).toBeVisible();
});

describe("ProjectChanges (LiveChangesPanel)", () => {
  it("renders already-completed git branch changes immediately without entrance animations, excluding reverted files from totals", async () => {
    vi.stubGlobal("EventSource", MockEventSource);
    const request = vi.fn(async (url: string) => {
      if (url === "/api/v1/projects/p/workspace-changes") return settledWorkspace;
      if (url.startsWith("/api/v1/projects/p/workspace-changes/file")) {
        return {
          path: "src/cart/total.ts",
          content: "export function cartTotal() {\n  return 42;\n}\n",
          patch: "diff --git a/src/cart/total.ts b/src/cart/total.ts\n--- a/src/cart/total.ts\n+++ b/src/cart/total.ts\n@@ -1 +1,3 @@\n-old\n+export function cartTotal() {\n+  return 42;\n+}\n",
        };
      }
      throw new Error("unexpected " + url);
    });

    const { container } = render(<ProjectChanges context={panel(request as ApiRequest)} />);
    const region = await screen.findByRole("region", { name: "实时变更列表" });
    expect(await screen.findByText("feat/checkout")).toBeVisible();
    expect(region).toHaveTextContent("3 个文件已变更");
    expect(region).toHaveTextContent("+119");
    expect(region).toHaveTextContent("−45");
    expect(region).not.toHaveTextContent("+134");
    expect(container.querySelectorAll('[data-entering="true"]')).toHaveLength(0);
    expect(container.querySelectorAll(".live-changes-shimmer")).toHaveLength(0);

    const revertedRow = screen.getByRole("button", { name: /scratch\.ts.*已还原/ });
    expect(revertedRow.querySelector(".change-line-counts")).toHaveAttribute("data-struck", "true");
    expect(revertedRow).toHaveTextContent("+15");
    expect(revertedRow).toHaveTextContent("−4");

    const totalRow = screen.getByRole("button", { name: /total\.ts.*已编辑/ });
    expect(totalRow.querySelector(".live-changes-dir")).toHaveTextContent("src/cart/");
    expect(totalRow.querySelector(".live-changes-name")).toHaveTextContent("total.ts");
    expect(totalRow).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(totalRow);
    expect(totalRow).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("最近变更 · 第 41 行起")).toBeVisible();
    expect(screen.getByText("const sub = subtotal(cart.items);")).toBeVisible();

    const openButtons = screen.getAllByRole("button", { name: "打开文件" });
    fireEvent.click(openButtons[0]);
    expect(totalRow).toHaveAttribute("aria-expanded", "true");
    const dialog = within(await screen.findByRole("dialog", { name: "查看文件 src/cart/total.ts" }));
    expect(await dialog.findByText("return 42;")).toBeVisible();
    const views = within(dialog.getByRole("group", { name: "视图切换" }));
    const content = views.getByRole("button", { name: "文件内容", pressed: true });
    const diff = views.getByRole("button", { name: "完整差异", pressed: false });
    content.focus();
    fireEvent.keyDown(content, { key: "ArrowRight" });
    expect(diff).toHaveFocus();
    expect(content).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(diff);
    expect(await dialog.findByText("old")).toBeVisible();
    expect(diff).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(content);
    expect(dialog.queryByText("old")).toBeNull();
    expect(dialog.getByText("return 42;")).toBeVisible();
    fireEvent.click(dialog.getByRole("button", { name: "关闭文件" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(openButtons[0]).toHaveFocus();
  });

  it("文件读取中从正文拖到遮罩不关闭，取消后重开同一路径忽略迟到的旧内容", async () => {
    vi.stubGlobal("EventSource", MockEventSource);
    let resolve!: (value: unknown) => void;
    const request = vi.fn().mockResolvedValueOnce(settledWorkspace)
      .mockImplementationOnce(() => new Promise(done => { resolve = done; }))
      .mockResolvedValueOnce({ path: "src/cart/total.ts", content: "本次内容" });
    render(<ProjectChanges context={panel(request)} />);
    fireEvent.click(await screen.findByRole("button", { name: /total\.ts.*已编辑/ }));
    const trigger = screen.getByRole("button", { name: "打开文件" });
    fireEvent.click(trigger);
    const dialog = screen.getByRole("dialog", { name: "查看文件 src/cart/total.ts" });
    fireEvent.pointerDown(within(dialog).getByText("正在读取文件…"));
    fireEvent.click(dialog, { detail: 1 });
    expect(dialog).toBeVisible();
    const finish = holdDialogExit(dialog);
    fireEvent(dialog, new Event("cancel", { cancelable: true }));
    expect(trigger).toHaveFocus();
    expect(dialog).toBeInTheDocument();
    fireEvent.click(trigger);
    expect(await screen.findByText("本次内容")).toBeVisible();
    await act(async () => {
      resolve({ path: "src/cart/total.ts", content: "旧内容" });
      finish();
    });
    expect(screen.getByRole("dialog")).toHaveTextContent("本次内容");
    expect(screen.queryByText("旧内容")).toBeNull();
  });

  it("streams live editing shimmer, ticking updates, and discards previous turn UI on next turn for non-git projects", async () => {
    vi.stubGlobal("EventSource", MockEventSource);
    const request = vi.fn(async () => ({
      project_id: "p",
      is_git: false,
      live: true,
      turn_id: "turn-1",
      member_name: "编码成员",
      sequence: 1,
      files: [],
    } satisfies WorkspaceChanges));

    const { container } = render(<ProjectChanges context={panel(request as ApiRequest)} />);
    expect(await screen.findByText("进行中")).toBeVisible();
    expect(MockEventSource.instances).toHaveLength(1);
    const stream = MockEventSource.instances[0];

    act(() => {
      stream.emit("workspace_changes", {
        project_id: "p",
        is_git: false,
        live: true,
        turn_id: "turn-1",
        member_name: "编码成员",
        sequence: 2,
        files: [
          { key: "k1", path: "src/app.ts", action: "editing", additions: 10, deletions: 4 },
        ],
      } satisfies WorkspaceChanges);
    });

    const row = await screen.findByRole("button", { name: /app\.ts.*编辑中/ });
    const entry = row.closest(".live-changes-entry")!;
    expect(entry).toHaveAttribute("data-entering", "true");
    expect(entry).toHaveAttribute("data-active", "true");
    expect(entry.querySelector(".live-changes-shimmer")).not.toBeNull();

    act(() => {
      stream.emit("workspace_changes", {
        project_id: "p",
        is_git: false,
        live: false,
        turn_id: "turn-1",
        member_name: "编码成员",
        sequence: 3,
        files: [
          { key: "k1", path: "src/app.ts", action: "edited", additions: 26, deletions: 12 },
        ],
      } satisfies WorkspaceChanges);
    });

    expect(row).toHaveAccessibleName(/app\.ts.*已编辑/);
    expect(row).not.toHaveAccessibleName(/编辑中/);
    expect(await screen.findByText("已完成")).toBeVisible();
    expect(container.querySelectorAll(".live-changes-shimmer")).toHaveLength(0);

    act(() => {
      stream.emit("workspace_changes", {
        project_id: "p",
        is_git: false,
        live: true,
        turn_id: "turn-2",
        member_name: "编码成员",
        sequence: 4,
        files: [],
      } satisfies WorkspaceChanges);
    });

    expect(await screen.findByText("尚无文件变更")).toBeVisible();
    expect(screen.queryByRole("button", { name: /app\.ts/ })).toBeNull();
  });

  it.each(["current", "history", "history with new worktrees"])("opens the selected repository in %s even with duplicate paths", async mode => {
    vi.stubGlobal("EventSource", MockEventSource);
    const replaced = mode === "history with new worktrees";
    if (replaced) vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
      callback(performance.now());
      return 1;
    });
    const run = sharedRun;
    const { files } = run;
    const current = mode === "current" ? run.run_id : "another-turn";
    const workspace = {
      project_id: "p", is_git: false, live: false, turn_id: current, sequence: 1,
      files: files.map(file => ({
        ...file, action: "edited", run_id: current,
        key: replaced ? "current-" + file.key : file.key,
        tree_id: replaced ? "current-" + file.tree_id : file.tree_id,
      })),
    };
    const patch = sharedPatch;
    const picked = { ...files[1], action: "edited", run_id: run.run_id };
    const request = vi.fn(async (url: string) => {
      if (url === "/api/v1/projects/p/workspace-changes") return workspace;
      if (url === "/api/v1/projects/p/changes/turn/file?key=key-1") return { patch };
      if (url === "/api/v1/projects/p/changes/turn/file?key=key-1&content=1") return { file: picked, content: "task-1", patch };
      throw new Error("unexpected " + url);
    });
    render(<ProjectChanges context={panel(request as ApiRequest, {
      focusedChange: { run, file: files[1], ticket: 1 },
    })} />);
    if (mode !== "current") await screen.findByText("正在查看聊天历史轮次的变更");
    const rows = await screen.findAllByRole("button", { name: /shared\.txt/ });
    await waitFor(() => expect(rows[1]).toHaveAttribute("aria-expanded", "true"));
    await waitFor(() => expect(rows[1]).toHaveFocus());
    expect(rows[0]).toHaveAttribute("aria-expanded", "false");
    expect(rows[0]).toHaveTextContent("接口仓");
    expect(rows[1]).toHaveTextContent("网页仓");
    expect(Boolean(screen.queryByText("正在查看聊天历史轮次的变更"))).toBe(mode !== "current");
    expect(await screen.findByText("task-1")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "打开文件" }));
    const dialog = within(await screen.findByRole("dialog", { name: /网页仓.*shared\.txt/ }));
    expect(await dialog.findByText("task-1")).toBeVisible();
    fireEvent.click(dialog.getByRole("button", { name: "完整差异" }));
    expect(dialog.getByText("base")).toBeVisible();
    expect(dialog.getByText("task-1")).toBeVisible();
    expect(request.mock.calls.some(([url]) => url.includes("/workspace-changes/file"))).toBe(false);
  });

  it("keeps focus on the same historical file when reopened from chat and restores the trigger on ordinary close", async () => {
    vi.stubGlobal("EventSource", MockEventSource);
    vi.stubGlobal("fetch", async () => Response.json({ patch: sharedPatch }));
    const request = vi.fn(async (url: string) => {
      if (url === "/api/v1/projects/p/workspace-changes") return settledWorkspace;
      if (url === "/api/v1/projects/p/changes/turn/file?key=key-1") return { patch: sharedPatch };
      throw new Error("unexpected " + url);
    });
    function Workspace() {
      const [focusedChange, setFocusedChange] = useState<PanelContext["focusedChange"]>();
      return <>
        <ChatChanges run={sharedRun} onSelectFile={(run, file) =>
          setFocusedChange(previous => ({ run, file, ticket: (previous?.ticket ?? 0) + 1 }))} />
        <ProjectChanges context={panel(request as ApiRequest, { focusedChange })} />
      </>;
    }
    render(<Workspace />);
    await screen.findByText("feat/checkout");
    const changes = within(screen.getByRole("region", { name: "实时变更列表" }));
    fireEvent.click(screen.getByRole("button", { name: /变更文件/ }));
    const trigger = screen.getByRole("button", { name: /网页仓.*shared\.txt/ });
    async function review(action: string) {
      trigger.focus();
      fireEvent.click(trigger);
      const dialog = await screen.findByRole("dialog", { name: "本次变更" });
      await within(dialog).findByText("task-1");
      const button = within(dialog).getByRole("button", { name: action });
      button.focus();
      fireEvent.click(button);
      expect(dialog).not.toBeInTheDocument();
    }
    await review("打开项目变更");
    await changes.findByText("task-1");
    const target = changes.getByRole("button", { name: /网页仓.*shared\.txt/ });
    expect(target).toHaveFocus();
    await review("关闭变更");
    expect(trigger).toHaveFocus();
    await review("打开项目变更");
    expect(changes.getByText("正在查看聊天历史轮次的变更")).toBeVisible();
    expect(target).toHaveAttribute("aria-expanded", "true");
    expect(target).toHaveFocus();
  });

  it("rejects mismatched worktree replies and retries with the saved patch if the copy is unavailable", async () => {
    vi.stubGlobal("EventSource", MockEventSource);
    const file = {
      key: "web-key", path: "shared.txt", tree_id: "web-tree", repository_id: "web", repository_name: "网页仓",
      run_id: "turn", action: "edited", additions: 1, deletions: 1, preview: { lines: [] },
    };
    const patch = "diff --git a/shared.txt b/shared.txt\n--- a/shared.txt\n+++ b/shared.txt\n@@ -1 +1 @@\n-base\n+task-1\n";
    let retry = false;
    const request = vi.fn(async (url: string) => {
      if (url === "/api/v1/projects/p/workspace-changes") return { ...settledWorkspace, files: [file] };
      if (url !== "/api/v1/projects/p/changes/turn/file?key=web-key&content=1") throw new Error("unexpected " + url);
      return retry ? { file, patch } : { file: { ...file, tree_id: "api-tree" }, content: "task-0", patch: "+task-0" };
    });
    render(<ProjectChanges context={panel(request as ApiRequest)} />);
    fireEvent.click(await screen.findByRole("button", { name: /shared\.txt/ }));
    const empty = screen.getByText("暂无可显示的文本片段。");
    expect(empty.closest('[role="status"], [role="alert"]')).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "打开文件" }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(await dialog.findByRole("alert")).toBeVisible();
    expect(dialog.queryByText(/task-0/)).toBeNull();
    retry = true;
    fireEvent.click(dialog.getByRole("button", { name: "重试" }));
    expect(await dialog.findByText(/仅显示已保存的差异/)).toBeVisible();
    expect(dialog.getByText("task-1")).toBeVisible();
    expect(dialog.queryByRole("button", { name: "文件内容" })).toBeNull();
    expect(request.mock.calls.some(([url]) => url.includes("/workspace-changes/file"))).toBe(false);
  });

  it("keeps an empty single-repository file distinct from an unavailable worktree", async () => {
    vi.stubGlobal("EventSource", MockEventSource);
    const run: RunChanges = {
      ...scope, run_id: "turn", run_state: "succeeded", attempt_id: "attempt", task_id: "task",
      member_id: "m", member_name: "小林", trigger_message_id: "t", reply_message_id: "r",
      created_at: "2026-12-25T09:00:00Z", source: "worktree",
      files: [{ key: "empty", path: "empty.txt", type: "modify", additions: 0, deletions: 1 }],
    };
    const patch = "diff --git a/empty.txt b/empty.txt\n--- a/empty.txt\n+++ b/empty.txt\n@@ -1 +0,0 @@\n-before\n";
    const request = vi.fn(async (url: string) => {
      if (url === "/api/v1/projects/p/workspace-changes") {
        return { ...settledWorkspace, turn_id: run.run_id, files: [{ ...run.files[0], action: "edited" }] };
      }
      if (url === "/api/v1/projects/p/workspace-changes/file?path=empty.txt") return { path: "empty.txt", content: "branch-only" };
      if (url === "/api/v1/projects/p/changes/turn/file?key=empty") return { patch };
      if (url === "/api/v1/projects/p/changes/turn/file?key=empty&content=1") {
        return { file: { ...run.files[0], tree_id: run.attempt_id, run_id: run.run_id, action: "edited" }, content: "", patch };
      }
      throw new Error("unexpected " + url);
    });
    render(<ProjectChanges context={panel(request as ApiRequest, {
      focusedChange: { run, file: run.files[0], ticket: 1 },
    })} />);
    fireEvent.click(await screen.findByRole("button", { name: "打开文件" }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(await dialog.findByText("空文件")).toBeVisible();
    expect(dialog.queryByText(/无法核对工作副本/)).toBeNull();
    fireEvent.click(dialog.getByRole("button", { name: "完整差异" }));
    expect(dialog.getByText("before")).toBeVisible();
    fireEvent.click(dialog.getByRole("button", { name: "关闭文件" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    fireEvent.click(screen.getByRole("button", { name: "返回当前变更" }));
    request.mockClear();
    fireEvent.click(screen.getByRole("button", { name: /empty\.txt/ }));
    fireEvent.click(screen.getByRole("button", { name: "打开文件" }));
    expect(await screen.findByText("branch-only")).toBeVisible();
    expect(request.mock.calls.map(([url]) => url)).toEqual(["/api/v1/projects/p/workspace-changes/file?path=empty.txt"]);
  });

  it("links from chat clicks to current live rows or falls back cleanly to historical run view", async () => {
    vi.stubGlobal("EventSource", MockEventSource);
    const historicalRun: RunChanges = {
      ...scope,
      run_id: "old-turn",
      run_state: "succeeded",
      attempt_id: "",
      task_id: "",
      member_id: "m1",
      member_name: "前端成员",
      trigger_message_id: "t0",
      reply_message_id: "m0",
      created_at: "2026-12-25T09:00:00Z",
      source: "native",
      files: [
        { key: "hist-1", path: "docs/old-note.md", type: "add", additions: 5, deletions: 0 },
      ],
    };

    const request = vi.fn(async (url: string) => {
      if (url === "/api/v1/projects/p/workspace-changes") return settledWorkspace;
      if (url.includes("/changes/old-turn/file")) {
        return { patch: "diff --git a/docs/old-note.md b/docs/old-note.md\n--- /dev/null\n+++ b/docs/old-note.md\n@@ -0,0 +1,2 @@\n+# Old Note\n+Saved in turn 1\n" };
      }
      throw new Error("unexpected " + url);
    });

    const onClear = vi.fn();
    const view = render(<ProjectChanges context={panel(request as ApiRequest, {
      focusedChange: {
        run: { ...historicalRun, files: [{ key: "k1", path: "src/cart/total.ts", type: "modify", additions: 48, deletions: 22 }] },
        file: { key: "k1", path: "src/cart/total.ts", type: "modify", additions: 48, deletions: 22 },
        ticket: 1,
      },
      onClearFocusedChange: onClear,
    })} />);

    const total = await screen.findByRole("button", { name: /total\.ts.*已编辑/ });
    await waitFor(() => expect(total).toHaveFocus());
    expect(total).toHaveAttribute("aria-expanded", "true");
    const discounts = screen.getByRole("button", { name: /discounts\.ts/ });
    discounts.focus();
    fireEvent.click(discounts);
    act(() => MockEventSource.instances[0].emit("workspace_changes", { ...settledWorkspace, sequence: 6 }));
    expect(discounts).toHaveFocus();
    expect(discounts).toHaveAttribute("aria-expanded", "true");
    expect(total).toHaveAttribute("aria-expanded", "false");

    view.rerender(<ProjectChanges context={panel(request as ApiRequest, {
      focusedChange: {
        run: historicalRun,
        file: historicalRun.files[0],
        ticket: 2,
      },
      onClearFocusedChange: onClear,
    })} />);

    expect(await screen.findByText("正在查看聊天历史轮次的变更")).toBeVisible();
    expect(screen.getByRole("button", { name: "返回当前变更" }).closest('[role="status"]'))
      .toHaveTextContent("正在查看聊天历史轮次的变更");
    expect(await screen.findByText("Saved in turn 1")).toBeVisible();
    await waitFor(() => expect(screen.getByRole("button", { name: /old-note\.md/ })).toHaveFocus());
    fireEvent.click(screen.getByRole("button", { name: "返回当前变更" }));
    expect(onClear).toHaveBeenCalledTimes(1);
    expect(await screen.findByText("feat/checkout")).toBeVisible();
  });
});
