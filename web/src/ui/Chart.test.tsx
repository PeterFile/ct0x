import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { useState } from "react";
import { expect, it } from "vitest";
import { Chart, type ChartForecast } from "./Chart";

const labels = {
  "aria-label": "用量趋势", label: "用量", value: "101 Token", description: "近三天",
  startLabel: "12 月 30 日", endLabel: "1 月 1 日",
};
const data = [{ value: 1 }, { value: 0 }, { value: 100 }];

function Forecast({ points }: Pick<ChartForecast, "points">) {
  const [visible, setVisible] = useState(false);
  return <Chart {...labels} data={data} format={value => value + " Token"}
    forecast={{
      points, visible, label: "预计 1 月 2 日用量", endLabel: "1 月 2 日",
      control: <button type="button" aria-pressed={visible} onClick={() => setVisible(!visible)}>预测</button>,
    }} />;
}

it("预测收起期间开启减弱动画，立即移除旧日期和说明并保留开关焦点", () => {
  const view = (reduce: boolean) => <MotionConfig reducedMotion={reduce ? "always" : "never"}>
    <Forecast points={[{ value: 120, lower: 80, upper: 180 }]} />
  </MotionConfig>;
  const { rerender } = render(view(false));
  const toggle = screen.getByRole("button", { name: "预测" });
  toggle.focus();
  fireEvent.click(toggle);
  expect(screen.getByText("1 月 2 日")).toBeVisible();
  fireEvent.click(toggle);
  rerender(view(true));
  expect(screen.queryByText("1 月 2 日")).toBeNull();
  expect(screen.queryByText("预计 1 月 2 日用量")).toBeNull();
  expect(screen.getByText("1 月 1 日")).toBeVisible();
  expect(toggle).toHaveFocus();
  fireEvent.click(toggle);
  expect(screen.getByText("预计 1 月 2 日用量")).toBeVisible();
});

it("单个孤立数据点也渲染方形标记且不含渐变填充", () => {
  const { container } = render(<Chart {...labels} data={[{ value: 42 }]} format={value => value + " Token"} />);
  expect(container.querySelectorAll(".ui-chart-marker")).toHaveLength(1);
  expect(container.querySelector("linearGradient")).toBeNull();
});

it("没有记录不画图，有历史记录但没有预测时只显示历史日期和极值", () => {
  const { container, rerender } = render(<Chart {...labels} data={[]} />);
  expect(container).toBeEmptyDOMElement();
  rerender(<Forecast points={[]} />);
  expect(screen.getByText("12 月 30 日")).toBeVisible();
  expect(screen.getByText("1 月 1 日")).toBeVisible();
  expect(screen.getByText("0 Token")).toBeVisible();
  expect(screen.getByText("100 Token")).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();
  expect(screen.queryByText("1 月 2 日")).toBeNull();
});

it("开关控制预测日期和说明，置信区间不改变历史最大值与最小值", async () => {
  render(<Forecast points={[{ value: 120, lower: 80, upper: 180 }]} />);
  const toggle = screen.getByRole("button", { name: "预测" });
  expect(screen.queryByText("预计 1 月 2 日用量")).toBeNull();
  fireEvent.click(toggle);
  expect(screen.getByText("预计 1 月 2 日用量")).toBeVisible();
  expect(screen.getByText("1 月 2 日")).toBeVisible();
  expect(screen.getByText("100 Token")).toBeVisible();
  expect(screen.getByText("0 Token")).toBeVisible();
  fireEvent.click(toggle);
  await waitFor(() => expect(screen.queryByText("1 月 2 日")).toBeNull());
  expect(screen.queryByText("预计 1 月 2 日用量")).toBeNull();
  expect(screen.getByText("1 月 1 日")).toBeVisible();
});

it("预测曲线画完后再显示极值，减少动画时两者均不等待", () => {
  const styles = readFileSync(resolve(import.meta.dirname, "chart.css"), "utf8");
  const view = (reduce: boolean) => <MotionConfig reducedMotion={reduce ? "always" : "never"}>
    <style>{styles}</style>
    <Forecast points={[{ value: 120, lower: 80, upper: 180 }]} />
  </MotionConfig>;
  const { container, rerender } = render(view(false));
  const times = (selector: string) => {
    const animation = getComputedStyle(container.querySelector(selector)!).animation;
    return Array.from(animation.matchAll(/([\d.]+)(ms|s)\b/g), ([, amount, unit]) => Number(amount) * (unit === "s" ? 1000 : 1));
  };
  fireEvent.click(screen.getByRole("button", { name: "预测" }));
  const [draw] = times(".ui-chart-drawing");
  const [fade, delay] = times(".ui-chart-extrema");
  expect(draw).toBeGreaterThan(0);
  expect(fade).toBeGreaterThan(0);
  expect(delay).toBeGreaterThanOrEqual(draw);
  rerender(view(true));
  expect(times(".ui-chart-drawing")).toEqual([]);
  expect(times(".ui-chart-extrema")).toEqual([]);
});
