import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { DropdownMenu, type DropdownMenuGroup } from "./DropdownMenu";

afterEach(() => {
  vi.restoreAllMocks();
});

it("点击触发器切换菜单并维护正确的 ARIA 属性与触发器回调", () => {
  const triggerClick = vi.fn();
  const groups: DropdownMenuGroup[] = [
    {
      items: [
        { id: "edit", label: "编辑", shortcut: "⌘E" },
        { id: "copy", label: "复制", shortcut: ["⌘", "D"] },
      ],
    },
  ];

  render(
    <DropdownMenu
      trigger={<button type="button" onClick={triggerClick}>更多操作</button>}
      groups={groups}
    />,
  );

  const trigger = screen.getByRole("button", { name: "更多操作" });
  expect(trigger).toHaveAttribute("aria-haspopup", "menu");
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(trigger).not.toHaveAttribute("aria-controls");
  expect(screen.queryByRole("menu")).toBeNull();

  fireEvent.click(trigger);
  expect(triggerClick).toHaveBeenCalledTimes(1);
  const menu = screen.getByRole("menu", { name: "下拉菜单" });
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  expect(trigger).toHaveAttribute("aria-controls", menu.id);
  expect(screen.getByText("⌘E")).toBeVisible();
  expect(screen.getByText("⌘D")).toBeVisible();

  fireEvent.click(trigger);
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(trigger).not.toHaveAttribute("aria-controls");
  expect(screen.queryByRole("menu")).toBeNull();
});

it("点击普通菜单项触发 onSelect 并自动关闭，支持描述、徽章、计数、分组分隔线和禁用项", () => {
  const onEdit = vi.fn();
  const onKeepOpen = vi.fn();
  const onDisabled = vi.fn();

  const groups: DropdownMenuGroup[] = [
    { items: [] },
    {
      id: "primary",
      label: "常用操作",
      items: [
        {
          id: "edit",
          label: "编辑项目",
          description: "修改基础信息",
          icon: <svg data-testid="edit-icon" />,
          badge: "88%",
          count: 0,
          onSelect: onEdit,
        },
        {
          id: "pin",
          label: "保持打开",
          closeOnSelect: false,
          onSelect: onKeepOpen,
        },
        {
          id: "locked",
          label: "已锁定",
          disabled: true,
          onSelect: onDisabled,
        },
      ],
    },
    { items: [] },
    {
      id: "danger-group",
      items: [
        { id: "delete", label: "删除项目", tone: "danger" },
      ],
    },
  ];

  render(
    <DropdownMenu
      menuLabel="项目操作"
      trigger={<button type="button">操作</button>}
      groups={groups}
    />,
  );

  const trigger = screen.getByRole("button", { name: "操作" });
  fireEvent.click(trigger);

  const menu = screen.getByRole("menu", { name: "项目操作" });
  expect(within(menu).getAllByRole("separator")).toHaveLength(1);
  expect(within(menu).getByText("常用操作")).toBeVisible();
  expect(within(menu).getByTestId("edit-icon")).toBeInTheDocument();
  expect(within(menu).getByText("修改基础信息")).toBeVisible();
  expect(within(menu).getByText("88%")).toBeVisible();
  expect(within(menu).getByText("0")).toBeVisible();

  const dangerItem = within(menu).getByRole("menuitem", { name: "删除项目" });
  expect(dangerItem).toHaveAttribute("data-tone", "danger");

  const lockedItem = within(menu).getByRole("menuitem", { name: "已锁定" });
  expect(lockedItem).toBeDisabled();
  fireEvent.click(lockedItem);
  expect(onDisabled).not.toHaveBeenCalled();

  fireEvent.click(within(menu).getByRole("menuitem", { name: "保持打开" }));
  expect(onKeepOpen).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("menu", { name: "项目操作" })).toBeVisible();

  fireEvent.click(within(menu).getByRole("menuitem", { name: "编辑项目" }));
  expect(onEdit).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("menu")).toBeNull();
  expect(trigger).toHaveFocus();
});

