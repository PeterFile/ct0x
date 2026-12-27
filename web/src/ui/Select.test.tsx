import { createRef } from "react";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Select } from "./Select";

it("表单保留原生标签、焦点、校验、冒泡和重置行为", () => {
  const ref = createRef<HTMLSelectElement>();
  const change = vi.fn();
  render(<form onChange={event => change(event.target)}>
    <label>合入方式<Select name="mode" ref={ref} required defaultValue="">
      <option value="">请选择</option>
      <option value="branch">新分支</option>
    </Select></label>
  </form>);
  const select = ref.current!;
  expect(screen.getByRole("combobox", { name: "合入方式" })).toBe(select);
  expect(select).toBeInstanceOf(HTMLSelectElement);
  select.focus();
  expect(select).toHaveFocus();
  expect(select.validity.valueMissing).toBe(true);
  fireEvent.change(select, { target: { value: "branch" } });
  expect(change).toHaveBeenCalledExactlyOnceWith(select);
  expect(new FormData(select.form!).getAll("mode")).toEqual(["branch"]);
  expect(select.checkValidity()).toBe(true);
  select.setCustomValidity("目标分支不可用");
  expect(select.validationMessage).toBe("目标分支不可用");
  select.form!.reset();
  expect(select).toHaveValue("");
});

it("受控值由调用方更新，子项变更后同步显示，禁用字段组不提交", () => {
  const change = vi.fn();
  function field(value: string, disabled = false) {
    return <form><fieldset disabled={disabled}>
      <Select aria-label="版本" name="version" value={value} onChange={event => change(event.currentTarget.value)}>
        <option value="auto">自动查找</option>
        <optgroup label="本机">
          <option value="stable">{disabled ? "已安装" : "稳定版"}</option>
          <option value="old" disabled>不兼容</option>
        </optgroup>
      </Select>
    </fieldset></form>;
  }
  const { rerender } = render(field("auto"));
  const select = screen.getByRole("combobox", { name: "版本" }) as HTMLSelectElement;
  expect(within(select).getByRole("option", { name: "不兼容" })).toBeDisabled();
  fireEvent.change(select, { target: { value: "stable" } });
  expect(change).toHaveBeenCalledExactlyOnceWith("stable");
  expect(select).toHaveValue("auto");
  rerender(field("stable", true));
  expect(select).toHaveDisplayValue("已安装");
  expect(select).toBeDisabled();
  expect(new FormData(select.form!).has("version")).toBe(false);
});

it("带说明和图标的选项仍只提供一个原生选项，分组与禁用状态可读取", () => {
  render(<Select aria-label="目标" defaultValue="local" options={[
    { value: "auto", label: "自动" },
    { label: "运行器", options: [
      { value: "local", label: "本机", icon: <svg />, description: "已连接" },
      { value: "remote", label: "远程", disabled: true, description: "离线" },
    ] },
  ]} />);
  const select = screen.getByRole("combobox", { name: "目标" });
  expect(select).toHaveDisplayValue("本机");
  expect(screen.getAllByRole("option")).toHaveLength(3);
  const group = within(select).getByRole("group", { name: "运行器" });
  expect(within(group).getByRole("option", { name: "本机" })).toHaveAccessibleDescription("已连接");
  expect(within(group).getByRole("option", { name: "远程" })).toBeDisabled();
});

it("选项上的 Escape 留给下拉框，收起后再交给外层对话框", () => {
  const parent = vi.fn();
  const child = vi.fn();
  render(<div onKeyDown={parent}>
    <Select aria-label="查看任务" onKeyDown={child}><option value="a">整理</option></Select>
  </div>);
  const select = screen.getByRole("combobox");
  expect(fireEvent.keyDown(screen.getByRole("option"), { key: "Escape" })).toBe(true);
  expect(parent).not.toHaveBeenCalled();
  expect(child).toHaveBeenCalledTimes(1);
  fireEvent.keyDown(select, { key: "Escape" });
  expect(parent).toHaveBeenCalledTimes(1);
});
