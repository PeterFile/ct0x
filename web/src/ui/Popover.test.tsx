import { createRef, useState, type MouseEvent as ReactMouseEvent } from "react";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { afterEach, expect, it, vi } from "vitest";
import { Popover } from "./Popover";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("点击触发器切换展开与收起，并维护触发器 ARIA、标题说明与箭头", async () => {
  const prevent = vi.fn((event: ReactMouseEvent<HTMLButtonElement>) => event.preventDefault());
  const { container, rerender } = render(
    <Popover
      title="共享预测"
      description="团队成员可查看此文档"
      trigger={<button type="button" onClick={prevent}>共享</button>}
    >
      <p>正文内容</p>
    </Popover>
  );

  const trigger = screen.getByRole("button", { name: "共享" });
  expect(trigger).toHaveAttribute("aria-haspopup", "dialog");
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(trigger).not.toHaveAttribute("aria-controls");
  expect(screen.queryByRole("dialog")).toBeNull();

  fireEvent.click(trigger);
  expect(prevent).toHaveBeenCalledOnce();
  expect(screen.queryByRole("dialog")).toBeNull();

  rerender(
    <Popover
      title="共享预测"
      description="团队成员可查看此文档"
      trigger={<button type="button">共享</button>}
    >
      <p>正文内容</p>
    </Popover>
  );

  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "共享预测" });
  expect(dialog).toHaveAccessibleDescription("团队成员可查看此文档");
  expect(dialog).toHaveClass("ui-kit", "ui-popover-panel");
  expect(container.firstElementChild).toHaveClass("ui-kit", "ui-popover");
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  expect(trigger).toHaveAttribute("aria-controls", dialog.id);
  expect(dialog.querySelector(".ui-popover-arrow")).toBeInTheDocument();

  rerender(
    <Popover
      aria-label="快捷操作"
      arrow={false}
      trigger={<button type="button">共享</button>}
    >
      <p>无标题正文</p>
    </Popover>
  );

  const unlabeled = screen.getByRole("dialog", { name: "快捷操作" });
  expect(unlabeled.querySelector(".ui-popover-arrow")).toBeNull();

  fireEvent.click(trigger);
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(trigger).not.toHaveAttribute("aria-controls");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

it("按 Escape 关闭并回焦，忽略输入法组合键且优先关闭嵌套内层弹层", async () => {
  render(
    <MotionConfig reducedMotion="always">
      <Popover title="外层" trigger={<button type="button">打开外层</button>}>
        <input aria-label="外层输入" />
        <Popover portal title="内层" trigger={<button type="button">打开内层</button>}>
          <input aria-label="内层输入" />
        </Popover>
      </Popover>
    </MotionConfig>
  );

  const outerTrigger = screen.getByRole("button", { name: "打开外层" });
  fireEvent.click(outerTrigger);
  const outerInput = screen.getByRole("textbox", { name: "外层输入" });
  await waitFor(() => expect(outerInput).toHaveFocus());

  fireEvent.keyDown(document, { key: "Escape", isComposing: true });
  fireEvent.keyDown(document, { key: "Escape", keyCode: 229 });
  expect(screen.getByRole("dialog", { name: "外层" })).toBeInTheDocument();

  const innerTrigger = screen.getByRole("button", { name: "打开内层" });
  fireEvent.click(innerTrigger);
  const innerInput = screen.getByRole("textbox", { name: "内层输入" });
  await waitFor(() => expect(innerInput).toHaveFocus());

  fireEvent.keyDown(document, { key: "Escape" });
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "内层" })).toBeNull());
  expect(screen.getByRole("dialog", { name: "外层" })).toBeInTheDocument();
  await waitFor(() => expect(innerTrigger).toHaveFocus());

  fireEvent.keyDown(document, { key: "Escape" });
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "外层" })).toBeNull());
  await waitFor(() => expect(outerTrigger).toHaveFocus());
});

it("浮层优先响应 Escape，退场中重新展开仍然可见", async () => {
  const parent = vi.fn();
  render(<div onKeyDown={parent}>
    <Popover portal initialFocus="panel" aria-label="参与成员" trigger={<button type="button">列表</button>}>
      <button type="button">成员</button>
    </Popover>
  </div>);
  const trigger = screen.getByRole("button", { name: "列表" });
  fireEvent.click(trigger);
  const panel = screen.getByRole("dialog");
  await waitFor(() => expect(panel).toHaveFocus());
  fireEvent.keyDown(panel, { key: "Escape" });
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(parent).not.toHaveBeenCalled();
  fireEvent.click(trigger);
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  await waitFor(() => expect(screen.getByRole("button", { name: "成员" })).toBeVisible());
  await waitFor(() => expect(screen.getByRole("dialog")).toHaveFocus());
  trigger.focus();
  fireEvent.keyDown(trigger, { key: "Escape" });
  expect(parent).not.toHaveBeenCalled();
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(trigger).toHaveFocus();
});