it("可勾选项切换状态并默认保持菜单打开，同组未勾选项保留对齐槽位，可配置关闭", () => {
  const onSelect = vi.fn();

  function StatefulCheckMenu() {
    const [selected, setSelected] = useState<Record<string, boolean>>({
      paid: true,
      draft: false,
      quick: false,
    });

    const groups: DropdownMenuGroup[] = [
      {
        label: "状态",
        items: [
          {
            id: "paid",
            label: "已完成",
            checked: selected.paid,
            count: 128,
            onCheckedChange: next => setSelected(prev => ({ ...prev, paid: next })),
            onSelect,
          },
          {
            id: "draft",
            label: "草稿",
            checked: selected.draft,
            count: 15,
            onCheckedChange: next => setSelected(prev => ({ ...prev, draft: next })),
          },
          {
            id: "quick",
            label: "切换后关闭",
            checked: selected.quick,
            closeOnSelect: true,
            onCheckedChange: next => setSelected(prev => ({ ...prev, quick: next })),
          },
        ],
      },
    ];

    return (
      <DropdownMenu
        trigger={<button type="button">状态筛选</button>}
        groups={groups}
      />
    );
  }

  render(<StatefulCheckMenu />);
  fireEvent.click(screen.getByRole("button", { name: "状态筛选" }));

  const paid = screen.getByRole("menuitemcheckbox", { name: "已完成" });
  const draft = screen.getByRole("menuitemcheckbox", { name: "草稿" });
  const quick = screen.getByRole("menuitemcheckbox", { name: "切换后关闭" });

  expect(paid).toHaveAttribute("aria-checked", "true");
  expect(draft).toHaveAttribute("aria-checked", "false");
  expect(paid.querySelector(".ui-dropdown-check svg")).not.toBeNull();
  expect(draft.querySelector(".ui-dropdown-check")).not.toBeNull();
  expect(draft.querySelector(".ui-dropdown-check svg")).toBeNull();

  fireEvent.click(paid);
  expect(onSelect).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("menu")).toBeVisible();
  expect(screen.getByRole("menuitemcheckbox", { name: "已完成" })).toHaveAttribute("aria-checked", "false");

  fireEvent.click(draft);
  expect(screen.getByRole("menu")).toBeVisible();
  expect(screen.getByRole("menuitemcheckbox", { name: "草稿" })).toHaveAttribute("aria-checked", "true");

  fireEvent.click(quick);
  expect(screen.queryByRole("menu")).toBeNull();
});

