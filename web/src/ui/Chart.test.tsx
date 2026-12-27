import { fireEvent, render, screen, waitFor } from "@testing-library/react";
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
