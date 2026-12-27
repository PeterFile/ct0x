import { fireEvent, render, screen } from "@testing-library/react";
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
