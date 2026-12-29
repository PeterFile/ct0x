import { fireEvent, render, screen } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { afterEach, expect, it, vi } from "vitest";
import { ComposerPopover } from "../features/chat/ComposerPopover";
import { HistorySearch } from "../features/chat/HistorySearch";
import { DropdownMenu } from "./DropdownMenu";
import { Popover } from "./Popover";

const original = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "animate");

afterEach(() => {
  vi.restoreAllMocks();
  if (original) Object.defineProperty(HTMLElement.prototype, "animate", original);
  else Reflect.deleteProperty(HTMLElement.prototype, "animate");
});

function trackAnimations() {
  const samples: { element: HTMLElement; frames: PropertyIndexedKeyframes; timing: KeyframeAnimationOptions; cancel: () => void }[] = [];
  Object.defineProperty(HTMLElement.prototype, "animate", {
    configurable: true,
    value(this: HTMLElement, frames: PropertyIndexedKeyframes, timing: KeyframeAnimationOptions) {
      const cancel = vi.fn();
      samples.push({ element: this, frames, timing, cancel });
      return { cancel };
    },
  });
  return (element: HTMLElement) => samples.filter(item => item.element === element);
}

it("菜单按碰撞后的方向展开，过滤内容不会重播，开启减少动态效果立即停止", () => {
  const animations = trackAnimations();
  const view = (reduce: boolean) => <MotionConfig reducedMotion={reduce ? "always" : "never"}>
    <DropdownMenu trigger={<button>操作</button>} searchable groups={[{ items: [{ id: "copy", label: "复制" }] }]} />
  </MotionConfig>;
  const { rerender } = render(view(false));
  const trigger = screen.getByRole("button", { name: "操作" });
  vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue(new DOMRect(120, window.innerHeight - 34, 72, 32));
  fireEvent.click(trigger);
  const menu = screen.getByRole("menu");
  expect(animations(menu)).toMatchObject([
    { frames: { transform: ["translateY(6px) scale(0.96, 0.86)", "none"] }, timing: { duration: 360 } },
    { frames: { opacity: [0, 1] }, timing: { duration: 170 } },
  ]);
  const input = screen.getByRole("searchbox");
  fireEvent.change(input, { target: { value: "复" } });
  rerender(view(true));
  for (const animation of animations(menu)) expect(animation.cancel).toHaveBeenCalled();
  rerender(view(false));
  expect(animations(menu)).toHaveLength(2);
  expect(input).toHaveValue("复");
  expect(input).toHaveFocus();
});

it("资料面板从按钮下方展开，关闭后取消未完成的入场", () => {
  const animations = trackAnimations();
  render(<Popover trigger={<button>参与者</button>} aria-label="成员"><p>林青</p></Popover>);
  const trigger = screen.getByRole("button");
  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog");
  expect(animations(dialog)[0]?.frames.transform).toEqual(["translateY(-6px) scale(0.96, 0.86)", "none"]);
  fireEvent.click(trigger);
  for (const animation of animations(dialog)) expect(animation.cancel).toHaveBeenCalled();
});

it("搜索面板只在打开时从中心弹入，输入时保持焦点", () => {
  const animations = trackAnimations();
  render(<HistorySearch path="/channel" revision={0} onJump={vi.fn()} />);
  const input = screen.getByRole("searchbox");
  const panel = input.closest<HTMLElement>(".history-search")!;
  const entry = animations(panel)[0];
  expect(entry?.timing.duration).toBe(180);
  const scales = (entry.frames.transform as string[]).map(frame => Number(frame.slice(6, -1)));
  expect(scales[0]).toBeCloseTo(0.94);
  expect(Math.max(...scales)).toBeGreaterThan(1);
  expect(Math.max(...scales)).toBeLessThan(1.01);
  expect(scales.at(-1)).toBeCloseTo(1);
  fireEvent.change(input, { target: { value: "资料" } });
  expect(animations(panel)).toHaveLength(1);
  expect(input).toHaveFocus();
});

it("减少动态效果时搜索和输入候选直接显示，候选关闭时不残留副本", () => {
  const animations = trackAnimations();
  const view = (open: boolean, reduce: boolean) => <MotionConfig reducedMotion={reduce ? "always" : "never"}>
    <HistorySearch path="/channel" revision={0} onJump={vi.fn()} />
    <ComposerPopover open={open} id="skills" ariaLabel="选择技能" groups={[
      { id: "skills", label: "技能", items: [{ id: "read", title: "阅读", icon: null, onSelect: vi.fn() }] },
    ]} />
  </MotionConfig>;
  const { rerender } = render(view(true, true));
  const panel = screen.getByRole("searchbox").closest<HTMLElement>(".history-search")!;
  expect(animations(panel)).toHaveLength(0);
  expect(animations(screen.getByRole("group"))).toHaveLength(0);
  rerender(view(false, true));
  expect(screen.queryByText("阅读")).toBeNull();
  rerender(view(true, false));
  expect(animations(screen.getByRole("group"))).toHaveLength(2);
  rerender(view(false, false));
  rerender(view(false, true));
  expect(screen.queryByText("阅读")).toBeNull();
});
