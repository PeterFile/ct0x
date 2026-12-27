import { act, fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Breadcrumbs } from "./Breadcrumb";
import { PageHeader } from "./PageHeader";
import { Tabs } from "./Tabs";

it("页头组合真实导航和操作，保留页面传入的标题级别与回执", () => {
  const close = vi.fn();
  const { rerender } = render(<PageHeader title={<h2>任务</h2>} badge="只读" metadata={<span>项目已归档</span>}
    breadcrumb={<Breadcrumbs items={[{ label: "项目" }, { label: "任务" }]} />}
    actions={<button onClick={close}>返回</button>}
    tabs={<Tabs items={[{ label: "详情", value: "detail" }]} />}>
    <p role="status">已更新</p>
  </PageHeader>);
  expect(screen.getByRole("heading", { level: 2, name: "任务" })).toBeVisible();
  expect(screen.getByRole("navigation")).toHaveTextContent("项目");
  expect(screen.getByRole("tab", { name: "详情" })).toBeVisible();
  expect(screen.getByText("只读")).toBeVisible();
  expect(screen.getByText("项目已归档")).toBeVisible();
  expect(screen.getByRole("status")).toHaveTextContent("已更新");
  fireEvent.click(screen.getByRole("button", { name: "返回" }));
  expect(close).toHaveBeenCalledOnce();
  rerender(<PageHeader title="写入待确认" />);
  expect(screen.getByRole("heading", { level: 1, name: "写入待确认" })).toBeVisible();
  expect(screen.queryByRole("navigation")).toBeNull();
  expect(screen.queryByRole("tablist")).toBeNull();
  expect(screen.queryByRole("button")).toBeNull();
});

it("默认标题使用页头排版，切换为业务标题后保留页签焦点和选中项", () => {
  const title = "跨团队项目协作文档同步记录";
  const tabs = <Tabs label="项目内容" items={[{ value: "summary", label: "概览" }, { value: "history", label: "历史" }]} />;
  const { rerender } = render(<PageHeader title={title} tabs={tabs} />);
  expect(screen.getByRole("heading", { level: 1, name: title })).toHaveClass("font-bold", "tracking-normal");
  expect(screen.getByRole("banner")).toHaveClass("px-2.5", "pt-2");

  const first = screen.getByRole("tab", { name: "概览" });
  act(() => first.focus());
  fireEvent.keyDown(first, { key: "End" });
  const history = screen.getByRole("tab", { name: "历史", selected: true });
  expect(history).toHaveFocus();

  rerender(<PageHeader title={<h2 className="document-title">{title}</h2>} tabs={tabs} />);
  expect(screen.getByRole("heading", { level: 2, name: title })).toHaveClass("document-title", { exact: true });
  expect(screen.getByRole("tab", { name: "历史", selected: true })).toHaveFocus();
});

it("仅有面包屑时仍给焦点留白，移除导航后恢复业务页头的布局和操作焦点", () => {
  const title = <h2>文档</h2>;
  const actions = <button>返回</button>;
  const breadcrumb = <Breadcrumbs items={[{ label: "项目" }, { label: "文档" }]} />;
  const { rerender } = render(<PageHeader title={title} actions={actions} breadcrumb={breadcrumb} />);
  expect(screen.getByRole("banner")).toHaveClass("px-2.5", "pt-2");
  screen.getByRole("button", { name: "返回" }).focus();
  rerender(<PageHeader title={title} actions={actions} rowClassName="page-heading" />);
  expect(screen.getByRole("banner")).not.toHaveClass("px-2.5", "pt-2");
  expect(screen.getByRole("button", { name: "返回" })).toHaveFocus();
});