it("键盘方向键、Home/End、Enter/Space 与 Escape 正常工作，且遵循输入法保护", () => {
  const onFirst = vi.fn();
  const onThird = vi.fn();
  const onFourth = vi.fn();
  const parentKeyDown = vi.fn();

  const groups: DropdownMenuGroup[] = [
    {
      items: [
        { id: "first", label: "第一项", onSelect: onFirst },
        { id: "second", label: "禁用项", disabled: true },
        { id: "third", label: "第三项", onSelect: onThird },
        { id: "fourth", label: "第四项", onSelect: onFourth },
      ],
    },
  ];

  render(
    <div onKeyDown={parentKeyDown}>
      <DropdownMenu
        trigger={<button type="button">键盘菜单</button>}
        groups={groups}
      />
    </div>,
  );

  const trigger = screen.getByRole("button", { name: "键盘菜单" });
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  const menu = screen.getByRole("menu");
  expect(menu).toHaveFocus();

  const first = screen.getByRole("menuitem", { name: "第一项" });
  const third = screen.getByRole("menuitem", { name: "第三项" });
  const fourth = screen.getByRole("menuitem", { name: "第四项" });

  expect(menu).toHaveAttribute("aria-activedescendant", first.id);
  expect(first).toHaveAttribute("data-active", "true");

  fireEvent.keyDown(menu, { key: "ArrowDown" });
  expect(menu).toHaveAttribute("aria-activedescendant", third.id);

  fireEvent.keyDown(menu, { key: "End" });
  expect(menu).toHaveAttribute("aria-activedescendant", fourth.id);

  fireEvent.keyDown(menu, { key: "Home" });
  expect(menu).toHaveAttribute("aria-activedescendant", first.id);

  fireEvent.keyDown(menu, { key: "ArrowUp" });
  expect(menu).toHaveAttribute("aria-activedescendant", fourth.id);

  fireEvent.keyDown(menu, { key: "Enter", isComposing: true });
  expect(onFourth).not.toHaveBeenCalled();

  fireEvent.keyDown(menu, { key: "Escape", isComposing: true });
  expect(screen.getByRole("menu")).toBeVisible();

  parentKeyDown.mockClear();
  fireEvent.keyDown(menu, { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();
  expect(trigger).toHaveFocus();
  expect(parentKeyDown).not.toHaveBeenCalled();

  fireEvent.keyDown(trigger, { key: "ArrowUp" });
  const reopened = screen.getByRole("menu");
  expect(reopened).toHaveAttribute("aria-activedescendant", screen.getByRole("menuitem", { name: "第四项" }).id);

  fireEvent.keyDown(reopened, { key: " " });
  expect(onFourth).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("menu")).toBeNull();

  fireEvent.click(trigger, { detail: 1 });
  const thirdOpen = screen.getByRole("menu");
  expect(thirdOpen).not.toHaveAttribute("aria-activedescendant");
  fireEvent.keyDown(thirdOpen, { key: "ArrowDown" });
  fireEvent.keyDown(thirdOpen, { key: "ArrowDown" });
  fireEvent.keyDown(thirdOpen, { key: "Enter" });
  expect(onThird).toHaveBeenCalledTimes(1);
});

it.each(["Enter", " "])("键盘打开后跳过禁用项，按 %j 直接执行首个可用项", key => {
  const disabled = vi.fn();
  const first = vi.fn();
  const second = vi.fn();
  render(<DropdownMenu trigger={<button type="button">操作</button>} groups={[{ items: [
    { id: "locked", label: "锁定", disabled: true, onSelect: disabled },
    { id: "view", label: "查看", onSelect: first },
    { id: "edit", label: "编辑", onSelect: second },
  ] }]} />);
  const trigger = screen.getByRole("button", { name: "操作" });
  fireEvent.click(trigger, { detail: 0 });
  const menu = screen.getByRole("menu");
  expect(menu).toHaveFocus();
  expect(menu).toHaveAttribute("aria-activedescendant", screen.getByRole("menuitem", { name: "查看" }).id);
  fireEvent.keyDown(menu, { key });
  expect(first).toHaveBeenCalledOnce();
  expect(disabled).not.toHaveBeenCalled();
  expect(second).not.toHaveBeenCalled();
  expect(trigger).toHaveFocus();

  fireEvent.click(trigger, { detail: 0 });
  const reopened = screen.getByRole("menu");
  fireEvent.keyDown(reopened, { key: "ArrowDown" });
  expect(reopened).toHaveAttribute("aria-activedescendant", screen.getByRole("menuitem", { name: "编辑" }).id);
  fireEvent.keyDown(reopened, { key });
  expect(second).toHaveBeenCalledOnce();

  fireEvent.click(trigger, { detail: 0 });
  const focused = screen.getByRole("menuitem", { name: "编辑" });
  fireEvent.focus(focused);
  fireEvent.keyDown(focused, { key });
  expect(second).toHaveBeenCalledTimes(2);
  expect(first).toHaveBeenCalledOnce();
});

it("searchable 支持实时过滤、空态展示、搜索框内键盘选择以及关闭后清空查询", () => {
  const onSelectAlpha = vi.fn();
  const onSelectBeta = vi.fn();
  const onSubmit = vi.fn(event => event.preventDefault());

  const groups: DropdownMenuGroup[] = [
    {
      label: "状态",
      items: [
        { id: "alpha", label: "进行中", description: "当前任务", keywords: ["running"], onSelect: onSelectAlpha },
        { id: "beta", label: "待审核", keywords: ["pending", "review"], onSelect: onSelectBeta },
      ],
    },
  ];

  render(
    <form onSubmit={onSubmit}>
      <DropdownMenu
        searchable
        searchPlaceholder="筛选状态..."
        emptyText="没有匹配的状态"
        trigger={<button type="button">筛选</button>}
        groups={groups}
      />
    </form>,
  );

  const trigger = screen.getByRole("button", { name: "筛选" });
  fireEvent.click(trigger);

  const searchInput = screen.getByRole("searchbox", { name: "筛选状态..." });
  expect(searchInput).toHaveFocus();

  fireEvent.change(searchInput, { target: { value: "review" } });
  expect(screen.queryByRole("menuitem", { name: "进行中" })).toBeNull();
  expect(screen.getByRole("menuitem", { name: "待审核" })).toBeVisible();

  fireEvent.keyDown(searchInput, { key: " " });
  expect(onSelectBeta).not.toHaveBeenCalled();

  fireEvent.change(searchInput, { target: { value: "不存在的关键词" } });
  expect(screen.getByRole("status")).toHaveTextContent("没有匹配的状态");
  fireEvent.keyDown(searchInput, { key: "Enter" });
  expect(onSubmit).not.toHaveBeenCalled();

  fireEvent.change(searchInput, { target: { value: "" } });
  fireEvent.keyDown(searchInput, { key: "ArrowDown" });
  fireEvent.keyDown(searchInput, { key: "ArrowDown" });
  fireEvent.keyDown(searchInput, { key: "Enter" });
  expect(onSelectBeta).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("menu")).toBeNull();

  fireEvent.click(trigger);
  const nextSearch = screen.getByRole("searchbox", { name: "筛选状态..." });
  expect(nextSearch).toHaveValue("");
  expect(screen.getByRole("menuitem", { name: "进行中" })).toBeVisible();
  expect(screen.getByRole("menuitem", { name: "待审核" })).toBeVisible();

  fireEvent.change(nextSearch, { target: { value: "当前任务" } });
  fireEvent.keyDown(nextSearch, { key: "Enter" });
  expect(onSelectAlpha).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("menu")).toBeNull();
});

