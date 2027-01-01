import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { StatCard } from "./StatCard";

it("小图可用键盘查看本期和上期，退出后恢复当前值", () => {
  render(<StatCard label="请求量" value={1200} data={[0, 70, 1200]} previous={[2, 56, 955]}
    labels={["周一", "周二", "周三"]} comparison="与上周相比" delta={25.7} />);
  const reader = screen.getByRole("slider", { name: "请求量，逐点查看" });
  const read = (key: string, value: string) => {
    fireEvent.keyDown(reader, { key });
    expect(reader).toHaveAttribute("aria-valuetext", value);
  };
  expect(screen.getByRole("img")).toHaveAccessibleName("请求量趋势，0 至 1,200，上期 2 至 955。");
  expect(screen.getByText("上升")).toBeInTheDocument();
  read("Home", "周一，0，上期 2");
  read("ArrowLeft", "周一，0，上期 2");
  read("ArrowRight", "周二，70，上期 56");
  read("End", "周三，1,200，上期 955");
  read("ArrowLeft", "周二，70，上期 56");
  read("Escape", "周三，1,200，上期 955");
});

it("键盘和指针预览长日期区间时保留完整点名和上期读数", () => {
  const labels = ["2026-12-23 至 2026-12-30", "2026-12-23 至 2026-12-31"];
  render(<StatCard label="请求量" value={49917} data={[20954, 28963]} previous={[18320775, 81320801]} labels={labels} />);
  const reader = screen.getByRole("slider", { name: "请求量，逐点查看" });
  const check = (name: string, current: string, previous: string) => {
    expect(screen.getByText(name)).toBeInTheDocument();
    expect(screen.getByText(previous)).toBeInTheDocument();
    expect(reader).toHaveAttribute("aria-valuetext", `${name}，${current}，上期 ${previous}`);
  };
  fireEvent.keyDown(reader, { key: "Home" });
  check(labels[0], "20,954", "18,320,775");
  fireEvent.keyDown(reader, { key: "End" });
  check(labels[1], "28,963", "81,320,801");
  fireEvent.pointerDown(reader, { clientX: 0 });
  check(labels[0], "20,954", "18,320,775");
  fireEvent.pointerMove(reader, { clientX: 300 });
  check(labels[1], "28,963", "81,320,801");
});

it("指针预览只读取真实数据，缩短序列与移除对比后不再读出旧值", () => {
  const { rerender } = render(<StatCard label="费用" value={9} data={[2, 9]} previous={[0, 3, 6]} />);
  const reader = screen.getByRole("slider");
  fireEvent.pointerDown(reader, { clientX: 0 });
  expect(reader).toHaveAttribute("aria-valuetext", "第 1 个点，2，上期 0");
  fireEvent.pointerMove(reader, { clientX: 300 });
  expect(reader).toHaveAttribute("aria-valuetext", "第 3 个点，上期 6");
  fireEvent.pointerLeave(reader);
  expect(reader).toHaveAttribute("aria-valuetext", "第 2 个点，9，上期 3");
  fireEvent.keyDown(reader, { key: "End" });
  rerender(<StatCard label="费用" value={4} data={[4]} />);
  expect(reader).toHaveAttribute("aria-valuemax", "0");
  expect(reader).toHaveAttribute("aria-valuenow", "0");
  expect(reader).toHaveAttribute("aria-valuetext", "第 1 个点，4");
  rerender(<StatCard label="费用" value={4} />);
  expect(screen.queryByRole("slider")).toBeNull();
});

it("精确读数保留未提供和小额上界，不显示虚构涨跌或小图", () => {
  render(<dl>
    <StatCard as="definition" label="实际费用" value="< $0.00000001" />
    <StatCard as="definition" label="估算费用" value="未提供" />
  </dl>);
  expect(screen.getAllByRole("term").map(node => node.textContent)).toEqual(["实际费用", "估算费用"]);
  expect(screen.getAllByRole("definition").map(node => node.textContent)).toEqual(["< $0.00000001", "未提供"]);
  expect(screen.queryByRole("slider")).toBeNull();
  expect(screen.queryByText(/上升|下降|持平/)).toBeNull();
});

it("静态摘要允许在缩写读数上聚焦以读取完整数值", () => {
  render(<dl><StatCard as="definition" label="总 Token" value={<span tabIndex={0} aria-description="1,250 Token">1.25K</span>} /></dl>);
  const value = screen.getByText("1.25K");
  value.focus();
  expect(value).toHaveFocus();
  expect(value).toHaveAccessibleDescription("1,250 Token");
});
