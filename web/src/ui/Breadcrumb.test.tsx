import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { expect, it, vi } from "vitest";
import { Breadcrumbs } from "./Breadcrumb";

const items = ["项目", "团队", "评审", "第一轮", "结果"].map(label => ({ label, href: "/test" }));

it("按住省略按钮时切换减少动态效果，松开后恢复尺寸和键盘操作", async () => {
  const view = (reduce: boolean) => <MotionConfig reducedMotion={reduce ? "always" : "never"}>
    <Breadcrumbs items={items} />
  </MotionConfig>;
  const { rerender } = render(view(false));
  const trigger = screen.getByRole("button", { name: "显示其余 2 项" });
  const transform = () => getComputedStyle(trigger).transform || "none";
  trigger.focus();
  fireEvent.pointerDown(trigger, { pointerType: "mouse", button: 0 });
  await waitFor(() => expect(transform()).toContain("scale("));
  rerender(view(true));
  fireEvent.pointerUp(trigger, { pointerType: "mouse", button: 0 });
  await waitFor(() => expect(transform()).toBe("none"));
  rerender(view(false));
  expect(trigger).toHaveFocus();
  expect(transform()).toBe("none");
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  expect(screen.getByRole("menu")).toHaveFocus();
});

it("当前页没有链接，过渡期间仅保留一个当前页", () => {
  const { container, rerender } = render(<Breadcrumbs items={items} />);
  expect(screen.getByRole("link", { name: "项目" })).toHaveAttribute("href", "/test");
  expect(screen.queryByRole("link", { name: "结果" })).toBeNull();
  expect(container.querySelector('[aria-current="page"]')).toHaveTextContent("结果");
  rerender(<Breadcrumbs items={items.slice(0, 3)} />);
  const current = container.querySelectorAll('[aria-current="page"]');
  expect(current).toHaveLength(1);
  expect(current[0]).toHaveTextContent("评审");
  expect(screen.queryByRole("link", { name: "第一轮" })).toBeNull();
});

it("省略菜单支持键盘选择原始层级，输入法确认不跳转，Esc 返回按钮", async () => {
  const pick = vi.fn((_item, _index, event) => event.preventDefault());
  render(<Breadcrumbs items={items} onNavigate={pick} />);
  const trigger = screen.getByRole("button", { name: "显示其余 2 项" });
  fireEvent.keyDown(trigger, { key: "ArrowUp" });
  const menu = screen.getByRole("menu");
  expect(menu).toHaveFocus();
  expect(menu).toHaveAttribute("aria-activedescendant", screen.getByRole("menuitem", { name: "评审" }).id);
  fireEvent.keyDown(menu, { key: "Enter", isComposing: true });
  expect(pick).not.toHaveBeenCalled();
  fireEvent.keyDown(menu, { key: "Escape" });
  expect(trigger).toHaveFocus();
  await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
  fireEvent.click(trigger);
  fireEvent.keyDown(screen.getByRole("menu"), { key: "End" });
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Enter" });
  expect(pick).toHaveBeenCalledExactlyOnceWith(items[2], 2, expect.anything());
});

it("窄屏和缩放容器里的省略菜单避开视口边缘，有足够空间时恢复原位", () => {
  render(<Breadcrumbs items={items} />);
  const trigger = screen.getByRole("button", { name: "显示其余 2 项" });
  fireEvent.click(trigger);
  const menu = screen.getByRole("menu");
  const panel = menu.parentElement!;
  const anchor = trigger.closest("li")!;
  Object.defineProperties(panel, { offsetParent: { value: anchor }, offsetWidth: { value: 260 } });
  Object.defineProperty(anchor, "offsetWidth", { value: 50 });
  const viewport = vi.spyOn(document.documentElement, "clientWidth", "get").mockReturnValue(320);
  const box = vi.spyOn(anchor, "getBoundingClientRect");
  const row = vi.spyOn(screen.getByRole("navigation"), "getBoundingClientRect");
  try {
    box.mockReturnValue(new DOMRect(72, 0, 50, 28));
    fireEvent.resize(window);
    expect(panel.style.left).toBe("-20px");
    row.mockReturnValue(new DOMRect(16, 0, 288, 28));
    fireEvent.resize(window);
    expect(panel.style.left).toBe("-28px");
    row.mockReturnValue(new DOMRect(0, 0, 480, 28));
    box.mockReturnValue(new DOMRect(130, 0, 35, 19.6));
    fireEvent.scroll(document);
    expect(parseFloat(panel.style.left)).toBeCloseTo(0);
    box.mockReturnValue(new DOMRect(152, 0, 40, 22.4));
    fireEvent.scroll(document);
    expect(panel.style.left).toBe("-60px");
    viewport.mockReturnValue(480);
    fireEvent.resize(window);
    expect(panel.style.left).toBe("0px");
    expect(menu).toHaveFocus();
  } finally {
    viewport.mockRestore();
    box.mockRestore();
    row.mockRestore();
  }
});

it("初始隐藏的路径显示后折叠，放宽后展开，再次收窄仍能折叠", async () => {
  let resize: () => void;
  vi.stubGlobal("ResizeObserver", class {
    private notify: () => void;
    constructor(notify: () => void) { this.notify = notify; }
    observe(element: Element) { if (element.tagName === "OL") resize = this.notify; }
    unobserve() {}
    disconnect() {}
  });
  try {
    render(<Breadcrumbs items={items.slice(0, 3)} />);
    const list = screen.getByRole("list");
    let width = 256;
    Object.defineProperties(list, {
      clientWidth: { get: () => width },
      scrollWidth: { get: () => Math.max(362, width) },
    });
    const more = { name: "显示其余 1 项" };
    act(() => resize());
    expect(screen.getByRole("button", more)).toBeVisible();
    width = 480;
    act(() => resize());
    await waitFor(() => expect(screen.queryByRole("button", more)).toBeNull());
    width = 310;
    act(() => resize());
    expect(screen.getByRole("button", more)).toBeVisible();
    expect(list.querySelector('[aria-current="page"]')).toHaveTextContent("评审");
  } finally {
    vi.unstubAllGlobals();
  }
});
