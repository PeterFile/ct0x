import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { setLocale } from "../i18n";
import { DateRangePicker } from "./DateRangePicker";
import { NumberInput } from "./NumberInput";
import { CursorPagination } from "./Pagination";
import { Data } from "./ReadState";

afterEach(async () => { await setLocale("zh-CN"); });

it("英文日期区间保留选中日期与原始表单值", async () => {
  await setLocale("en-US");
  const change = vi.fn();
  render(<DateRangePicker mode="range" label="Dates" value={{ from: "2026-11-23", to: "2026-11-30" }} onChange={change} />);
  const dates = screen.getByRole("button", { name: "Dates" });
  expect(dates).toHaveAccessibleDescription("Nov 23 – Nov 30");
  fireEvent.click(dates);
  expect(screen.getByRole("button", { name: "Next month" })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "2026-11-24" }));
  fireEvent.click(screen.getByRole("button", { name: "2026-11-26" }));
  expect(change).toHaveBeenCalledWith({ from: "2026-11-24", to: "2026-11-26" });
});

it("切换语言时保留无效草稿、用户文字和错误详情，只更新控件与校验提示", async () => {
  const form = () => <>
    <NumberInput name="size" min={1} label="数量" defaultValue={5} />
    <CursorPagination next={{ onClick: vi.fn() }} />
    <Data label="文档" error="文档 {1} 不存在" data={undefined} retry={vi.fn()} />
  </>;
  const view = render(form());
  const field = screen.getByRole("spinbutton", { name: "数量" });
  fireEvent.change(field, { target: { value: "0" } });
  fireEvent.blur(field);
  expect(screen.getByText("请输入不小于 1 的数值。")).toBeVisible();
  await setLocale("en-US");
  view.rerender(form());
  expect(field).toHaveValue(0);
  expect(screen.getByText("Enter a number greater than or equal to 1.")).toBeVisible();
  expect(screen.getByRole("button", { name: "Increase 数量" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "Next page" })).toBeEnabled();
  expect(screen.getByRole("alert")).toHaveTextContent("Could not load 文档: 文档 {1} 不存在");
  expect(screen.getByRole("button", { name: "Reload 文档" })).toBeEnabled();
});