it("支持 header、静态 footer 与函数式 footer 调用 api.close()", () => {
  const onApply = vi.fn();
  const onClear = vi.fn();
  const groups: DropdownMenuGroup[] = [
    { items: [{ id: "a", label: "选项 A", checked: true }] },
  ];

  const { rerender } = render(
    <DropdownMenu
      header={<div><strong>当前账号</strong><span>team@example.com</span></div>}
      footer={<span>版本 1.0</span>}
      trigger={<button type="button">账号</button>}
      groups={groups}
    />,
  );

  const trigger = screen.getByRole("button", { name: "账号" });
  fireEvent.click(trigger);
  expect(screen.getByText("当前账号")).toBeVisible();
  expect(screen.getByText("team@example.com")).toBeVisible();
  expect(screen.getByText("版本 1.0")).toBeVisible();

  rerender(
    <DropdownMenu
      header={<div>顶部标题</div>}
      footer={api => (
        <div>
          <button type="button" onClick={onClear}>清空</button>
          <button type="button" onClick={() => { onApply(); api.close(); }}>应用</button>
        </div>
      )}
      trigger={<button type="button">账号</button>}
      groups={groups}
    />,
  );

  fireEvent.click(screen.getByRole("button", { name: "清空" }));
  expect(onClear).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("menu")).toBeVisible();

  fireEvent.click(screen.getByRole("button", { name: "应用" }));
  expect(onApply).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("menu")).toBeNull();
  expect(trigger).toHaveFocus();
});

it("点击菜单外部关闭且不抢回焦点，菜单内部点击不触发外部关闭", () => {
  render(
    <div>
      <button type="button">外部按钮</button>
      <DropdownMenu
        trigger={<button type="button">打开菜单</button>}
        groups={[{ items: [{ id: "one", label: "一项", checked: false }] }]}
      />
    </div>,
  );

  fireEvent.click(screen.getByRole("button", { name: "打开菜单" }));
  const item = screen.getByRole("menuitemcheckbox", { name: "一项" });
  fireEvent.pointerDown(item);
  expect(screen.getByRole("menu")).toBeVisible();

  const outside = screen.getByRole("button", { name: "外部按钮" });
  outside.focus();
  fireEvent.pointerDown(outside);
  expect(screen.queryByRole("menu")).toBeNull();
  expect(outside).toHaveFocus();
});

