import { useState } from "react";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { expect, it, vi } from "vitest";
import {
  InboxTriage,
  type InboxTriageCategory,
  type InboxTriageItem,
  type InboxTriageProps,
} from "./InboxTriage";

const categories: InboxTriageCategory[] = [
  { id: "action", label: "待处理", icon: <svg data-testid="icon-action" /> },
  { id: "review", label: "待查阅", icon: <svg data-testid="icon-review" /> },
  { id: "archive", label: "归档", icon: <svg data-testid="icon-archive" /> },
];

const sampleItems: InboxTriageItem[] = [
  {
    id: "item-1",
    title: "供应商评审方案",
    summary: "需要在周一前确认最终候选名单",
    reason: "需要明确选择结果",
    timestamp: "09:41",
    avatar: "供",
    categoryId: "action",
  },
  {
    id: "item-2",
    title: "预算同步时间调整",
    summary: "询问是否可以将会议改至 11 点",
    reason: "等待是否同意新时间",
    timestamp: "08:57",
    avatar: "预",
    categoryId: "action",
  },
  {
    id: "item-3",
    title: "周度进展摘要",
    summary: "本周完成 14 项缺陷修复与验收",
    reason: "摘要类信息，可稍后浏览",
    timestamp: "08:30",
    avatar: "周",
    categoryId: "review",
  },
  {
    id: "item-4",
    title: "结算入账通知",
    summary: "本月结算款项已完成打款",
    reason: "仅作回执记录，无需处理",
    timestamp: "07:48",
    avatar: "结",
    categoryId: "archive",
  },
];

function StatefulTriage({
  initialItems = sampleItems,
  initialCategory,
  onMoveItem,
  onToggleAccept,
  onAcceptRemaining,
  ...rest
}: Partial<InboxTriageProps> & {
  initialItems?: InboxTriageItem[];
  initialCategory?: string;
}) {
  const [items, setItems] = useState(initialItems);
  return (
    <InboxTriage
      title="已整理 4 条记录"
      subtitle="分拣助手 · 工作区"
      icon={<svg data-testid="header-icon" />}
      status={{ label: "待复核", tone: "success" }}
      categories={categories}
      defaultCategory={initialCategory}
      {...rest}
      items={items}
      onMoveItem={(itemId, categoryId) => {
        setItems(prev => prev.map(item => (item.id === itemId ? { ...item, categoryId } : item)));
        onMoveItem?.(itemId, categoryId);
      }}
      onToggleAccept={(itemId, accepted) => {
        setItems(prev => prev.map(item => (item.id === itemId ? { ...item, accepted } : item)));
        onToggleAccept?.(itemId, accepted);
      }}
      onAcceptRemaining={ids => {
        setItems(prev => prev.map(item => (ids.includes(item.id) ? { ...item, accepted: true } : item)));
        onAcceptRemaining?.(ids);
      }}
    />
  );
}

it("渲染头部、状态徽标、分类标签页、分组条目和底部进度操作栏", () => {
  render(
    <InboxTriage
      title="已整理 4 条记录"
      subtitle="分拣助手 · 工作区"
      icon={<svg data-testid="header-icon" />}
      status={{ label: "待复核", tone: "success" }}
      categories={categories}
      items={sampleItems}
    />,
  );

  expect(screen.getByRole("heading", { level: 2, name: "已整理 4 条记录" })).toBeVisible();
  expect(screen.getByText("分拣助手 · 工作区")).toBeVisible();
  expect(screen.getByTestId("header-icon")).toBeInTheDocument();
  const statusBadge = screen.getByText("待复核").closest(".ui-inbox-triage-status");
  expect(statusBadge).toHaveAttribute("data-tone", "success");

  const tabs = screen.getAllByRole("tab");
  expect(tabs).toHaveLength(4);
  expect(tabs[0]).toHaveAttribute("aria-selected", "true");
  expect(tabs[0]).toHaveTextContent("全部4");
  expect(tabs[1]).toHaveTextContent("待处理2");
  expect(tabs[2]).toHaveTextContent("待查阅1");
  expect(tabs[3]).toHaveTextContent("归档1");

  const groupHeadings = screen.getAllByRole("heading", { level: 3 });
  expect(groupHeadings.map(heading => heading.textContent)).toEqual(["待处理2", "待查阅1", "归档1"]);

  expect(screen.getByText("供应商评审方案")).toBeVisible();
  expect(screen.getByText("需要在周一前确认最终候选名单")).toBeVisible();
  expect(screen.getByText("需要明确选择结果")).toBeVisible();
  expect(screen.getByText("09:41")).toBeVisible();

  const progress = screen.getByRole("progressbar", { name: "分类进度" });
  expect(progress).toHaveAttribute("aria-valuenow", "4");
  expect(progress).toHaveAttribute("aria-valuemax", "4");
  expect(screen.getByText("4 / 4")).toBeVisible();
  expect(screen.getByRole("button", { name: "确认 4 项" })).toBeEnabled();
});

