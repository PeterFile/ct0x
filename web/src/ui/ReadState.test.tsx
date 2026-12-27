import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Data } from "./ReadState";

it("首次读取时显示状态文案或骨架占位，骨架仍保留可访问的读取状态", () => {
  const { container, rerender } = render(<Data data={undefined} label="列表">内容</Data>);
  expect(screen.getByRole("status")).toHaveTextContent("正在读取列表…");
  expect(container.querySelector(".read-skeleton")).toBeNull();

  rerender(<Data data={undefined} label="列表" skeleton="rows">内容</Data>);
  expect(screen.getByRole("status")).toHaveTextContent("正在读取列表…");
  expect(container.querySelector('.read-skeleton[data-kind="rows"]')).not.toBeNull();
  expect(container.querySelectorAll(".read-skeleton-bar")).toHaveLength(3);

  rerender(<Data data={undefined} label="详情" skeleton="detail">内容</Data>);
  expect(screen.getByRole("status")).toHaveTextContent("正在读取详情…");
  expect(container.querySelector('.read-skeleton[data-kind="detail"]')).not.toBeNull();
});

it("空状态仅在读取完成且无错误时显示，加载中或出错时不显示空态", () => {
  const { rerender } = render(<Data data={undefined} label="记录" empty="暂无记录" loading>已加载</Data>);
  expect(screen.queryByText("暂无记录")).toBeNull();
  expect(screen.getByRole("status")).toHaveTextContent("正在读取记录…");

  rerender(<Data data={[]} label="记录" empty="暂无记录" loading>已加载</Data>);
  expect(screen.queryByText("暂无记录")).toBeNull();

  rerender(<Data data={[]} label="记录" empty="暂无记录" error="服务超时">已加载</Data>);
  expect(screen.queryByText("暂无记录")).toBeNull();
  expect(screen.getByRole("alert")).toHaveTextContent("记录更新失败，显示上次结果：服务超时");

  rerender(<Data data={[]} label="记录" empty="暂无记录" loading={false}>已加载</Data>);
  expect(screen.getByText("暂无记录")).toBeVisible();

  rerender(<Data data={{ items: [] }} label="记录" empty="本页无数据" loading={false}>已加载</Data>);
  expect(screen.getByText("本页无数据")).toBeVisible();
});

it("刷新和失败时保留旧数据，提供可禁用的重试按钮", () => {
  const retry = vi.fn();
  const { rerender } = render(<Data data={undefined} error="连接失败" label="任务" retry={retry}>旧内容</Data>);
  expect(screen.getByRole("alert")).toHaveTextContent("任务读取失败：连接失败");
  fireEvent.click(screen.getByRole("button", { name: "重新读取任务" }));
  expect(retry).toHaveBeenCalledTimes(1);

  rerender(<Data data={["条目"]} error="连接失败" label="任务" retry={retry} loading>旧内容</Data>);
  expect(screen.getByText("旧内容")).toBeVisible();
  expect(screen.getByRole("alert")).toHaveTextContent("任务更新失败，显示上次结果：连接失败");
  expect(screen.getByRole("button", { name: "正在读取…" })).toBeDisabled();
});

it("空态保留调用方操作，错误为重试按钮提供可访问描述", () => {
  const clear = vi.fn();
  const { rerender } = render(<Data data={{ items: [] }} empty={<button onClick={clear}>清空筛选</button>} />);
  fireEvent.click(screen.getByRole("button", { name: "清空筛选" }));
  expect(clear).toHaveBeenCalledOnce();
  rerender(<Data data={undefined} label="列表" error="读取超时" retry={vi.fn()} />);
  expect(screen.getByRole("button", { name: "重新读取列表" })).toHaveAccessibleDescription("列表读取失败：读取超时");
});

it("长任务名的重试按钮保留完整名称、错误描述和点击操作", () => {
  const label = "「核查附录 月报金额及费用分摊依据」任务详情";
  const retry = vi.fn();
  render(<Data data={undefined} label={label} error="服务返回了无法读取的结果。" retry={retry} />);
  const button = screen.getByRole("button", { name: "重新读取" + label });
  expect(button).toHaveTextContent("重新读取" + label);
  expect(button).toHaveAccessibleDescription(label + "读取失败：服务返回了无法读取的结果。");
  fireEvent.click(button);
  expect(retry).toHaveBeenCalledOnce();
});
