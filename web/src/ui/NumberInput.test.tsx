import { act, fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { NumberInput } from "./NumberInput";

it("原生表单读取编辑中的数值，重置清掉无效草稿，禁用时不提交", () => {
  const view = (disabled = false) => <form aria-label="设置">
    <NumberInput name="size" label="数量" required min={1} max={94} defaultValue={80} disabled={disabled} />
  </form>;
  const { rerender } = render(view());
  const field = screen.getByRole("spinbutton", { name: "数量" });
  const form = screen.getByRole<HTMLFormElement>("form");
  fireEvent.change(field, { target: { value: "90" } });
  expect(new FormData(form).getAll("size")).toEqual(["90"]);
  fireEvent.keyDown(field, { key: "Enter" });
  expect(new FormData(form).get("size")).toBe("90");
  fireEvent.change(field, { target: { value: "" } });
  fireEvent.blur(field);
  expect(field).toBeInvalid();
  expect(new FormData(form).get("size")).toBe("");
  act(() => form.reset());
  expect(field).toBeValid();
  expect(field).toHaveValue(80);
  expect(new FormData(form).get("size")).toBe("80");
  rerender(view(true));
  expect(field).toBeDisabled();
  expect(screen.getByRole("button", { name: "增加数量" })).toBeDisabled();
  expect(new FormData(form).has("size")).toBe(false);
});

it("键盘按步长增减，输入法确认时保持草稿，Escape 取消编辑", () => {
  const change = vi.fn();
  render(<NumberInput label="金额" min={0} max={1} step={0.000001} defaultValue={0.01} onValueChange={change} />);
  const field = screen.getByRole("spinbutton");
  fireEvent.keyDown(field, { key: "ArrowUp" });
  expect(change).toHaveBeenLastCalledWith(0.010001);
  fireEvent.keyDown(field, { key: "ArrowDown", shiftKey: true });
  expect(change).toHaveBeenLastCalledWith(0.009991);
  fireEvent.keyDown(field, { key: "PageUp" });
  expect(change).toHaveBeenLastCalledWith(0.010001);
  fireEvent.compositionStart(field);
  fireEvent.change(field, { target: { value: "0.5" } });
  fireEvent.keyDown(field, { key: "Enter" });
  fireEvent.click(screen.getByRole("button", { name: "增加金额" }));
  expect(field).toHaveValue("0.5");
  fireEvent.compositionEnd(field);
  expect(change).toHaveBeenCalledTimes(3);
  fireEvent.keyDown(field, { key: "Escape" });
  expect(field).toHaveAttribute("aria-valuenow", "0.010001");
  fireEvent.keyDown(field, { key: "End" });
  expect(screen.getByRole("button", { name: "增加金额" })).toBeDisabled();
  fireEvent.keyDown(field, { key: "Home" });
  expect(screen.getByRole("button", { name: "减少金额" })).toBeDisabled();
});

it("独立数字框按地区解析分组和小数，受控值由调用方确认", () => {
  const change = vi.fn();
  render(<NumberInput aria-label="价格" locale="de-DE" value={1250} step={0.01} onValueChange={change} variant="end" />);
  const field = screen.getByRole("spinbutton");
  expect(field).toHaveValue("1.250");
  fireEvent.change(field, { target: { value: "1.250,50" } });
  fireEvent.blur(field);
  expect(change).toHaveBeenCalledWith(1250.5);
  expect(field).toHaveValue("1.250");
});

it("独立数字框清空或输入无法解析的草稿后，从上次确认的数值继续步进", () => {
  const change = vi.fn();
  render(<NumberInput label="席位" min={1} defaultValue={54} onValueChange={change} />);
  const field = screen.getByRole("spinbutton");
  fireEvent.change(field, { target: { value: "" } });
  expect(field).toHaveAttribute("aria-valuenow", "54");
  fireEvent.keyDown(field, { key: "ArrowUp" });
  expect(field).toHaveValue("55");
  fireEvent.change(field, { target: { value: "无效" } });
  fireEvent.keyDown(field, { key: "ArrowDown" });
  expect(field).toHaveValue("54");
  fireEvent.change(field, { target: { value: "" } });
  fireEvent.click(screen.getByRole("button", { name: "增加席位" }));
  expect(field).toHaveValue("55");
  expect(change.mock.calls).toEqual([[55], [54], [55]]);
});

it("独立数字框先确认并校正草稿，再从边界或舍入后的数值步进", () => {
  const change = vi.fn();
  render(<NumberInput label="提醒" unit="%" min={0} max={100} step={5} defaultValue={60} onValueChange={change} />);
  const field = screen.getByRole("spinbutton");
  fireEvent.change(field, { target: { value: "120" } });
  expect(field).toHaveAttribute("aria-valuetext", "60 %");
  fireEvent.keyDown(field, { key: "ArrowDown" });
  expect(field).toHaveValue("95");
  fireEvent.change(field, { target: { value: "-30" } });
  fireEvent.click(screen.getByRole("button", { name: "增加提醒" }));
  expect(field).toHaveValue("5");
  fireEvent.change(field, { target: { value: "13.6" } });
  fireEvent.keyDown(field, { key: "PageUp" });
  expect(field).toHaveValue("64");
  expect(change.mock.calls).toEqual([[100], [95], [0], [5], [14], [64]]);
});

it("原生表单从编辑值直接步进，空值仍按零起算", () => {
  const change = vi.fn();
  render(<NumberInput label="告警" name="alert" min={0} max={100} step={5} defaultValue={60} onValueChange={change} />);
  const field = screen.getByRole("spinbutton");
  fireEvent.change(field, { target: { value: "" } });
  fireEvent.keyDown(field, { key: "ArrowUp" });
  expect(field).toHaveValue(5);
  fireEvent.change(field, { target: { value: "120" } });
  fireEvent.keyDown(field, { key: "ArrowDown" });
  expect(field).toHaveValue(100);
  expect(change.mock.calls).toEqual([[5], [100]]);
});

it("长按连续步进，释放后停止，外层 fieldset 禁用时也会停止", () => {
  vi.useFakeTimers();
  try {
    const view = (disabled = false) => <fieldset disabled={disabled}>
      <NumberInput label="数量" name="units" defaultValue={1} min={1} />
    </fieldset>;
    const { rerender } = render(view());
    const field = screen.getByRole("spinbutton");
    const button = screen.getByRole("button", { name: "增加数量" });
    fireEvent.mouseDown(button, { button: 0 });
    act(() => vi.advanceTimersByTime(600));
    expect(field).toHaveValue(4);
    fireEvent.pointerUp(button);
    act(() => vi.advanceTimersByTime(600));
    expect(field).toHaveValue(4);
    fireEvent.mouseDown(button, { button: 0 });
    rerender(view(true));
    act(() => vi.advanceTimersByTime(600));
    expect(field).toBeDisabled();
    expect(field).toHaveValue(5);
  } finally {
    vi.useRealTimers();
  }
});