it("支持 portal 渲染到 body 或原生 dialog，以及碰撞翻转与对齐原点", () => {
  vi.spyOn(window, "innerWidth", "get").mockReturnValue(800);
  vi.spyOn(window, "innerHeight", "get").mockReturnValue(400);

  const { container, rerender } = render(
    <DropdownMenu
      portal={false}
      align="start"
      trigger={<button type="button">行内菜单</button>}
      groups={[{ items: [{ id: "x", label: "项目 X" }] }]}
    />,
  );

  fireEvent.click(screen.getByRole("button", { name: "行内菜单" }));
  const inlineMenu = screen.getByRole("menu");
  expect(container.contains(inlineMenu)).toBe(true);
  expect(inlineMenu.style.position).toBe("absolute");
  expect(inlineMenu.style.transformOrigin).toBe("0% 0%");

  rerender(
    <DropdownMenu
      portal
      placement="bottom"
      align="end"
      avoidCollisions
      trigger={<button type="button">传送菜单</button>}
      groups={[{ items: [{ id: "x", label: "项目 X" }] }]}
    />,
  );

  const portalTrigger = screen.getByRole("button", { name: "传送菜单" });
  vi.spyOn(portalTrigger, "getBoundingClientRect").mockReturnValue(new DOMRect(600, 350, 32, 32));
  const offsetHeightSpy = vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(180);
  const offsetWidthSpy = vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(248);

  fireEvent.click(portalTrigger);
  fireEvent.click(portalTrigger);
  const portalMenu = screen.getByRole("menu");
  expect(portalMenu.parentElement).toBe(document.body);
  expect(portalMenu.style.position).toBe("fixed");
  expect(portalMenu).toHaveAttribute("data-side", "top");
  expect(portalMenu.style.transformOrigin).toBe("100% 100%");

  offsetHeightSpy.mockRestore();
  offsetWidthSpy.mockRestore();

  rerender(
    <DropdownMenu
      portal={false}
      align="center"
      avoidCollisions={false}
      trigger={<button type="button">居中菜单</button>}
      groups={[{ items: [{ id: "c", label: "居中项" }] }]}
    />,
  );
  expect(screen.getByRole("menu").style.transformOrigin).toBe("50% 0%");

  rerender(
    <dialog open>
      <DropdownMenu
        portal
        trigger={<button type="button">弹窗菜单</button>}
        groups={[{ items: [{ id: "d", label: "弹窗项" }] }]}
      />
    </dialog>,
  );

  fireEvent.click(screen.getByRole("button", { name: "弹窗菜单" }));
  expect(screen.getByRole("menu").parentElement).toBe(screen.getByRole("dialog"));
});

it("快速重开时仅保留当前菜单，选择弹窗操作不把焦点移回触发器", () => {
  const openDialog = vi.fn();
  const trigger = <button type="button">操作</button>;
  const { rerender } = render(<DropdownMenu trigger={trigger}
    groups={[{ items: [{ id: "stop", label: "停止", opensDialog: true, onSelect: openDialog }] }]} />);
  const button = screen.getByRole("button", { name: "操作" });
  fireEvent.click(button);
  const previous = screen.getByRole("menu");
  fireEvent.click(screen.getByRole("menuitem", { name: "停止" }));
  expect(openDialog).toHaveBeenCalledOnce();
  expect(button).not.toHaveFocus();
  expect(previous).not.toHaveFocus();
  rerender(<DropdownMenu trigger={trigger} groups={[{ items: [{ id: "view", label: "查看" }] }]} />);
  fireEvent.click(button);
  expect(screen.queryByText("停止")).toBeNull();
  expect(screen.getByRole("menuitem", { name: "查看" })).toBeInTheDocument();
  expect(previous).not.toBeInTheDocument();
});

