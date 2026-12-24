import { fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { ContextMenu, type ContextMenuGroup } from "./ContextMenu";

afterEach(() => {
  vi.restoreAllMocks();
});

it("按分组渲染菜单项与分隔线并跳过空分组", () => {
  const onClose = vi.fn();
  const { rerender } = render(
    <ContextMenu
      x={20}
      y={30}
      label="空菜单"
      groups={[[], []]}
      onClose={onClose}
    />,
  );
  expect(screen.queryByRole("menu")).toBeNull();

  const groups: ContextMenuGroup[] = [
    [],
    [{ id: "open", label: "打开", hint: "主视图", icon: "settings", onSelect: vi.fn() }],
    [],
    [{ id: "archive", label: "归档", icon: "archive", onSelect: vi.fn() }],
    [{ id: "delete", label: "删除", icon: "trash", danger: true, onSelect: vi.fn() }],
    [],
  ];
  rerender(<ContextMenu x={20} y={30} label="频道操作" groups={groups} onClose={onClose} />);

  const menu = screen.getByRole("menu", { name: "频道操作" });
  expect(menu.parentElement).toBe(document.body);
  expect(within(menu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["打开主视图", "归档", "删除"]);
  expect(within(menu).getAllByRole("separator")).toHaveLength(2);
  expect(within(menu).getByRole("menuitem", { name: "删除" })).toHaveClass("danger");
  expect(within(menu).getByRole("menuitem", { name: "打开主视图" })).toHaveFocus();
});

it("键盘导航跳过禁用项，全禁用时聚焦菜单容器，父级重渲染不重置焦点", () => {
  const groups: ContextMenuGroup[] = [
    [
      { id: "first", label: "首项禁用", disabled: true, onSelect: vi.fn() },
      { id: "second", label: "第二项", onSelect: vi.fn() },
    ],
    [
      { id: "third", label: "第三项禁用", disabled: true, onSelect: vi.fn() },
      { id: "fourth", label: "第四项", onSelect: vi.fn() },
      { id: "fifth", label: "第五项", onSelect: vi.fn() },
    ],
  ];
  const { rerender } = render(<ContextMenu x={10} y={10} label="操作" groups={groups} onClose={() => {}} />);

  const menu = screen.getByRole("menu", { name: "操作" });
  const second = screen.getByRole("menuitem", { name: "第二项" });
  const fourth = screen.getByRole("menuitem", { name: "第四项" });
  const fifth = screen.getByRole("menuitem", { name: "第五项" });
  expect(second).toHaveFocus();

  fireEvent.keyDown(menu, { key: "ArrowDown" });
  expect(fourth).toHaveFocus();

  rerender(<ContextMenu x={10} y={10} label="操作" groups={groups} onClose={() => {}} />);
  expect(fourth).toHaveFocus();

  fireEvent.keyDown(menu, { key: "ArrowDown" });
  expect(fifth).toHaveFocus();

  fireEvent.keyDown(menu, { key: "ArrowDown" });
  expect(second).toHaveFocus();

  fireEvent.keyDown(menu, { key: "ArrowUp" });
  expect(fifth).toHaveFocus();

  fireEvent.keyDown(menu, { key: "Home" });
  expect(second).toHaveFocus();

  fireEvent.keyDown(menu, { key: "End" });
  expect(fifth).toHaveFocus();

  rerender(
    <ContextMenu
      x={10}
      y={20}
      label="全禁用"
      groups={[[{ id: "only", label: "不可用", disabled: true, onSelect: vi.fn() }]]}
      onClose={() => {}}
    />,
  );
  const disabledMenu = screen.getByRole("menu", { name: "全禁用" });
  expect(disabledMenu).toHaveFocus();
  fireEvent.keyDown(disabledMenu, { key: "ArrowDown" });
  expect(disabledMenu).toHaveFocus();
});

it("点击菜单项与 Escape/Tab 触发对应关闭原因", () => {
  const events: string[] = [];
  const onClose = vi.fn((reason: string) => events.push(`close:${reason}`));
  const onSelect = vi.fn(() => events.push("select"));
  const parentKeyDown = vi.fn();

  render(
    <div onKeyDown={parentKeyDown}>
      <ContextMenu
        x={40}
        y={40}
        label="操作"
        groups={[[{ id: "run", label: "执行", onSelect }]]}
        onClose={onClose}
      />
    </div>,
  );

  const menu = screen.getByRole("menu", { name: "操作" });
  fireEvent.click(screen.getByRole("menuitem", { name: "执行" }));
  expect(onClose).toHaveBeenCalledWith("select");
  expect(onSelect).toHaveBeenCalledTimes(1);
  expect(events).toEqual(["close:select", "select"]);

  const escapeEvent = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
  fireEvent(menu, escapeEvent);
  expect(escapeEvent.defaultPrevented).toBe(true);
  expect(onClose).toHaveBeenLastCalledWith("escape");
  expect(parentKeyDown).not.toHaveBeenCalled();

  fireEvent.keyDown(menu, { key: "Tab" });
  expect(onClose).toHaveBeenLastCalledWith("escape");
  expect(onClose).toHaveBeenCalledTimes(3);
  expect(parentKeyDown).not.toHaveBeenCalled();
});

it("外部交互与窗口事件关闭菜单，菜单内部滚动与点击不关闭", () => {
  const onClose = vi.fn();
  render(
    <div>
      <button type="button">外部按钮</button>
      <ContextMenu
        x={40}
        y={40}
        label="操作"
        groups={[[{ id: "item", label: "第一项", onSelect: vi.fn() }]]}
        onClose={onClose}
      />
    </div>,
  );

  const menu = screen.getByRole("menu", { name: "操作" });
  const item = screen.getByRole("menuitem", { name: "第一项" });
  const outside = screen.getByRole("button", { name: "外部按钮" });

  fireEvent.scroll(menu);
  fireEvent.scroll(item);
  fireEvent.pointerDown(item);
  const innerContext = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
  fireEvent(menu, innerContext);
  expect(innerContext.defaultPrevented).toBe(true);
  expect(onClose).not.toHaveBeenCalled();

  fireEvent.pointerDown(outside);
  expect(onClose).toHaveBeenNthCalledWith(1, "dismiss");

  fireEvent.contextMenu(outside);
  expect(onClose).toHaveBeenNthCalledWith(2, "dismiss");

  fireEvent.scroll(outside);
  expect(onClose).toHaveBeenNthCalledWith(3, "dismiss");

  fireEvent.scroll(window);
  expect(onClose).toHaveBeenNthCalledWith(4, "dismiss");

  fireEvent.resize(window);
  expect(onClose).toHaveBeenNthCalledWith(5, "dismiss");

  fireEvent.blur(window);
  expect(onClose).toHaveBeenNthCalledWith(6, "dismiss");
});

it("时间线自动滚动不关闭锚定于频道顶栏的菜单，滚动锚点所在区域仍关闭", () => {
  const onClose = vi.fn();
  const { container } = render(<div>
    <header><button type="button">项目资料</button></header>
    <section aria-label="消息时间线" />
  </div>);
  const trigger = screen.getByRole("button", { name: "项目资料" });
  render(<ContextMenu x={20} y={40} label="资料" anchor={trigger} onClose={onClose}
    groups={[[{ id: "changes", label: "项目变更", onSelect: vi.fn() }, { id: "skills", label: "项目技能", onSelect: vi.fn() }]]} />);
  const last = screen.getByRole("menuitem", { name: "项目技能" });
  fireEvent.keyDown(screen.getByRole("menu"), { key: "End" });
  fireEvent.scroll(screen.getByRole("region", { name: "消息时间线" }));
  expect(last).toHaveFocus();
  expect(onClose).not.toHaveBeenCalled();
  fireEvent.scroll(trigger.parentElement!);
  expect(onClose).toHaveBeenCalledWith("dismiss");
  fireEvent.scroll(window);
  expect(onClose).toHaveBeenCalledTimes(2);
  container.remove();
  fireEvent.scroll(document.body);
  expect(onClose).toHaveBeenCalledTimes(3);
});

it("避开风险提示，右侧空间不足时移到提示下方，不覆盖前一行", () => {
  vi.spyOn(window, "innerWidth", "get").mockReturnValue(400);
  vi.spyOn(window, "innerHeight", "get").mockReturnValue(500);
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 200, 120));
  const avoid = document.createElement("button");
  avoid.getBoundingClientRect = () => new DOMRect(80, 100, 260, 50);
  render(<ContextMenu x={100} y={110} label="操作" avoid={avoid} onClose={vi.fn()}
    groups={[[{ id: "copy", label: "复制", onSelect: vi.fn() }]]} />);
  const menu = screen.getByRole("menu", { name: "操作" });
  expect(menu.style.left).toBe("100px");
  expect(menu.style.top).toBe("158px");
});