it("已有业务分组只提供筛选，使用各组消息数，保留调用方的行和操作", () => {
  const change = vi.fn();
  const open = vi.fn();
  render(<InboxTriage title="来源" groups={[{ id: "a", label: "项目", count: 7 }, { id: "b", label: "私聊", count: 2 }]}
    activeCategory="a" onCategoryChange={change}>
    <button type="button" onClick={open}>查看原文</button>
  </InboxTriage>);
  expect(screen.getByRole("tab", { name: /全部.*9/ })).toBeVisible();
  expect(screen.getByRole("tab", { name: /项目.*7/ })).toHaveAttribute("aria-selected", "true");
  expect(screen.queryByRole("progressbar")).toBeNull();
  expect(screen.getAllByRole("button")).toHaveLength(1);
  fireEvent.click(screen.getByRole("button", { name: "查看原文" }));
  expect(open).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole("tab", { name: /私聊.*2/ }));
  expect(change).toHaveBeenCalledExactlyOnceWith("b");
  expect(screen.getByRole("tab", { name: /项目.*7/ })).toHaveAttribute("aria-selected", "true");
});

it("全部视图按分类分组并跳过空分组，单分类视图隐藏冗余分组标题并支持方向键切换", () => {
  const partialItems = sampleItems.filter(item => item.categoryId !== "archive");
  render(<InboxTriage title="分类视图" categories={categories} items={partialItems} />);

  expect(screen.getAllByRole("heading", { level: 3 }).map(heading => heading.textContent)).toEqual(["待处理2", "待查阅1"]);

  const actionTab = screen.getByRole("tab", { name: /待处理/ });
  fireEvent.click(actionTab);

  expect(actionTab).toHaveAttribute("aria-selected", "true");
  expect(screen.queryByRole("heading", { level: 3 })).toBeNull();
  expect(screen.getByText("供应商评审方案")).toBeVisible();
  expect(screen.getByText("预算同步时间调整")).toBeVisible();
  expect(screen.queryByText("周度进展摘要")).toBeNull();

  act(() => actionTab.focus());
  fireEvent.keyDown(actionTab, { key: "ArrowRight" });
  const reviewTab = screen.getByRole("tab", { name: /待查阅/ });
  expect(reviewTab).toHaveFocus();
  expect(reviewTab).toHaveAttribute("aria-selected", "true");
  expect(screen.getByText("周度进展摘要")).toBeVisible();
  expect(screen.queryByText("供应商评审方案")).toBeNull();
  expect(screen.queryByRole("heading", { level: 3 })).toBeNull();
});