it("点击外部空白关闭并回焦，点击外部其他控件关闭但不抢夺焦点，点击嵌套弹层内部不关闭", async () => {
  render(
    <MotionConfig reducedMotion="always">
      <div data-testid="blank">页面空白</div>
      <button type="button">外部按钮</button>
      <Popover title="成员权限" trigger={<button type="button">权限</button>}>
        <input aria-label="邮箱" />
        <Popover portal title="角色" trigger={<button type="button">选择角色</button>}>
          <button type="button">仅可查看</button>
        </Popover>
      </Popover>
    </MotionConfig>
  );

  const trigger = screen.getByRole("button", { name: "权限" });
  fireEvent.click(trigger);
  const email = screen.getByRole("textbox", { name: "邮箱" });
  await waitFor(() => expect(email).toHaveFocus());

  fireEvent.click(screen.getByRole("button", { name: "选择角色" }));
  const roleOption = screen.getByRole("button", { name: "仅可查看" });
  fireEvent.pointerDown(roleOption);
  expect(screen.getByRole("dialog", { name: "成员权限" })).toBeInTheDocument();
  expect(screen.getByRole("dialog", { name: "角色" })).toBeInTheDocument();

  act(() => email.focus());
  fireEvent.pointerDown(screen.getByTestId("blank"));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "成员权限" })).toBeNull());
  await waitFor(() => expect(trigger).toHaveFocus());

  fireEvent.click(trigger);
  await waitFor(() => expect(screen.getByRole("textbox", { name: "邮箱" })).toHaveFocus());
  const outsideButton = screen.getByRole("button", { name: "外部按钮" });
  fireEvent.pointerDown(outsideButton);
  act(() => outsideButton.focus());
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "成员权限" })).toBeNull());
  expect(outsideButton).toHaveFocus();
});

it("支持默认中文关闭按钮、自定义 closeLabel 与 render-prop api.close()", async () => {
  const { rerender } = render(
    <MotionConfig reducedMotion="always">
      <Popover showClose title="邀请成员" trigger={<button type="button">邀请</button>}>
        {({ close }) => (
          <>
            <input aria-label="成员邮箱" />
            <button type="button" onClick={close}>完成</button>
          </>
        )}
      </Popover>
    </MotionConfig>
  );

  const trigger = screen.getByRole("button", { name: "邀请" });
  fireEvent.click(trigger);
  const input = screen.getByRole("textbox", { name: "成员邮箱" });
  const closeButton = screen.getByRole("button", { name: "关闭" });
  await waitFor(() => expect(input).toHaveFocus());

  fireEvent.click(closeButton);
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await waitFor(() => expect(trigger).toHaveFocus());

  rerender(
    <MotionConfig reducedMotion="always">
      <Popover showClose closeLabel="收起面板" title="邀请成员" trigger={<button type="button">邀请</button>}>
        {({ close }) => (
          <>
            <input aria-label="成员邮箱" />
            <button type="button" onClick={close}>完成</button>
          </>
        )}
      </Popover>
    </MotionConfig>
  );

  fireEvent.click(trigger);
  expect(screen.getByRole("button", { name: "收起面板" })).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "完成" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await waitFor(() => expect(trigger).toHaveFocus());
});

it("区分非受控与受控模式，受控仅 open 时不抢焦点也不劫持页面 Escape", async () => {
  const uncontrolledChange = vi.fn();
  const { unmount } = render(
    <MotionConfig reducedMotion="always">
      <Popover
        defaultOpen
        onOpenChange={uncontrolledChange}
        title="默认展开"
        trigger={<button type="button">触发</button>}
      >
        <input aria-label="内容" />
      </Popover>
    </MotionConfig>
  );

  expect(screen.getByRole("dialog", { name: "默认展开" })).toBeInTheDocument();
  expect(screen.getByRole("textbox", { name: "内容" })).not.toHaveFocus();
  fireEvent.click(screen.getByRole("button", { name: "触发" }));
  expect(uncontrolledChange).toHaveBeenCalledExactlyOnceWith(false);
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  unmount();

  const onChange = vi.fn();
  function Controlled() {
    const [open, setOpen] = useState(false);
    return (
      <MotionConfig reducedMotion="always">
        <button type="button">外部</button>
        <button type="button" onClick={() => setOpen(true)}>程序打开</button>
        <Popover
          open={open}
          onOpenChange={(next) => {
            onChange(next);
            setOpen(next);
          }}
          title="受控弹层"
          trigger={<button type="button">受控触发</button>}
        >
          <input aria-label="受控输入" />
        </Popover>
      </MotionConfig>
    );
  }

  render(<Controlled />);
  const outside = screen.getByRole("button", { name: "外部" });
  act(() => outside.focus());
  fireEvent.click(screen.getByRole("button", { name: "程序打开" }));
  expect(screen.getByRole("dialog", { name: "受控弹层" })).toBeInTheDocument();
  const controlledInput = screen.getByRole("textbox", { name: "受控输入" });
  expect(controlledInput).not.toHaveFocus();

  fireEvent.keyDown(document, { key: "Escape" });
  expect(onChange).not.toHaveBeenCalled();
  expect(screen.getByRole("dialog", { name: "受控弹层" })).toBeInTheDocument();

  act(() => controlledInput.focus());
  fireEvent.keyDown(document, { key: "Escape" });
  expect(onChange).toHaveBeenCalledExactlyOnceWith(false);
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "受控弹层" })).toBeNull());
});