it("贴近视口边缘时翻转并限制在边距内，且同一次 contextmenu 挂载后不会立即关闭", () => {
  vi.spyOn(window, "innerWidth", "get").mockReturnValue(400);
  vi.spyOn(window, "innerHeight", "get").mockReturnValue(300);
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
    x: 0,
    y: 0,
    width: 200,
    height: 120,
    top: 0,
    left: 0,
    right: 200,
    bottom: 120,
    toJSON: () => ({}),
  });

  function Harness() {
    const [pos, setPos] = useState<{ x: number; y: number } | null>(null);
    return (
      <>
        <div
          data-testid="target"
          onContextMenu={event => {
            event.preventDefault();
            setPos({ x: event.clientX, y: event.clientY });
          }}
        >
          目标
        </div>
        {pos && (
          <ContextMenu
            x={pos.x}
            y={pos.y}
            label="边界菜单"
            groups={[[{ id: "a", label: "项", onSelect: vi.fn() }]]}
            onClose={() => setPos(null)}
          />
        )}
      </>
    );
  }

  render(<Harness />);
  fireEvent.contextMenu(screen.getByTestId("target"), { clientX: 350, clientY: 260 });
  const menu = screen.getByRole("menu", { name: "边界菜单" });
  expect(menu.style.position).toBe("fixed");
  expect(menu.style.left).toBe("150px");
  expect(menu.style.top).toBe("140px");

  fireEvent.contextMenu(screen.getByTestId("target"), { clientX: 398, clientY: 298 });
  expect(menu.style.left).toBe("192px");
  expect(menu.style.top).toBe("172px");

  fireEvent.contextMenu(screen.getByTestId("target"), { clientX: 2, clientY: 4 });
  expect(menu.style.left).toBe("8px");
  expect(menu.style.top).toBe("8px");
});

it("原生弹窗内的菜单留在弹窗中，输入法取消选词时不关闭", () => {
  const onClose = vi.fn();
  const { rerender } = render(<dialog open><button>打开</button></dialog>);
  const anchor = screen.getByRole("button", { name: "打开" });
  rerender(<dialog open>
    <button>打开</button>
    <ContextMenu x={10} y={20} label="操作" anchor={anchor} onClose={onClose}
      groups={[[{ id: "edit", label: "编辑", onSelect: vi.fn() }]]} />
  </dialog>);
  const item = within(screen.getByRole("dialog")).getByRole("menuitem", { name: "编辑" });
  expect(item).toHaveFocus();
  fireEvent.keyDown(item, { key: "Escape", isComposing: true });
  expect(onClose).not.toHaveBeenCalled();
  fireEvent.keyDown(item, { key: "Escape" });
  expect(onClose).toHaveBeenCalledExactlyOnceWith("escape");
});
