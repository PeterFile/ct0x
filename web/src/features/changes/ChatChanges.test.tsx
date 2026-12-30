import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { RunChanges } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { ChatChanges } from "./ChatChanges";
import { diffStatCells, splitFilePath } from "./DiffStat";

stubDialogMethods();

const sampleRun: RunChanges = {
  project_id: "p",
  channel_id: "c",
  member_id: "m1",
  member_name: "小白",
  run_id: "run-1",
  run_state: "succeeded",
  attempt_id: "",
  task_id: "",
  trigger_message_id: "msg-0",
  reply_message_id: "msg-1",
  created_at: "2026-12-25T10:00:00Z",
  source: "native",
  files: [
    { key: "f1", path: "src/billing/reminders.ts", type: "modify", additions: 24, deletions: 9 },
    { key: "f2", path: "src/billing/schedule.ts", type: "modify", additions: 18, deletions: 6 },
    { key: "f3", path: "src/emails/overdue-notice.tsx", type: "modify", additions: 14, deletions: 3 },
    { key: "f4", path: "src/billing/reminders.test.ts", type: "add", additions: 6, deletions: 0 },
  ],
};

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("diffStatCells and splitFilePath", () => {
  it("computes ratio-mode 5-cell diffstats matching Video 1 rows", () => {
    expect(diffStatCells(24, 9, { scale: "ratio" })).toEqual(["add", "add", "add", "add", "del"]);
    expect(diffStatCells(18, 6, { scale: "ratio" })).toEqual(["add", "add", "add", "add", "del"]);
    expect(diffStatCells(14, 3, { scale: "ratio" })).toEqual(["add", "add", "add", "add", "del"]);
    expect(diffStatCells(6, 0, { scale: "ratio" })).toEqual(["add", "add", "add", "add", "add"]);
    expect(diffStatCells(0, 12, { scale: "ratio" })).toEqual(["del", "del", "del", "del", "del"]);
    expect(diffStatCells(0, 0, { scale: "ratio" })).toEqual(["empty", "empty", "empty", "empty", "empty"]);
  });

  it("computes magnitude-mode 5-cell diffstats scaling filled blocks with line volume", () => {
    expect(diffStatCells(71, 0, { scale: "magnitude" })).toEqual(["add", "add", "add", "add", "add"]);
    expect(diffStatCells(48, 22, { scale: "magnitude" })).toEqual(["add", "add", "add", "del", "del"]);
    expect(diffStatCells(9, 4, { scale: "magnitude" })).toEqual(["add", "add", "del", "empty", "empty"]);
    expect(diffStatCells(0, 23, { scale: "magnitude" })).toEqual(["del", "del", "del", "del", "empty"]);
    expect(diffStatCells(3, 0, { scale: "magnitude" })).toEqual(["add", "add", "empty", "empty", "empty"]);
  });

  it("splits paths into dimmed folder prefix and filename", () => {
    expect(splitFilePath("src/cart/total.ts")).toEqual({ dir: "src/cart/", name: "total.ts" });
    expect(splitFilePath("README.md")).toEqual({ dir: "", name: "README.md" });
    expect(splitFilePath("a\\b\\c.ts")).toEqual({ dir: "a/b/", name: "c.ts" });
  });
});