it("portal 模式挂载到 document.body 并保持 ui-kit 作用域与 Tab 顺序及 inert 保护", async () => {
  vi.spyOn(HTMLElement.prototype, "getClientRects").mockImplementation(() => [new DOMRect(0, 0, 80, 32)] as unknown as DOMRectList);

  const { container } = render(
    <MotionConfig reducedMotion="always">
      <div>
        <Popover portal title="传送面板" trigger={<button type="button">打开传送</button>}>
          <button type="button">第一项</button>
          <button type="button">第二项</button>
        </Popover>
        <button type="button">后续按钮</button>
      </div>
    </MotionConfig>
  );

  const trigger = screen.getByRole("button", { name: "打开传送" });
  fireEvent.click(trigger);

  const dialog = screen.getByRole("dialog", { name: "传送面板" });
  expect(dialog.parentElement).toBe(document.body);
  expect(container.contains(dialog)).toBe(false);
  expect(dialog).toHaveClass("ui-kit", "ui-popover-panel", "ui-popover-portal");
  expect(dialog).toHaveAttribute("data-popover-portal", "");

  const first = within(dialog).getByRole("button", { name: "第一项" });
  const second = within(dialog).getByRole("button", { name: "第二项" });
  await waitFor(() => expect(first).toHaveFocus());

  fireEvent.keyDown(first, { key: "Tab", shiftKey: true });
  expect(trigger).toHaveFocus();
  expect(screen.getByRole("dialog", { name: "传送面板" })).toBeInTheDocument();

  fireEvent.keyDown(trigger, { key: "Tab" });
  expect(first).toHaveFocus();

  act(() => second.focus());
  const tabOut = new KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true });
  fireEvent(second, tabOut);
  expect(tabOut.defaultPrevented).toBe(false);
  expect(dialog.inert).toBe(true);
  expect(trigger).toHaveFocus();
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "传送面板" })).toBeNull());

  fireEvent.click(trigger);
  await waitFor(() => expect(screen.getByRole("button", { name: "第一项" })).toHaveFocus());
  const nextControl = screen.getByRole("button", { name: "后续按钮" });
  fireEvent.blur(screen.getByRole("button", { name: "第一项" }), { relatedTarget: nextControl });
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "传送面板" })).toBeNull());
});