it("缩放容器内的右对齐菜单以触发器右边缘为准，并按屏幕空间翻面", () => {
  render(<DropdownMenu align="end" width={240} trigger={<button type="button">更多</button>}
    groups={[{ items: [{ id: "one", label: "项目" }] }]} />);
  const trigger = screen.getByRole("button", { name: "更多" });
  const root = trigger.parentElement!;
  vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue(new DOMRect(600, 520, 48, 48));
  vi.spyOn(root, "getBoundingClientRect").mockReturnValue(new DOMRect(600, 520, 48, 48));
  vi.spyOn(root, "offsetWidth", "get").mockReturnValue(32);
  vi.spyOn(root, "offsetHeight", "get").mockReturnValue(32);
  vi.spyOn(window, "innerHeight", "get").mockReturnValue(800);
  fireEvent.click(trigger);
  const menu = screen.getByRole("menu");
  vi.spyOn(menu, "offsetWidth", "get").mockReturnValue(240);
  vi.spyOn(menu, "offsetHeight", "get").mockReturnValue(180);
  fireEvent(window, new Event("resize"));
  expect(menu.style.left).toBe("-208px");
  expect(menu.style.top).toBe("-186px");
  expect(menu).toHaveAttribute("data-side", "top");
});

it("disabled 阻止打开并在变为禁用时自动关闭已打开菜单", () => {
  const onOpenChange = vi.fn();
  const groups: DropdownMenuGroup[] = [
    { items: [{ id: "a", label: "项 A" }] },
  ];

  const { rerender } = render(
    <DropdownMenu
      disabled
      onOpenChange={onOpenChange}
      trigger={<button type="button">禁用菜单</button>}
      groups={groups}
    />,
  );

  const trigger = screen.getByRole("button", { name: "禁用菜单" });
  expect(trigger).toBeDisabled();
  fireEvent.click(trigger);
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  expect(screen.queryByRole("menu")).toBeNull();
  expect(onOpenChange).not.toHaveBeenCalled();

  rerender(
    <DropdownMenu
      disabled={false}
      onOpenChange={onOpenChange}
      trigger={<button type="button">禁用菜单</button>}
      groups={groups}
    />,
  );
  fireEvent.click(trigger);
  expect(screen.getByRole("menu")).toBeVisible();

  rerender(
    <DropdownMenu
      disabled
      onOpenChange={onOpenChange}
      trigger={<button type="button">禁用菜单</button>}
      groups={groups}
    />,
  );
  expect(screen.queryByRole("menu")).toBeNull();

  rerender(
    <DropdownMenu
      disabled={false}
      onOpenChange={onOpenChange}
      trigger={<button type="button">禁用菜单</button>}
      groups={groups}
    />,
  );
  expect(screen.queryByRole("menu")).toBeNull();
});

it("支持受控模式与非受控 defaultOpen 模式", () => {
  const groups: DropdownMenuGroup[] = [
    { items: [{ id: "a", label: "默认可见" }] },
  ];

  const { unmount } = render(
    <DropdownMenu
      defaultOpen
      trigger={<button type="button">默认打开</button>}
      groups={groups}
    />,
  );
  expect(screen.getByRole("menu")).toBeVisible();
  unmount();

  const onOpenChange = vi.fn();

  function Controlled() {
    const [open, setOpen] = useState(false);
    return (
      <>
        <button type="button" onClick={() => setOpen(true)}>外部展开</button>
        <DropdownMenu
          open={open}
          onOpenChange={next => {
            onOpenChange(next);
            setOpen(next);
          }}
          trigger={<button type="button">受控触发</button>}
          groups={groups}
        />
      </>
    );
  }

  render(<Controlled />);
  expect(screen.queryByRole("menu")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "外部展开" }));
  expect(screen.getByRole("menu")).toBeVisible();

  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(onOpenChange).toHaveBeenCalledWith(false);
  expect(screen.queryByRole("menu")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "受控触发" }));
  expect(onOpenChange).toHaveBeenLastCalledWith(true);
  expect(screen.getByRole("menu")).toBeVisible();
});

