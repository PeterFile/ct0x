import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { createRef, useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { HoverCard, HoverCardGroup, type HoverCardProps } from "./HoverCard";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function fakeTimers() {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
}

function mockRect(el: Element, rect: Partial<DOMRect>) {
  const full = {
    x: rect.left ?? 0,
    y: rect.top ?? 0,
    left: rect.left ?? 0,
    top: rect.top ?? 0,
    right: rect.right ?? (rect.left ?? 0) + (rect.width ?? 0),
    bottom: rect.bottom ?? (rect.top ?? 0) + (rect.height ?? 0),
    width: rect.width ?? 0,
    height: rect.height ?? 0,
    toJSON: () => ({}),
  };
  return vi.spyOn(el, "getBoundingClientRect").mockReturnValue(full as DOMRect);
}

it("悬停达到延迟后打开并同步无障碍属性，提前离开或触摸不打开", () => {
  fakeTimers();
  const onOpenChange = vi.fn();
  render(
    <HoverCard trigger={<button type="button">触发项</button>} onOpenChange={onOpenChange}>
      <div>预览正文</div>
    </HoverCard>,
  );

  const trigger = screen.getByRole("button", { name: "触发项" });
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(trigger).not.toHaveAttribute("aria-controls");

  fireEvent.pointerEnter(trigger, { pointerType: "touch" });
  act(() => vi.advanceTimersByTime(500));
  expect(screen.queryByRole("dialog")).toBeNull();

  fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(150));
  fireEvent.pointerLeave(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(600));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(onOpenChange).not.toHaveBeenCalled();

  fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(499));
  expect(screen.queryByRole("dialog")).toBeNull();
  act(() => vi.advanceTimersByTime(1));

  const dialog = screen.getByRole("dialog", { name: "预览卡片" });
  expect(dialog).toHaveTextContent("预览正文");
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  expect(trigger).toHaveAttribute("aria-controls", dialog.id);
  expect(onOpenChange).toHaveBeenCalledExactlyOnceWith(true);
});

it("移入卡片与重新移回触发器可取消关闭计时，包含悬停桥样式", () => {
  fakeTimers();
  const css = readFileSync(resolve(import.meta.dirname, "hover-card.css"), "utf8");
  expect(css).toContain(".ui-hover-card::before");
  expect(css).toContain("top: -10px");
  expect(css).toContain("bottom: -10px");

  render(
    <HoverCard
      trigger={<button type="button">详情触发</button>}
      aria-label="详情预览"
      openDelay={200}
      closeDelay={150}
    >
      <div>卡片内容</div>
    </HoverCard>,
  );

  const trigger = screen.getByRole("button", { name: "详情触发" });
  fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(200));
  const dialog = screen.getByRole("dialog", { name: "详情预览" });

  fireEvent.pointerLeave(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(100));
  fireEvent.pointerEnter(dialog, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(500));
  expect(screen.getByRole("dialog", { name: "详情预览" })).toBeInTheDocument();

  fireEvent.pointerLeave(dialog, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(100));
  fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(500));
  expect(screen.getByRole("dialog", { name: "详情预览" })).toBeInTheDocument();

  fireEvent.pointerLeave(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(149));
  expect(screen.getByRole("dialog", { name: "详情预览" })).toBeInTheDocument();
  act(() => vi.advanceTimersByTime(1));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(trigger).toHaveAttribute("aria-expanded", "false");
});

