import { setLocale } from "../../i18n";
import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import type { UsageTotals } from "../../api/usage";
import { UsageTrend } from "./UsageTrend";

function day(date: string, input = 0): UsageTotals & { date: string } {
  return {
    date, input, calls: input ? 1 : 0, aggregates: 0, output: 0, cache_read: 0, cache_write: 0,
    unknown_cache_writes: 0, actual_costs: 0, estimated_costs: 0, subscription_costs: 0, unknown_costs: 0,
    actual_usd: 0, estimated_usd: 0, subscription_usd: 0,
  };
}

it("单日柱形图保留完整读数和缩写坐标，无数据不画图", () => {
  const { container, rerender } = render(<UsageTrend days={[]} />);
  expect(container).toBeEmptyDOMElement();
  rerender(<UsageTrend days={[day("2026-12-20", 12650)]} />);
  const trend = screen.getByRole("region", { name: "每日用量" });
  const button = screen.getByRole("button", { name: "2026-12-20，12,650 Token" });
  expect(trend).toHaveTextContent("12.65K Token");
  expect(trend).toHaveTextContent("12.7K");
  expect(button.querySelector(".ui-chart-bar")).toHaveStyle({ height: "100%" });
  fireEvent.focus(button);
  expect(trend).toHaveTextContent("12,650 Token");
});

it("初始预览第一处峰值，鼠标、键盘和轻触都能查看可信零值", () => {
  const days = [day("2026-12-01", 810), day("2026-12-02"), day("2026-12-07", 810)];
  render(<UsageTrend days={days} />);
  const trend = screen.getByRole("region", { name: "每日用量" });
  const peak = "峰值 2026-12-01";
  expect(screen.getAllByRole("button")).toHaveLength(3);
  expect(trend).toHaveTextContent(peak);
  const zero = screen.getByRole("button", { name: "2026-12-02，0 Token" });
  fireEvent.mouseEnter(zero);
  expect(trend).toHaveTextContent("预览 2026-12-02");
  fireEvent.mouseLeave(trend);
  expect(trend).toHaveTextContent(peak);
  fireEvent.focus(zero);
  expect(zero).toHaveAttribute("data-highlight", "true");
  fireEvent.blur(zero);
  expect(trend).toHaveTextContent(peak);
  fireEvent.pointerDown(zero, { pointerType: "touch" });
  expect(trend).toHaveTextContent("0 Token");
  fireEvent.click(zero);
  expect(trend).toHaveTextContent("预览 2026-12-02");
});

it("三十天保留每日柱形，缺报不伪造成零", () => {
  const days = Array.from({ length: 30 }, (_, i) => day("2026-09-" + String(i + 1).padStart(2, "0"), i));
  const { rerender } = render(<UsageTrend days={days} />);
  expect(screen.getAllByRole("button")).toHaveLength(30);
  expect(screen.getByRole("button", { name: "2026-09-30，29 Token" })).toHaveAttribute("data-highlight", "true");
  rerender(<UsageTrend days={[days[0], days[2], days[29]]} />);
  expect(screen.getAllByRole("button")).toHaveLength(3);
  expect(screen.queryByRole("button", { name: /2026-09-02/ })).toBeNull();
  expect(screen.getByText("仅含 3 天记录")).toBeVisible();
  expect(screen.getByRole("button", { name: "2026-09-03，2 Token" })).toBeVisible();
});

it("跨年日期按日预览，全零仍保留已报告日期", () => {
  const days = [day("2026-12-31"), day("2027-01-01")];
  const { container } = render(<UsageTrend days={days} />);
  const points = screen.getAllByRole("button");
  expect(points).toHaveLength(2);
  expect(screen.getByText("这段时间没有用量")).toBeVisible();
  expect(screen.queryByText(/峰值/)).toBeNull();
  expect(points.some(point => point.dataset.highlight === "true")).toBe(false);
  expect(container.querySelectorAll('[data-zero=true]')).toHaveLength(2);
  fireEvent.focus(points[1]);
  expect(screen.getByRole("region", { name: "每日用量" })).toHaveTextContent("预览 2027-01-01");
  expect(screen.queryByText(/仅含/)).toBeNull();
  fireEvent.blur(points[1]);
  expect(screen.getByText("这段时间没有用量")).toBeVisible();
});

it("已知日期都没有用量时保留缺报提示，不将缺报解释为零", () => {
  render(<UsageTrend days={[day("2027-01-01"), { ...day("2027-01-02"), incomplete: true }]} />);
  expect(screen.queryByText(/峰值|这段时间没有用量/)).toBeNull();
  expect(screen.getByText("已报告日期无用量")).toBeVisible();
  expect(screen.getByText("仅含 1 天记录")).toBeVisible();
  fireEvent.focus(screen.getByRole("button", { name: "2027-01-02，暂不可用" }));
  expect(screen.getByText("暂不可用")).toBeVisible();
});

it("英文趋势图使用相同单位和真实日期", async () => {
  await setLocale("en-US");
  try {
    const { rerender } = render(<UsageTrend days={[day("2026-12-20", 999999)]} />);
    expect(screen.getByRole("region", { name: "Daily usage" })).toHaveTextContent("1M Token");
    fireEvent.click(screen.getByRole("button", { name: "2026-12-20, 999,999 Token" }));
    expect(screen.getByText("999,999 Token")).toBeVisible();
    rerender(<UsageTrend days={[day("2027-01-02")]} />);
    expect(screen.getByText("No usage in this period")).toBeVisible();
  } finally {
    await setLocale("zh-CN");
  }
});