it("通过分类下拉菜单支持点击移动、键盘上下选择与回车确认、Escape 回焦及外部点击关闭", async () => {
  const onMove = vi.fn();
  render(<StatefulTriage onMoveItem={onMove} />);

  const firstRow = screen.getByText("供应商评审方案").closest("li")!;
  const picker = within(firstRow).getByRole("button", { name: "待处理" });
  fireEvent.click(picker);

  expect(picker).toHaveAttribute("aria-expanded", "true");
  const menu = screen.getByRole("menu", { name: "移至" });
  expect(menu.parentElement).toBe(document.body);
  expect(within(menu).getByText("移至")).toBeVisible();

  const optionAction = within(menu).getByRole("menuitem", { name: "待处理" });
  const optionReview = within(menu).getByRole("menuitem", { name: "待查阅" });
  const optionArchive = within(menu).getByRole("menuitem", { name: "归档" });
  expect(optionAction).toHaveAttribute("data-selected", "true");
  expect(optionAction).toHaveFocus();

  fireEvent.keyDown(menu, { key: "End" });
  expect(optionArchive).toHaveFocus();
  fireEvent.keyDown(menu, { key: "ArrowUp" });
  expect(optionReview).toHaveFocus();
  fireEvent.keyDown(menu, { key: "Home" });
  expect(optionAction).toHaveFocus();
  fireEvent.keyDown(menu, { key: "ArrowDown" });
  expect(optionReview).toHaveFocus();
  fireEvent.keyDown(optionReview, { key: "Enter" });

  expect(onMove).toHaveBeenCalledExactlyOnceWith("item-1", "review");
  expect(screen.queryByRole("menu")).toBeNull();
  expect(screen.getByRole("tab", { name: /待处理/ })).toHaveTextContent("待处理1");
  expect(screen.getByRole("tab", { name: /待查阅/ })).toHaveTextContent("待查阅2");

  const movedRow = screen.getByText("供应商评审方案").closest("li")!;
  const movedPicker = within(movedRow).getByRole("button", { name: "待查阅" });
  fireEvent.click(movedPicker);
  const secondMenu = screen.getByRole("menu", { name: "移至" });
  expect(within(secondMenu).getByRole("menuitem", { name: "待查阅" })).toHaveFocus();

  fireEvent.keyDown(secondMenu, { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();
  expect(movedPicker).toHaveAttribute("aria-expanded", "false");
  expect(movedPicker).toHaveFocus();

  fireEvent.click(movedPicker);
  const thirdMenu = screen.getByRole("menu", { name: "移至" });
  fireEvent.click(within(thirdMenu).getByRole("menuitem", { name: "归档" }));
  expect(onMove).toHaveBeenLastCalledWith("item-1", "archive");
  expect(screen.queryByRole("menu")).toBeNull();

  const archivedRow = screen.getByText("供应商评审方案").closest("li")!;
  const archivedPicker = within(archivedRow).getByRole("button", { name: "归档" });
  fireEvent.click(archivedPicker);
  expect(screen.getByRole("menu", { name: "移至" })).toBeVisible();
  fireEvent.pointerDown(document.body);
  expect(screen.queryByRole("menu")).toBeNull();
  expect(archivedPicker).toHaveAttribute("aria-expanded", "false");
  await waitFor(() => expect(screen.queryByText("移至")).toBeNull());
});

it("单项确认按钮切换绿色激活状态并实时递减剩余待确认数量", () => {
  const onToggleAccept = vi.fn();
  render(<StatefulTriage onToggleAccept={onToggleAccept} />);

  const firstRow = screen.getByText("供应商评审方案").closest("li")!;
  const acceptBtn = within(firstRow).getByRole("button", { name: "确认此项" });
  expect(acceptBtn).toHaveAttribute("aria-pressed", "false");
  expect(acceptBtn).toHaveAttribute("data-accepted", "false");
  expect(screen.getByRole("button", { name: "确认 4 项" })).toBeEnabled();

  fireEvent.click(acceptBtn);

  expect(onToggleAccept).toHaveBeenCalledExactlyOnceWith("item-1", true);
  const cancelBtn = within(firstRow).getByRole("button", { name: "取消确认" });
  expect(cancelBtn).toHaveAttribute("aria-pressed", "true");
  expect(cancelBtn).toHaveAttribute("data-accepted", "true");
  expect(screen.getByRole("button", { name: "确认 3 项" })).toBeEnabled();
  expect(screen.getByText("4 / 4")).toBeVisible();

  fireEvent.click(cancelBtn);
  expect(onToggleAccept).toHaveBeenLastCalledWith("item-1", false);
  expect(within(firstRow).getByRole("button", { name: "确认此项" })).toHaveAttribute("aria-pressed", "false");
  expect(screen.getByRole("button", { name: "确认 4 项" })).toBeEnabled();
});

it("批量确认仅提交未确认项的标识，全部确认后显示完成文案并禁用按钮", () => {
  const onAcceptRemaining = vi.fn();
  const seeded: InboxTriageItem[] = sampleItems.map(item =>
    item.id === "item-2" ? { ...item, accepted: true } : item,
  );
  render(<StatefulTriage initialItems={seeded} onAcceptRemaining={onAcceptRemaining} />);

  const bulkButton = screen.getByRole("button", { name: "确认 3 项" });
  expect(bulkButton).toBeEnabled();
  fireEvent.click(bulkButton);

  expect(onAcceptRemaining).toHaveBeenCalledExactlyOnceWith(["item-1", "item-3", "item-4"]);
  const doneButton = screen.getByRole("button", { name: "已全部确认" });
  expect(doneButton).toBeDisabled();
  fireEvent.click(doneButton);
  expect(onAcceptRemaining).toHaveBeenCalledOnce();
});

it("支持受控与非受控分类切换模式", () => {
  const onCategoryChange = vi.fn();
  const { rerender } = render(
    <InboxTriage
      title="受控模式"
      categories={categories}
      items={sampleItems}
      activeCategory="all"
      onCategoryChange={onCategoryChange}
    />,
  );

  fireEvent.click(screen.getByRole("tab", { name: /待查阅/ }));
  expect(onCategoryChange).toHaveBeenCalledExactlyOnceWith("review");
  expect(screen.getByRole("tab", { name: /全部/ })).toHaveAttribute("aria-selected", "true");
  expect(screen.getByText("供应商评审方案")).toBeVisible();

  rerender(
    <InboxTriage
      title="受控模式"
      categories={categories}
      items={sampleItems}
      activeCategory="review"
      onCategoryChange={onCategoryChange}
    />,
  );
  expect(screen.getByRole("tab", { name: /待查阅/ })).toHaveAttribute("aria-selected", "true");
  expect(screen.getByText("周度进展摘要")).toBeVisible();
  expect(screen.queryByText("供应商评审方案")).toBeNull();
});

it("空分类与空列表显示空态文案并正确计算部分分类进度", () => {
  const partial: InboxTriageItem[] = [
    { id: "a", title: "已归类条目", categoryId: "action" },
    { id: "b", title: "待归类条目", categoryId: "" },
  ];
  render(
    <InboxTriage
      title="空态检查"
      categories={categories}
      items={partial}
      emptyText="当前分类暂无条目"
      allLabel="总览"
      formatProgress={(c, t) => `已分类 ${c} / ${t}`}
      formatAcceptAction={n => `一键确认 ${n}`}
    />,
  );

  expect(screen.getByText("已分类 1 / 2")).toBeVisible();
  expect(screen.getByRole("button", { name: "一键确认 2" })).toBeEnabled();
  expect(screen.getByRole("tab", { name: /总览/ })).toHaveAttribute("aria-selected", "true");

  fireEvent.click(screen.getByRole("tab", { name: /归档/ }));
  expect(screen.getByText("当前分类暂无条目")).toBeVisible();
});

it("在减少动态效果偏好下正常渲染并支持完整交互", () => {
  const onMove = vi.fn();
  const { container } = render(
    <MotionConfig reducedMotion="always">
      <StatefulTriage onMoveItem={onMove} />
    </MotionConfig>,
  );

  expect(container.querySelector(".ui-inbox-triage")).toHaveAttribute("data-reduce", "true");

  fireEvent.click(screen.getByRole("tab", { name: /待处理/ }));
  expect(screen.getByRole("tab", { name: /待处理/ })).toHaveAttribute("aria-selected", "true");
  expect(screen.queryByText("周度进展摘要")).toBeNull();

  const row = screen.getByText("供应商评审方案").closest("li")!;
  fireEvent.click(within(row).getByRole("button", { name: "待处理" }));
  const menu = screen.getByRole("menu", { name: "移至" });
  expect(menu).toHaveAttribute("data-reduce", "true");

  fireEvent.click(within(menu).getByRole("menuitem", { name: "归档" }));
  expect(onMove).toHaveBeenCalledExactlyOnceWith("item-1", "archive");
  expect(screen.queryByRole("menu")).toBeNull();
});
