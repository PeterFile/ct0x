import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { CursorPagination, Pagination } from "./Pagination";

const button = (name: string) => screen.getByRole("button", { name });

it("页码按首尾、当前页和相邻页排布，省略号和键盘跳页后聚焦当前页", async () => {
  render(<Pagination total={312} defaultPage={6} pageSizes={[]} />);
  expect(screen.queryByRole("combobox")).toBeNull();
  expect(button("第 6 页")).toHaveAttribute("aria-current", "page");
  fireEvent.click(button("跳至第 9 页"));
  const ninth = button("第 9 页");
  expect(ninth).toHaveAttribute("aria-current", "page");
  fireEvent.keyDown(ninth, { key: "End", isComposing: true });
  expect(ninth).toHaveAttribute("aria-current", "page");
  fireEvent.keyDown(ninth, { key: "End" });
  await waitFor(() => expect(button("第 32 页")).toHaveFocus());
  expect(button("下一页")).toHaveAttribute("aria-disabled", "true");
  fireEvent.keyDown(button("第 32 页"), { key: "PageUp" });
  await waitFor(() => expect(button("第 27 页")).toHaveFocus());
  fireEvent.keyDown(button("第 27 页"), { key: "Home" });
  await waitFor(() => expect(button("第 1 页")).toHaveFocus());
  expect(button("上一页")).toHaveAttribute("aria-disabled", "true");
});

it("行数菜单支持键盘、取消和数字定位，调整后原第一条仍在页内", () => {
  const resize = vi.fn();
  const go = vi.fn();
  render(<Pagination total={106} defaultPage={4} pageSizes={[5, 10, 20]} onPageSizeChange={resize} onPageChange={go} />);
  const size = screen.getByRole("combobox", { name: "每页行数 5" });
  fireEvent.click(size);
  expect(size).toHaveFocus();
  fireEvent.keyDown(size, { key: "End" });
  fireEvent.keyDown(size, { key: "Escape" });
  expect(size).toHaveAttribute("aria-expanded", "false");
  expect(resize).not.toHaveBeenCalled();
  fireEvent.keyDown(size, { key: "ArrowDown" });
  fireEvent.keyDown(size, { key: "1" });
  fireEvent.keyDown(size, { key: "Enter" });
  expect(resize).toHaveBeenCalledWith(10);
  expect(go).toHaveBeenCalledWith(2);
  expect(button("第 2 页")).toHaveAttribute("aria-current", "page");
  expect(screen.getByText("11–20，共 106 条")).toBeInTheDocument();
});

it("紧凑分页只请求受控页，空列表和禁用状态不能翻页", () => {
  const go = vi.fn();
  const compact = (page: number, total: number, disabled = false) =>
    <Pagination variant="compact" page={page} total={total} onPageChange={go} disabled={disabled} />;
  const view = render(compact(1, 23));
  fireEvent.click(button("下一页"));
  expect(go).toHaveBeenCalledWith(2);
  expect(button("上一页")).toHaveAttribute("aria-disabled", "true");
  view.rerender(compact(2, 23, true));
  fireEvent.click(button("上一页"));
  fireEvent.keyDown(button("下一页"), { key: "ArrowRight" });
  view.rerender(compact(1, 0));
  fireEvent.click(button("下一页"));
  expect(go).toHaveBeenCalledTimes(1);
});

it("游标分页只列出可用操作，保留业务名称和独立禁用状态", () => {
  const first = vi.fn();
  const next = vi.fn();
  const controls = (disabled: boolean) => <CursorPagination disabled={disabled}
    first={{ onClick: first, label: "回到版本首页" }} next={{ onClick: next, disabled: true, label: "下一页版本" }} />;
  const view = render(controls(false));
  expect(screen.getAllByRole("button")).toHaveLength(2);
  fireEvent.click(button("回到版本首页"));
  fireEvent.click(button("下一页版本"));
  expect(first).toHaveBeenCalledOnce();
  expect(next).not.toHaveBeenCalled();
  view.rerender(controls(true));
  expect(button("回到版本首页")).toBeDisabled();
  view.rerender(<CursorPagination />);
  expect(screen.queryByRole("navigation")).toBeNull();
});