describe("ChatChanges", () => {
  it("starts collapsed and expands/collapses with per-file counts and 5-cell diffstats", () => {
    const { container } = render(<ChatChanges run={sampleRun} />);
    const toggle = screen.getByRole("button", { name: /变更文件.*4.*\+62.*−18/ });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    const drawer = container.querySelector(".chat-changes-drawer");
    expect(drawer).toHaveAttribute("aria-hidden", "true");
    expect(container.querySelectorAll(".chat-changes-row")).toHaveLength(4);
    for (const row of container.querySelectorAll(".chat-changes-row")) {
      expect(row).toHaveAttribute("tabindex", "-1");
    }

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(container.querySelector(".chat-changes")).toHaveAttribute("data-expanded", "true");
    expect(drawer).toHaveAttribute("aria-hidden", "false");
    const firstRow = screen.getByRole("button", { name: /src\/billing\/reminders\.ts/ });
    expect(firstRow).toHaveAttribute("tabindex", "0");
    expect(firstRow).toHaveTextContent("+24");
    expect(firstRow).toHaveTextContent("−9");
    expect(firstRow.querySelectorAll(".diffstat-cell")).toHaveLength(5);
    expect(firstRow.querySelectorAll('.diffstat-cell[data-kind="add"]')).toHaveLength(4);
    expect(firstRow.querySelectorAll('.diffstat-cell[data-kind="del"]')).toHaveLength(1);

    const lastRow = screen.getByRole("button", { name: /src\/billing\/reminders\.test\.ts/ });
    expect(lastRow.querySelector(".change-del")).toHaveAttribute("data-zero", "true");

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(drawer).toHaveAttribute("aria-hidden", "true");
  });

  it("展开后可直接审阅本轮差异，不跳到当前工作副本", async () => {
    const onSelectFile = vi.fn();
    const run = { ...sampleRun, files: [{ ...sampleRun.files[0], binary: true }] };
    render(<ChatChanges run={run} onSelectFile={onSelectFile} />);
    expect(screen.queryByRole("button", { name: /个文件有变更/ })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /变更文件/ }));
    fireEvent.click(screen.getByRole("button", { name: /1 个文件有变更.*归属不确定/ }));
    const detail = await screen.findByRole("dialog", { name: "本次变更" });
    expect(detail).toHaveTextContent("reminders.ts");
    expect(onSelectFile).not.toHaveBeenCalled();
  });

  it("invokes onSelectFile when a specific file row is clicked", () => {
    const onSelectFile = vi.fn();
    render(<ChatChanges run={sampleRun} onSelectFile={onSelectFile} />);
    fireEvent.click(screen.getByRole("button", { name: /变更文件/ }));
    fireEvent.click(screen.getByRole("button", { name: /src\/billing\/schedule\.ts/ }));
    expect(onSelectFile).toHaveBeenCalledTimes(1);
    expect(onSelectFile).toHaveBeenCalledWith(sampleRun, sampleRun.files[1]);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("预览完整仓库和重命名路径，点击仍只打开所选文件，收起后不保留预览", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    const onSelectFile = vi.fn();
    const file = { ...sampleRun.files[0], repository_name: "前端", old_path: "旧名.ts" };
    const run = { ...sampleRun, files: [file, sampleRun.files[1]] };
    render(<ChatChanges run={run} onSelectFile={onSelectFile} />);
    const toggle = screen.getByRole("button", { name: /变更文件/ });
    fireEvent.click(toggle);
    const first = screen.getByRole("button", { name: /前端.*旧名.ts.*reminders.ts/ });
    fireEvent.pointerEnter(first, { pointerType: "touch" });
    act(() => vi.advanceTimersByTime(600));
    expect(screen.queryByRole("dialog")).toBeNull();
    fireEvent.pointerEnter(first, { pointerType: "mouse" });
    act(() => vi.advanceTimersByTime(500));
    const preview = screen.getByRole("dialog", { name: "文件变更预览" });
    expect(preview).toHaveTextContent("前端 · 旧名.ts → src/billing/reminders.ts");
    expect(preview).toHaveTextContent("+24");
    expect(preview).toHaveTextContent("−9");
    expect(onSelectFile).not.toHaveBeenCalled();
    fireEvent.click(first);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(onSelectFile).toHaveBeenCalledExactlyOnceWith(run, file);
    const second = screen.getByRole("button", { name: /schedule.ts/ });
    fireEvent.focus(second);
    expect(screen.getByRole("dialog", { name: "文件变更预览" })).toHaveTextContent("schedule.ts");
    fireEvent.keyDown(second, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    fireEvent.focus(first);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    fireEvent.click(toggle);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("opens ChangesDialog pre-selected to the clicked file when onSelectFile is omitted", async () => {
    const urls: string[] = [];
    vi.stubGlobal("fetch", async (source: string) => {
      urls.push(source);
      return Response.json({
        patch: "diff --git a/src/billing/schedule.ts b/src/billing/schedule.ts\n--- a/src/billing/schedule.ts\n+++ b/src/billing/schedule.ts\n@@ -1 +1,2 @@\n-old\n+schedule-updated\n",
      });
    });
    render(<ChatChanges run={sampleRun} />);
    fireEvent.click(screen.getByRole("button", { name: /变更文件/ }));
    expect(urls).toEqual([]);
    fireEvent.click(screen.getByRole("button", { name: /src\/billing\/schedule\.ts/ }));
    const dialog = within(await screen.findByRole("dialog", { name: "本次变更" }));
    expect(await dialog.findByText("schedule-updated")).toBeVisible();
    expect(dialog.queryByRole("button", { name: "打开项目变更" })).toBeNull();
    expect(urls).toHaveLength(1);
    expect(urls[0]).toContain("key=f2");
  });

  it("handles binary, renamed, unknown line counts, and empty runs cleanly", () => {
    const { container, rerender } = render(<ChatChanges run={{ ...sampleRun, files: [] }} />);
    expect(container).toBeEmptyDOMElement();

    rerender(<ChatChanges run={{
      ...sampleRun,
      partial: true,
      files: [
        { key: "b", path: "logo.png", type: "add", additions: 0, deletions: 0, binary: true },
        { key: "r", path: "new.ts", old_path: "old.ts", type: "rename", additions: 0, deletions: 0 },
        { key: "u", path: "big.txt", type: "modify", additions: 0, deletions: 0, partial: true },
      ],
    }} />);
    const toggle = screen.getByRole("button", { name: /变更文件/ });
    expect(toggle).toHaveTextContent("部分记录");
    fireEvent.click(toggle);
    expect(screen.getByRole("button", { name: /logo\.png/ })).toHaveTextContent("二进制");
    expect(screen.getByRole("button", { name: /old\.ts.*→.*new\.ts/ })).toHaveTextContent("+0");
    expect(screen.getByRole("button", { name: /big\.txt/ })).toHaveTextContent("行数未知");
  });

  it("未记录行数时摘要和选中文件均说明原因，不增加额外播报", () => {
    render(<ChatChanges run={{ ...sampleRun, partial: true, files: [
      { key: "partial", path: "拆分记录.txt", type: "modify", additions: 0, deletions: 0, partial: true },
    ] }} />);
    const toggle = screen.getByRole("button", { name: /变更文件.*部分记录.*行数未知/ });
    fireEvent.click(toggle);
    expect(screen.getByRole("button", { name: /拆分记录\.txt.*行数未知/ })).toBeEnabled();
    expect(toggle).not.toHaveTextContent("+0");
    expect(screen.queryByRole("status")).toBeNull();
  });
});
