import { setLocale } from "../../i18n";
import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { UsageTotals } from "../../api/usage";
import { UsageTrend } from "./UsageTrend";

function day(date: string, input = 0): UsageTotals & { date: string } {
  return {
    date, input, calls: input ? 1 : 0, aggregates: 0, output: 0, cache_read: 0, cache_write: 0,
    unknown_cache_writes: 0, actual_costs: 0, estimated_costs: 0, subscription_costs: 0, unknown_costs: 0,
    actual_usd: 0, estimated_usd: 0, subscription_usd: 0,
  };
}

it("单日通过折线图渲染独立方点与完整读数，缺日段不渲染", () => {
  const onChange = vi.fn();
  const { container, rerender } = render(<UsageTrend days={null} onChange={onChange} />);
  expect(container).toBeEmptyDOMElement();
  rerender(<UsageTrend days={[day("2026-12-20", 12650)]} onChange={onChange} />);
  const trend = screen.getByRole("region", { name: "用量趋势" });
  const button = screen.getByRole("button", { name: "2026-12-20，12,650 Token" });
  expect(container.querySelector(".usage-day, .usage-peak")).toBeNull();
  expect(trend).toHaveTextContent("12,650 Token");
  expect(trend).toHaveTextContent("2026-12-20");
  const marker = button.querySelector("rect");
  expect(Number(marker?.getAttribute("width"))).toBeGreaterThan(0);
  expect(marker?.getAttribute("height")).toBe(marker?.getAttribute("width"));
  expect(button.querySelector("line")).toBeNull();
  fireEvent.click(button);
  expect(onChange).toHaveBeenCalledExactlyOnceWith({ from: "2026-12-20", to: "2026-12-20" });
});

it("初始读出第一处峰值，预览已报告的零值不查询，只在激活时传出日期", () => {
  const onChange = vi.fn();
  const days = [day("2026-12-01", 810), day("2026-12-02"), day("2026-12-07", 810)];
  const { container } = render(<UsageTrend days={days} onChange={onChange} />);
  const trend = screen.getByRole("region", { name: "用量趋势" });
  const peak = "峰值区间 2026-12-01";
  expect(screen.getAllByRole("button")).toHaveLength(3);
  expect(trend).toHaveTextContent(peak);
  expect(container.querySelector(".usage-peak")).toBeNull();
  const zero = screen.getByRole("button", { name: "2026-12-02，0 Token" });
  fireEvent.mouseEnter(zero);
  expect(trend).toHaveTextContent("预览区间 2026-12-02");
  fireEvent.mouseLeave(trend);
  expect(trend).toHaveTextContent(peak);
  fireEvent.focus(zero);
  expect(zero).toHaveAttribute("data-highlight", "true");
  fireEvent.blur(zero);
  expect(trend).toHaveTextContent(peak);
  expect(onChange).not.toHaveBeenCalled();
  fireEvent.click(zero);
  expect(onChange).toHaveBeenCalledExactlyOnceWith({ from: "2026-12-02", to: "2026-12-02" });
});

it("三十天按三天一组，缺口不制造零值段，边界取实际出现的日期", () => {
  const days = Array.from({ length: 30 }, (_, i) => day("2026-09-" + String(i + 1).padStart(2, "0"), i));
  const onChange = vi.fn();
  const { rerender } = render(<UsageTrend days={days} onChange={onChange} />);
  expect(screen.getAllByRole("button")).toHaveLength(10);
  expect(screen.getByRole("button", { name: "2026-09-28 至 2026-09-30，84 Token" })).toHaveAttribute("data-highlight", "true");
  rerender(<UsageTrend days={[days[0], days[2], days[29]]} onChange={onChange} />);
  expect(screen.getAllByRole("button")).toHaveLength(2);
  const start = screen.getByRole("button", { name: "2026-09-01 至 2026-09-03，2 Token，仅含 2 天记录" });
  fireEvent.focus(start);
  expect(screen.getByText("仅含 2 天记录")).toBeVisible();
  fireEvent.click(start);
  expect(onChange).toHaveBeenCalledExactlyOnceWith({ from: "2026-09-01", to: "2026-09-03" });
  expect(screen.getByRole("button", { name: "2026-09-30，29 Token" })).toBeVisible();
});

it("跨年只连接相邻日期，缺报两侧的独立方点可以预览和筛选", () => {
  const days = [day("2026-12-29", 12), day("2026-12-31"), day("2027-01-01", 24), day("2027-01-03", 18)];
  const onChange = vi.fn();
  render(<UsageTrend days={days} onChange={onChange} />);
  const points = screen.getAllByRole("button");
  expect(points).toHaveLength(4);
  for (const point of points) {
    const marker = point.querySelector("rect");
    const width = marker?.getAttribute("width");
    expect(Number(width)).toBeGreaterThan(0);
    expect(marker?.getAttribute("height")).toBe(width);
  }
  expect(points[0].querySelector("line")).toBeNull();
  expect(points[1].querySelector("line")).toHaveAttribute("y1", "100%");
  expect(points[1].querySelector("line")).toHaveAttribute("y2", "0%");
  expect(points[2].querySelector("line")).toBeNull();
  expect(points[3].querySelector("line")).toBeNull();
  fireEvent.focus(points[3]);
  expect(screen.getByRole("region", { name: "用量趋势" })).toHaveTextContent("预览区间 2027-01-03");
  expect(onChange).not.toHaveBeenCalled();
  fireEvent.click(points[3]);
  expect(onChange).toHaveBeenCalledExactlyOnceWith({ from: "2027-01-03", to: "2027-01-03" });
});

it("全零时仍显示基线上的方点，区间内部缺日则与两侧断开", () => {
  const days = Array.from({ length: 30 }, (_, i) => day("2026-09-" + String(i + 1).padStart(2, "0")));
  const { container } = render(<UsageTrend days={days.filter(item => item.date !== "2026-09-05")} onChange={vi.fn()} />);
  expect(container.querySelectorAll('rect[y="100%"]')).toHaveLength(10);
  const points = screen.getAllByRole("button");
  expect(points[0].querySelector("line")).toBeNull();
  expect(points[1]).toHaveAccessibleName("2026-09-04 至 2026-09-06，0 Token，仅含 2 天记录");
  expect(points[1].querySelector("line")).toBeNull();
  expect(container.querySelectorAll("line")).toHaveLength(7);
});

it("英文趋势图切换日期时仍提交原始日期", async () => {
  await setLocale("en-US");
  try {
    const onChange = vi.fn();
    render(<UsageTrend days={[day("2026-12-20", 12650)]} onChange={onChange} />);
    expect(screen.getByRole("region", { name: "Usage trend" })).toHaveTextContent("Token trend");
    fireEvent.click(screen.getByRole("button", { name: "2026-12-20, 12,650 Token" }));
    expect(onChange).toHaveBeenCalledExactlyOnceWith({ from: "2026-12-20", to: "2026-12-20" });
  } finally {
    await setLocale("zh-CN");
  }
});