it("无底部可聚焦控件时按 Tab 或 Shift+Tab 关闭菜单，有底部可聚焦按钮时按 Tab 不提前关闭", () => {
  const groups: DropdownMenuGroup[] = [
    {
      items: [
        { id: "first", label: "第一项" },
        { id: "second", label: "第二项" },
      ],
    },
  ];

  const { rerender } = render(
    <DropdownMenu
      portal
      trigger={<button type="button">无底栏菜单</button>}
      groups={groups}
    />,
  );

  const portalTrigger = screen.getByRole("button", { name: "无底栏菜单" });
  fireEvent.click(portalTrigger);
  const portalMenu = screen.getByRole("menu");
  expect(fireEvent.keyDown(portalMenu, { key: "Tab" })).toBe(true);
  expect(portalTrigger).toHaveFocus();
  expect(screen.queryByRole("menu")).toBeNull();

  rerender(
    <DropdownMenu
      portal={false}
      trigger={<button type="button">行内无底栏</button>}
      groups={groups}
    />,
  );

  const inlineTrigger = screen.getByRole("button", { name: "行内无底栏" });
  fireEvent.click(inlineTrigger);
  expect(fireEvent.keyDown(screen.getByRole("menu"), { key: "Tab", shiftKey: true })).toBe(true);
  expect(inlineTrigger).toHaveFocus();
  expect(screen.queryByRole("menu")).toBeNull();

  rerender(
    <DropdownMenu
      searchable
      footer={api => (
        <div>
          <button type="button">清空</button>
          <button type="button" onClick={() => api.close()}>应用</button>
        </div>
      )}
      trigger={<button type="button">有底栏菜单</button>}
      groups={groups}
    />,
  );

  fireEvent.click(screen.getByRole("button", { name: "有底栏菜单" }));
  const search = screen.getByRole("searchbox");
  expect(search).toHaveFocus();
  fireEvent.keyDown(search, { key: "Tab" });
  expect(screen.getByRole("menu")).toBeVisible();

  const clearButton = screen.getByRole("button", { name: "清空" });
  clearButton.focus();
  expect(clearButton).toHaveFocus();
  expect(screen.getByRole("menu")).toBeVisible();

  search.focus();
  fireEvent.keyDown(search, { key: "Tab", shiftKey: true });
  expect(screen.queryByRole("menu")).toBeNull();
});

it("菜单项支持外链 describedBy 并在 dialog[open] 中通过 portal 挂载于弹层层级", () => {
  const css = readFileSync(resolve(import.meta.dirname, "dropdown-menu.css"), "utf8");
  expect(css).toContain("z-index: var(--layer-popover);");
  expect(css).not.toContain("z-index: 60;");

  render(
    <dialog open aria-label="外层对话框">
      <DropdownMenu
        portal
        menuLabel="弹窗内操作"
        trigger={<button type="button">打开菜单</button>}
        groups={[{
          items: [
            { id: "normal", label: "普通项", description: "基础说明", describedBy: "external-limit" },
            { id: "disabled", label: "禁用项", disabled: true, describedBy: "external-limit" },
            { id: "modal", label: "打开子弹窗", opensDialog: true },
          ],
        }]}
        footer={<small id="external-limit" role="status">达到上限，请先移除。</small>}
      />
    </dialog>,
  );

  const dialog = screen.getByRole("dialog", { name: "外层对话框" });
  const trigger = within(dialog).getByRole("button", { name: "打开菜单" });
  fireEvent.click(trigger);

  const menu = within(dialog).getByRole("menu", { name: "弹窗内操作" });
  expect(dialog.contains(menu)).toBe(true);
  expect(within(menu).getByRole("menuitem", { name: "普通项" })).toHaveAccessibleDescription("基础说明 达到上限，请先移除。");
  expect(within(menu).getByRole("menuitem", { name: "禁用项" })).toHaveAccessibleDescription("达到上限，请先移除。");

  fireEvent.click(within(menu).getByRole("menuitem", { name: "打开子弹窗" }));
  expect(screen.queryByRole("menu")).toBeNull();
  expect(trigger).not.toHaveFocus();
});
