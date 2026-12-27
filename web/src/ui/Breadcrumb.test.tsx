import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Breadcrumbs } from "./Breadcrumb";

const items = ["项目", "团队", "评审", "第一轮", "结果"].map(label => ({ label, href: "/test" }));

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
