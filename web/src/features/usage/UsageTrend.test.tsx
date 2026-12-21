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

it("单日保留可点击的完整日期和读数，缺日段不画坐标或零值", () => {
  const onChange = vi.fn();
  const { container, rerender } = render(<UsageTrend days={null} onChange={onChange} />);
  expect(container).toBeEmptyDOMElement();
  rerender(<UsageTrend days={[day("2026-12-20", 12650)]} onChange={onChange} />);
  const button = screen.getByRole("button", { name: "2026-12-20，12,650 Token" });
  expect(container.querySelector(".usage-chart, .usage-axis, .usage-peak")).toBeNull();
  expect(button).toHaveTextContent("12,650 Token");
  fireEvent.click(button);
  expect(onChange).toHaveBeenCalledExactlyOnceWith({ from: "2026-12-20", to: "2026-12-20" });
});

it("初始读出第一处峰值，预览已报告的零值不查询，只在激活时传出日期", () => {
  const onChange = vi.fn();
  const days = [day("2026-12-01", 810), day("2026-12-02"), day("2026-12-07", 810)];
  const { container } = render(<UsageTrend days={days} onChange={onChange} />);
  const trend = screen.getByRole("region", { name: "用量趋势" });
  const peak = "峰值区间 · 2026-12-01";
  expect(screen.getAllByRole("button")).toHaveLength(3);
  expect(trend).toHaveTextContent(peak);
  const zero = screen.getByRole("button", { name: "2026-12-02，0 Token" });
  fireEvent.mouseEnter(zero);
  expect(trend).toHaveTextContent("预览区间 · 2026-12-02");
  expect(container.querySelector(".usage-peak")).toHaveTextContent("810");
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