it("disabled 时禁止打开并在禁用切换时立即收起", async () => {
  const onOpenChange = vi.fn();
  const { rerender } = render(
    <MotionConfig reducedMotion="always">
      <Popover disabled onOpenChange={onOpenChange} title="禁用测试" trigger={<button type="button">操作</button>}>
        <p>内容</p>
      </Popover>
    </MotionConfig>
  );

  const trigger = screen.getByRole("button", { name: "操作" });
  fireEvent.click(trigger);
  expect(onOpenChange).not.toHaveBeenCalled();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(trigger).toHaveAttribute("aria-expanded", "false");

  rerender(
    <MotionConfig reducedMotion="always">
      <Popover disabled={false} onOpenChange={onOpenChange} title="禁用测试" trigger={<button type="button">操作</button>}>
        <p>内容</p>
      </Popover>
    </MotionConfig>
  );

  fireEvent.click(trigger);
  expect(screen.getByRole("dialog", { name: "禁用测试" })).toBeInTheDocument();
  expect(trigger).toHaveAttribute("aria-expanded", "true");

  rerender(
    <MotionConfig reducedMotion="always">
      <Popover disabled onOpenChange={onOpenChange} title="禁用测试" trigger={<button type="button">操作</button>}>
        <p>内容</p>
      </Popover>
    </MotionConfig>
  );

  expect(trigger).toHaveAttribute("aria-expanded", "false");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

it("支持 initialFocus、autoFocus 关闭及无焦点元素回退，并在退出后恢复焦点", async () => {
  const targetRef = createRef<HTMLInputElement>();
  const { rerender } = render(
    <Popover
      title="指定焦点"
      initialFocus={targetRef}
      trigger={<button type="button">编辑</button>}
    >
      <button type="button">前置按钮</button>
      <input ref={targetRef} aria-label="目标输入框" />
    </Popover>
  );

  let trigger = screen.getByRole("button", { name: "编辑" });
  fireEvent.click(trigger);
  await waitFor(() => expect(targetRef.current).toHaveFocus());
  fireEvent.keyDown(document, { key: "Escape" });
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await waitFor(() => expect(trigger).toHaveFocus());

  rerender(
    <MotionConfig reducedMotion="always">
      <Popover
        title="禁止自动聚焦"
        autoFocus={false}
        trigger={<button type="button">编辑</button>}
      >
        <input aria-label="不自动聚焦" />
      </Popover>
    </MotionConfig>
  );

  trigger = screen.getByRole("button", { name: "编辑" });
  act(() => trigger.focus());
  fireEvent.click(trigger);
  await new Promise((resolve) => requestAnimationFrame(() => resolve(undefined)));
  expect(screen.getByRole("textbox", { name: "不自动聚焦" })).not.toHaveFocus();
  expect(trigger).toHaveFocus();
  fireEvent.click(trigger);
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  rerender(
    <MotionConfig reducedMotion="always">
      <Popover title="纯文本" trigger={<button type="button">编辑</button>}>
        <p>没有可聚焦控件</p>
      </Popover>
    </MotionConfig>
  );

  trigger = screen.getByRole("button", { name: "编辑" });
  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "纯文本" });
  await waitFor(() => expect(dialog).toHaveFocus());
});

it("视口底部空间不足时翻转到上方，并响应 ResizeObserver 重定位", () => {
  let onResize: (() => void) | undefined;
  vi.stubGlobal(
    "ResizeObserver",
    class {
      private notify: () => void;
      constructor(notify: () => void) {
        this.notify = notify;
      }
      observe(target: Element) {
        if (target.hasAttribute("data-popover-panel")) onResize = this.notify;
      }
      unobserve() {}
      disconnect() {}
    }
  );
  vi.spyOn(window, "innerHeight", "get").mockReturnValue(400);
  vi.spyOn(window, "innerWidth", "get").mockReturnValue(800);
  vi.spyOn(document.documentElement, "clientWidth", "get").mockReturnValue(800);

  let panelHeight = 200;
  const origWidth = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetWidth");
  const origHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetHeight");
  Object.defineProperty(HTMLElement.prototype, "offsetWidth", { configurable: true, get() { return this.hasAttribute("data-popover-panel") ? 320 : 80; } });
  Object.defineProperty(HTMLElement.prototype, "offsetHeight", { configurable: true, get() { return this.hasAttribute("data-popover-panel") ? panelHeight : 32; } });

  try {
    const { rerender } = render(
      <Popover title="定位测试" trigger={<button type="button">触发</button>}>
        <p>内容</p>
      </Popover>
    );

    const trigger = screen.getByRole("button", { name: "触发" });
    const wrap = trigger.parentElement!;
    vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue(new DOMRect(300, 250, 80, 32));
    vi.spyOn(wrap, "getBoundingClientRect").mockReturnValue(new DOMRect(300, 250, 80, 32));

    fireEvent.click(trigger);
    const dialog = screen.getByRole("dialog", { name: "定位测试" });
    expect(dialog.style.transformOrigin).toMatch(/ 100%$/);
    expect(dialog.querySelector(".ui-popover-arrow-down")).toBeInTheDocument();

    panelHeight = 80;
    act(() => onResize?.());
    expect(dialog.style.transformOrigin).toMatch(/ 0%$/);
    expect(dialog.querySelector(".ui-popover-arrow-up")).toBeInTheDocument();

    panelHeight = 200;
    rerender(
      <Popover avoidCollisions={false} title="定位测试" trigger={<button type="button">触发</button>}>
        <p>内容</p>
      </Popover>
    );
    expect(screen.getByRole("dialog", { name: "定位测试" }).style.transformOrigin).toMatch(/ 0%$/);
  } finally {
    if (origWidth) Object.defineProperty(HTMLElement.prototype, "offsetWidth", origWidth);
    if (origHeight) Object.defineProperty(HTMLElement.prototype, "offsetHeight", origHeight);
  }
});
