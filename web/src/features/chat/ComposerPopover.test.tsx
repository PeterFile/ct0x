import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ComposerPopover, type ComposerPopoverGroup } from "./ComposerPopover";

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

const groups: ComposerPopoverGroup[] = [
  {
    id: "bots",
    label: "本频道 Bot",
    items: [
      {
        id: "bot-1",
        title: "Claude",
        description: "这是一段非常非常长的机器人简介用于验证弹出框绝对不允许换行只能省略号截断展示",
        icon: <span>B1</span>,
        onSelect: vi.fn(),
      },
      {
        id: "bot-2",
        title: "Gemini",
        description: "Google · Drafting",
        icon: <span>B2</span>,
        onSelect: vi.fn(),
      },
    ],
  },
  {
    id: "tasks",
    label: "任务",
    items: [
      {
        id: "task-1",
        title: "整理季度导出报告并核对所有字段口径避免超长任务标题在弹出框中发生换行",
        description: "进行中 · 林青",
        icon: <span>T1</span>,
        onSelect: vi.fn(),
      },
    ],
  },
];

describe("ComposerPopover", () => {
  it("renders categorized groups, single-line truncation CSS, return hint, and keyboard footer", () => {
    const onSelect = vi.fn();
    const mapped = groups.map(group => ({
      ...group,
      items: group.items.map(item => ({ ...item, onSelect: () => onSelect(item.id) })),
    }));

    const { container } = render(
      <ComposerPopover
        open
        id="picker-1"
        ariaLabel="选择要提及的成员"
        groups={mapped}
        selectedId="bot-2"
      />,
    );

    const dialog = screen.getByRole("group", { name: "选择要提及的成员" });
    expect(within(dialog).getByText("本频道 Bot")).toBeVisible();
    expect(within(dialog).getByText("任务")).toBeVisible();
    expect(within(dialog).getByText("↑↓ 移动 · ↵ 选择 · esc 关闭")).toBeVisible();

    const buttons = within(dialog).getAllByRole("button");
    expect(buttons).toHaveLength(3);
    expect(buttons[0]).toHaveAttribute("id", "picker-1-0");
    expect(buttons[0]).toHaveAttribute("tabindex", "-1");
    expect(buttons[1]).toHaveAttribute("id", "picker-1-1");
    expect(buttons[1]).toHaveAttribute("data-selected", "true");

    fireEvent.click(buttons[2]);
    expect(onSelect).toHaveBeenCalledWith("task-1");

    expect(container.querySelector(".composer-popover-highlight")).not.toBeNull();

    const css = readFileSync(resolve(import.meta.dirname, "composer-popover.css"), "utf8");
    expect(css).toContain("white-space: nowrap;");
    expect(css).toContain("text-overflow: ellipsis;");
    expect(css).toContain(".composer-popover-footer-hint");
    expect(css).toContain("background: var(--color-selected-strong);");
  });

  it("keeps the same scroll container mounted during close animation and preserves empty state ghost", () => {
    vi.useFakeTimers();
    const { container, rerender } = render(
      <ComposerPopover
        open
        id="picker-2"
        ariaLabel="选择技能"
        groups={groups}
        selectedId="bot-1"
      />,
    );
    expect(screen.getByRole("group", { name: "选择技能" })).toBeVisible();
    const scrollBefore = container.querySelector<HTMLDivElement>(".composer-popover-scroll")!;
    scrollBefore.scrollTop = 42;

    rerender(
      <ComposerPopover
        open={false}
        id="picker-2"
        ariaLabel="选择技能"
        groups={groups}
        selectedId="bot-1"
      />,
    );

    expect(screen.queryByRole("group", { name: "选择技能" })).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
    const ghost = container.querySelector('.composer-popover[data-state="closing"]');
    expect(ghost).not.toBeNull();
    expect(ghost).toHaveAttribute("aria-hidden", "true");
    const scrollDuringClose = container.querySelector<HTMLDivElement>(".composer-popover-scroll")!;
    expect(scrollDuringClose).toBe(scrollBefore);
    expect(scrollDuringClose.scrollTop).toBe(42);

    act(() => {
      vi.advanceTimersByTime(150);
    });
    expect(container.querySelector(".composer-popover")).toBeNull();

    rerender(
      <ComposerPopover
        open
        id="picker-2"
        ariaLabel="选择技能"
        groups={[]}
        emptyText="没有匹配的技能"
      />,
    );
    expect(screen.getByText("没有匹配的技能")).toBeVisible();
    rerender(
      <ComposerPopover
        open={false}
        id="picker-2"
        ariaLabel="选择技能"
        groups={[]}
        emptyText="没有匹配的技能"
      />,
    );
    expect(container.querySelector('.composer-popover[data-state="closing"]')).toHaveTextContent("没有匹配的技能");
  });

  it("slides the floating highlight indicator via spring frames when active item or group layout changes", () => {
    const frames: FrameRequestCallback[] = [];
    vi.stubGlobal("requestAnimationFrame", vi.fn((cb: FrameRequestCallback) => {
      frames.push(cb);
      return frames.length;
    }));
    vi.stubGlobal("cancelAnimationFrame", vi.fn());

    const { container, rerender } = render(
      <ComposerPopover
        open
        id="picker-3"
        ariaLabel="选择要提及的成员"
        groups={groups}
        selectedId="bot-1"
      />,
    );

    const buttons = screen.getAllByRole("button");
    Object.defineProperty(buttons[0], "offsetTop", { value: 28, configurable: true });
    Object.defineProperty(buttons[0], "offsetHeight", { value: 48, configurable: true });
    Object.defineProperty(buttons[1], "offsetTop", { value: 76, configurable: true });
    Object.defineProperty(buttons[1], "offsetHeight", { value: 48, configurable: true });

    rerender(
      <ComposerPopover
        open
        id="picker-3"
        ariaLabel="选择要提及的成员"
        groups={groups}
        selectedId="bot-2"
      />,
    );

    const highlight = container.querySelector<HTMLDivElement>(".composer-popover-highlight")!;
    expect(frames.length).toBeGreaterThan(0);

    let now = performance.now();
    for (let i = 0; i < 20 && frames.length; i++) {
      now += 16.67;
      act(() => {
        frames.shift()?.(now);
      });
    }
    expect(highlight.style.getPropertyValue("--highlight-y")).toBe("76px");
    expect(highlight.style.getPropertyValue("--highlight-h")).toBe("48px");

    Object.defineProperty(buttons[1], "offsetTop", { value: 124, configurable: true });
    const reordered: ComposerPopoverGroup[] = [
      groups[1],
      { ...groups[0], items: [groups[0].items[1], groups[0].items[0]] },
    ];
    rerender(
      <ComposerPopover
        open
        id="picker-3"
        ariaLabel="选择要提及的成员"
        groups={reordered}
        selectedId="bot-2"
      />,
    );
    expect(frames.length).toBeGreaterThan(0);
    for (let i = 0; i < 20 && frames.length; i++) {
      now += 16.67;
      act(() => {
        frames.shift()?.(now);
      });
    }
    expect(highlight.style.getPropertyValue("--highlight-y")).toBe("124px");
  });
});