it("键盘聚焦立即打开，焦点进入卡片内保持打开，移出后关闭，指针点击聚焦不误开", () => {
  render(
    <>
      <HoverCard trigger={<button type="button">键盘触发</button>}>
        <button type="button">卡片按钮</button>
      </HoverCard>
      <button type="button">外部按钮</button>
    </>,
  );

  const trigger = screen.getByRole("button", { name: "键盘触发" });
  const outside = screen.getByRole("button", { name: "外部按钮" });

  fireEvent.pointerDown(trigger, { pointerType: "mouse" });
  fireEvent.focus(trigger);
  fireEvent.pointerUp(window);
  expect(screen.queryByRole("dialog")).toBeNull();

  act(() => trigger.focus());
  const dialog = screen.getByRole("dialog");
  const inner = within(dialog).getByRole("button", { name: "卡片按钮" });

  fireEvent.blur(trigger, { relatedTarget: inner });
  act(() => inner.focus());
  expect(screen.getByRole("dialog")).toBeInTheDocument();

  fireEvent.blur(inner, { relatedTarget: trigger });
  act(() => trigger.focus());
  expect(screen.getByRole("dialog")).toBeInTheDocument();

  fireEvent.blur(trigger, { relatedTarget: outside });
  act(() => outside.focus());
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("Escape 遵循输入法保护，关闭后恢复焦点且不重新打开，并阻止冒泡到外层弹窗", () => {
  const outerKeyDown = vi.fn();
  render(
    <dialog open aria-label="外层对话框" onKeyDown={outerKeyDown}>
      <HoverCard trigger={<button type="button">文档链接</button>}>
        <button type="button">查看详情</button>
      </HoverCard>
    </dialog>,
  );

  const trigger = screen.getByRole("button", { name: "文档链接" });
  act(() => trigger.focus());
  const action = screen.getByRole("button", { name: "查看详情" });
  fireEvent.blur(trigger, { relatedTarget: action });
  act(() => action.focus());

  fireEvent.keyDown(action, { key: "Escape", isComposing: true });
  expect(screen.getByRole("dialog", { name: "预览卡片" })).toBeInTheDocument();

  fireEvent.keyDown(action, { key: "Escape", keyCode: 229 });
  expect(screen.getByRole("dialog", { name: "预览卡片" })).toBeInTheDocument();

  outerKeyDown.mockClear();
  fireEvent.keyDown(action, { key: "Escape" });
  expect(outerKeyDown).not.toHaveBeenCalled();
  expect(screen.queryByRole("dialog", { name: "预览卡片" })).toBeNull();
  expect(trigger).toHaveFocus();
});

it("调用 api.close() 立即关闭卡片并通知变更", () => {
  fakeTimers();
  const onAction = vi.fn();
  const onOpenChange = vi.fn();
  render(
    <HoverCard
      trigger={<button type="button">资料入口</button>}
      onOpenChange={onOpenChange}
    >
      {api => (
        <button
          type="button"
          onClick={() => {
            onAction();
            api.close();
          }}
        >
          执行操作
        </button>
      )}
    </HoverCard>,
  );

  const trigger = screen.getByRole("button", { name: "资料入口" });
  fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(500));
  const dialog = screen.getByRole("dialog");
  fireEvent.pointerEnter(dialog, { pointerType: "mouse" });
  fireEvent.click(within(dialog).getByRole("button", { name: "执行操作" }));

  expect(onAction).toHaveBeenCalledOnce();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(onOpenChange.mock.calls).toEqual([[true], [false]]);
});

it("HoverCardGroup 内切换兄弟卡片立即关闭前一个并按热切换延迟打开", () => {
  fakeTimers();
  render(
    <HoverCardGroup warmWindow={350} warmOpenDelay={60}>
      <HoverCard trigger={<button type="button">卡片一</button>} aria-label="预览一">
        <div>内容一</div>
      </HoverCard>
      <HoverCard trigger={<button type="button">卡片二</button>} aria-label="预览二">
        <div>内容二</div>
      </HoverCard>
      <HoverCard trigger={<button type="button">卡片三</button>} aria-label="预览三">
        <div>内容三</div>
      </HoverCard>
    </HoverCardGroup>,
  );

  const first = screen.getByRole("button", { name: "卡片一" });
  const second = screen.getByRole("button", { name: "卡片二" });
  const third = screen.getByRole("button", { name: "卡片三" });

  fireEvent.pointerEnter(first, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(500));
  expect(screen.getByRole("dialog", { name: "预览一" })).toBeInTheDocument();

  fireEvent.pointerLeave(first, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(30));
  fireEvent.pointerEnter(second, { pointerType: "mouse" });

  expect(screen.queryByRole("dialog", { name: "预览一" })).toBeNull();
  act(() => vi.advanceTimersByTime(59));
  expect(screen.queryByRole("dialog", { name: "预览二" })).toBeNull();
  act(() => vi.advanceTimersByTime(1));
  expect(screen.getByRole("dialog", { name: "预览二" })).toBeInTheDocument();

  fireEvent.pointerLeave(second, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(150));
  expect(screen.queryByRole("dialog", { name: "预览二" })).toBeNull();

  act(() => vi.advanceTimersByTime(200));
  fireEvent.pointerEnter(third, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(60));
  expect(screen.getByRole("dialog", { name: "预览三" })).toBeInTheDocument();

  fireEvent.pointerLeave(third, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(150));
  expect(screen.queryByRole("dialog", { name: "预览三" })).toBeNull();

  act(() => vi.advanceTimersByTime(400));
  fireEvent.pointerEnter(first, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(60));
  expect(screen.queryByRole("dialog", { name: "预览一" })).toBeNull();
  act(() => vi.advanceTimersByTime(440));
  expect(screen.getByRole("dialog", { name: "预览一" })).toBeInTheDocument();
});

it("支持受控模式与非受控 defaultOpen", () => {
  fakeTimers();
  const changes = vi.fn();

  function Controlled() {
    const [open, setOpen] = useState(false);
    return (
      <>
        <HoverCard
          trigger={<button type="button">受控触发</button>}
          open={open}
          onOpenChange={next => {
            changes(next);
            setOpen(next);
          }}
        >
          <div>受控内容</div>
        </HoverCard>
        <button type="button" onClick={() => setOpen(true)}>
          外部打开
        </button>
      </>
    );
  }

  const { unmount } = render(<Controlled />);
  const trigger = screen.getByRole("button", { name: "受控触发" });
  fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(500));
  expect(screen.getByRole("dialog")).toHaveTextContent("受控内容");
  fireEvent.keyDown(trigger, { key: "Escape" });
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(changes.mock.calls).toEqual([[true], [false]]);

  fireEvent.click(screen.getByRole("button", { name: "外部打开" }));
  expect(screen.getByRole("dialog")).toBeInTheDocument();
  unmount();

  render(
    <HoverCard trigger={<button type="button">默认打开</button>} defaultOpen>
      <div>初始内容</div>
    </HoverCard>,
  );
  expect(screen.getByRole("dialog")).toHaveTextContent("初始内容");
  fireEvent.pointerDown(document.body);
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("默认 portal 挂载避免段落内 div 非法嵌套，且支持显式 portal={false} 内联渲染", () => {
  const consoleError = vi.spyOn(console, "error");
  const { container, rerender } = render(
    <p>
      前文
      <HoverCard trigger={<a href="#doc">段落链接</a>} defaultOpen>
        <div>块级预览内容</div>
      </HoverCard>
      后文
    </p>,
  );

  const paragraph = container.querySelector("p") as HTMLElement;
  const wrapper = container.querySelector(".ui-hover-card-root") as HTMLElement;
  const portalPanel = screen.getByRole("dialog");
  expect(consoleError).not.toHaveBeenCalled();
  expect(paragraph.querySelector("div")).toBeNull();
  expect(wrapper.tagName).toBe("SPAN");
  expect(wrapper).toHaveClass("ui-kit");
  expect(portalPanel).toHaveClass("ui-kit", "ui-hover-card");
  expect(wrapper.contains(portalPanel)).toBe(false);
  expect(portalPanel.parentElement).toBe(document.body);
  expect(portalPanel.style.position).toBe("fixed");

  rerender(
    <HoverCard trigger={<button type="button">内联触发</button>} defaultOpen portal={false}>
      <div>内联内容</div>
    </HoverCard>,
  );

  const inlineWrapper = container.querySelector(".ui-hover-card-root") as HTMLElement;
  const inlinePanel = screen.getByRole("dialog");
  expect(inlineWrapper).toHaveClass("ui-kit");
  expect(inlinePanel).toHaveClass("ui-kit", "ui-hover-card");
  expect(inlineWrapper.contains(inlinePanel)).toBe(true);
  expect(inlinePanel.style.position).toBe("absolute");
});

it("视口边缘碰撞自动翻转与偏移，关闭碰撞检测时保持原方向", () => {
  vi.stubGlobal("innerWidth", 600);
  vi.stubGlobal("innerHeight", 500);

  const renderCard = (props?: Partial<HoverCardProps>) => (
    <HoverCard
      trigger={<button type="button">边缘触发</button>}
      defaultOpen
      portal
      width={300}
      {...props}
    >
      <div>边缘内容</div>
    </HoverCard>
  );

  const { rerender } = render(renderCard({ placement: "bottom", avoidCollisions: true }));
  const trigger = screen.getByRole("button", { name: "边缘触发" });
  const panel = screen.getByRole("dialog");

  mockRect(trigger, { left: 480, top: 440, right: 560, bottom: 464, width: 80, height: 24 });
  mockRect(panel, { left: 0, top: 0, width: 300, height: 180 });
  act(() => {
    window.dispatchEvent(new Event("resize"));
  });

  expect(panel).toHaveAttribute("data-placement", "top");
  expect(panel.style.left).toBe("292px");
  expect(panel.style.top).toBe("252px");
  expect(panel.style.transformOrigin).toBe("228px 100%");

  rerender(renderCard({ placement: "bottom", avoidCollisions: false }));
  act(() => {
    window.dispatchEvent(new Event("scroll"));
  });
  expect(panel).toHaveAttribute("data-placement", "bottom");
  expect(panel.style.left).toBe("480px");
  expect(panel.style.top).toBe("472px");
});

it("缩放容器内的行内预览保持对齐、翻面和锚点", () => {
  const { rerender } = render(<HoverCard defaultOpen portal={false} align="end" width={320}
    trigger={<button type="button">链接</button>}>预览</HoverCard>);
  const trigger = screen.getByRole("button", { name: "链接" });
  const root = trigger.parentElement!;
  const panel = screen.getByRole("dialog");
  const rect = new DOMRect(550, 520, 150, 36);
  vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue(rect);
  vi.spyOn(root, "getBoundingClientRect").mockReturnValue(rect);
  vi.spyOn(root, "offsetWidth", "get").mockReturnValue(100);
  vi.spyOn(root, "offsetHeight", "get").mockReturnValue(24);
  vi.spyOn(panel, "offsetWidth", "get").mockReturnValue(320);
  vi.spyOn(panel, "offsetHeight", "get").mockReturnValue(180);
  vi.stubGlobal("innerWidth", 1024);
  vi.stubGlobal("innerHeight", 800);
  fireEvent(window, new Event("resize"));
  expect(panel.style.left).toBe("-220px");
  expect(panel.style.top).toBe("-188px");
  expect(panel.style.transformOrigin).toBe("270px 100%");
  rerender(<HoverCard defaultOpen portal={false} align="center" width={320}
    trigger={<button type="button">链接</button>}>预览</HoverCard>);
  expect(panel.style.left).toBe("-110px");
  expect(panel.style.transformOrigin).toBe("160px 100%");
});

it("disabled 阻止打开并在变为禁用时关闭已打开的卡片", () => {
  fakeTimers();
  const onOpenChange = vi.fn();
  const { rerender } = render(
    <HoverCard trigger={<button type="button">禁用触发</button>} disabled onOpenChange={onOpenChange}>
      <div>不可见内容</div>
    </HoverCard>,
  );

  const trigger = screen.getByRole("button", { name: "禁用触发" });
  fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(600));
  act(() => trigger.focus());
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(onOpenChange).not.toHaveBeenCalled();

  rerender(
    <HoverCard trigger={<button type="button">禁用触发</button>} disabled={false} onOpenChange={onOpenChange}>
      <div>可见内容</div>
    </HoverCard>,
  );
  fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(500));
  expect(screen.getByRole("dialog")).toHaveTextContent("可见内容");

  rerender(
    <HoverCard trigger={<button type="button">禁用触发</button>} disabled onOpenChange={onOpenChange}>
      <div>可见内容</div>
    </HoverCard>,
  );
  expect(screen.queryByRole("dialog")).toBeNull();

  rerender(
    <HoverCard trigger={<button type="button">禁用触发</button>} disabled={false} onOpenChange={onOpenChange}>
      <div>可见内容</div>
    </HoverCard>,
  );
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("遵循减少动态效果偏好并保留触发器原有 ref 与事件回调", async () => {
  const triggerRef = createRef<HTMLButtonElement>();
  const onEnter = vi.fn();
  const onFocus = vi.fn();

  render(
    <MotionConfig reducedMotion="always">
      <HoverCard
        trigger={
          <button ref={triggerRef} type="button" onPointerEnter={onEnter} onFocus={onFocus}>
            降级动画
          </button>
        }
      >
        <div>简化动效</div>
      </HoverCard>
    </MotionConfig>,
  );

  const trigger = screen.getByRole("button", { name: "降级动画" });
  expect(triggerRef.current).toBe(trigger);

  fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
  expect(onEnter).toHaveBeenCalledOnce();

  act(() => trigger.focus());
  expect(onFocus).toHaveBeenCalledOnce();

  const dialog = screen.getByRole("dialog");
  expect(dialog).toHaveAttribute("data-reduce", "true");

  fireEvent.keyDown(trigger, { key: "Escape" });
  await waitFor(() => expect(document.querySelector(".ui-hover-card")).toBeNull());
});

it("滚动容器内锚点滚出可视区自动关闭，滚回或仅面板内滚动不误关，等待打开时滚动取消计时", () => {
  fakeTimers();
  Object.defineProperty(window, "innerWidth", { value: 800, configurable: true });
  Object.defineProperty(window, "innerHeight", { value: 600, configurable: true });

  const { container } = render(
    <div>
      <div data-testid="other-scroll" style={{ overflowY: "auto", height: 100 }} />
      <div data-testid="history" style={{ overflowY: "auto", height: 200 }}>
        <HoverCard trigger={<button type="button">消息内触发</button>} openDelay={200}>
          <div data-testid="card-scroll">滚动预览正文</div>
        </HoverCard>
      </div>
    </div>,
  );

  const history = screen.getByTestId("history");
  const other = screen.getByTestId("other-scroll");
  const trigger = screen.getByRole("button", { name: "消息内触发" });
  mockRect(history, { left: 0, top: 100, right: 400, bottom: 300, width: 400, height: 200 });
  let triggerTop = 160;
  vi.spyOn(trigger, "getBoundingClientRect").mockImplementation(() => ({
    x: 20, y: triggerTop, left: 20, top: triggerTop, right: 120, bottom: triggerTop + 20, width: 100, height: 20, toJSON: () => ({}),
  }) as DOMRect);

  fireEvent.pointerEnter(trigger, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(100));
  fireEvent.scroll(history);
  act(() => vi.advanceTimersByTime(250));
  expect(screen.queryByRole("dialog")).toBeNull();

  fireEvent.pointerEnter(trigger, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(200));
  const dialog = screen.getByRole("dialog");
  expect(dialog).toBeInTheDocument();

  fireEvent.scroll(screen.getByTestId("card-scroll"));
  expect(screen.getByRole("dialog")).toBeInTheDocument();

  fireEvent.scroll(other);
  expect(screen.getByRole("dialog")).toBeInTheDocument();

  triggerTop = 130;
  fireEvent.scroll(history);
  expect(screen.getByRole("dialog")).toBeInTheDocument();

  triggerTop = 70;
  fireEvent.scroll(history);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(container.querySelector(".ui-hover-card-root")).toHaveAttribute("data-portal", "true");
});

it("拖拽选区期间抑制触发并关闭外部选区中的已开卡片，且支持非交互内联触发器无障碍描述", () => {
  fakeTimers();
  const css = readFileSync(resolve(import.meta.dirname, "hover-card.css"), "utf8");
  expect(css).toContain('.ui-hover-card-root[data-portal="true"]');
  expect(css).toContain("display: inline;");

  render(
    <div>
      <p data-testid="prose">
        普通文字{" "}
        <HoverCard trigger={<mark tabIndex={0}>@林青</mark>} aria-label="成员预览 林青" openDelay={200}>
          <div data-testid="card-text">林青 开发</div>
        </HoverCard>
      </p>
    </div>,
  );

  const mark = screen.getByText("@林青");
  expect(mark).not.toHaveAttribute("aria-expanded");
  expect(mark).not.toHaveAttribute("aria-controls");

  fireEvent.pointerEnter(mark, { pointerType: "mouse", buttons: 1 });
  act(() => vi.advanceTimersByTime(300));
  expect(screen.queryByRole("dialog")).toBeNull();

  fireEvent.pointerEnter(mark, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(100));
  fireEvent.pointerDown(mark, { pointerType: "mouse", button: 0, buttons: 1 });
  act(() => vi.advanceTimersByTime(250));
  expect(screen.queryByRole("dialog")).toBeNull();

  fireEvent.pointerEnter(mark, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(200));
  const dialog = screen.getByRole("dialog", { name: "成员预览 林青" });
  expect(mark).toHaveAttribute("aria-describedby", dialog.id);

  const cardTextNode = screen.getByTestId("card-text").firstChild!;
  const getSelectionSpy = vi.spyOn(window, "getSelection").mockReturnValue({
    isCollapsed: false,
    anchorNode: cardTextNode,
    focusNode: cardTextNode,
    toString: () => "林青",
  } as unknown as Selection);
  act(() => {
    document.dispatchEvent(new Event("selectionchange"));
  });
  expect(screen.getByRole("dialog", { name: "成员预览 林青" })).toBeInTheDocument();

  const proseNode = screen.getByTestId("prose").firstChild!;
  getSelectionSpy.mockReturnValue({
    isCollapsed: false,
    anchorNode: proseNode,
    focusNode: mark.firstChild,
    toString: () => "普通文字 @林青",
  } as unknown as Selection);
  act(() => {
    document.dispatchEvent(new Event("selectionchange"));
  });
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(mark).not.toHaveAttribute("aria-describedby");
});

it("Hover Intent 在快速划过时推迟打开，停稳后展开并同步 data-hover-open，点击内部按钮立即关闭", () => {
  fakeTimers();
  const onInnerClick = vi.fn();
  render(
    <HoverCard
      trigger={
        <mark>
          <button type="button" onClick={onInnerClick}>长名称触发器</button>
        </mark>
      }
      aria-label="意图预览"
      openDelay={300}
      closeDelay={200}
    >
      <div>详情内容</div>
    </HoverCard>,
  );

  const button = screen.getByRole("button", { name: "长名称触发器" });
  const mark = button.parentElement as HTMLElement;

  fireEvent.pointerEnter(mark, { pointerType: "mouse", clientX: 10, clientY: 10 });
  act(() => vi.advanceTimersByTime(150));
  fireEvent.pointerMove(mark, { pointerType: "mouse", clientX: 50, clientY: 10 });
  act(() => vi.advanceTimersByTime(200));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(mark).not.toHaveAttribute("data-hover-open");

  fireEvent.pointerMove(mark, { pointerType: "mouse", clientX: 53, clientY: 11 });
  act(() => vi.advanceTimersByTime(100));
  const dialog = screen.getByRole("dialog", { name: "意图预览" });
  expect(dialog).toBeInTheDocument();
  expect(mark).toHaveAttribute("data-hover-open", "true");

  fireEvent.click(button);
  expect(onInnerClick).toHaveBeenCalledOnce();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(mark).not.toHaveAttribute("data-hover-open");
});
