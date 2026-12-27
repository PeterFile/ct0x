import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Check, Field, Form, optional, Search, Select, Submit, value } from "./FormControls";

it("Form 阻止默认提交并尊重 readOnly，value 与 optional 修剪空白", () => {
  const submit = vi.fn();
  const { rerender } = render(
    <Form onSubmit={data => submit([value(data, "title"), optional(data, "note"), data.get("agree")])}>
      <Field label="标题" name="title" initial="  草案  " required />
      <Field label="说明" name="note" initial="   " multiline />
      <Check label="确认" name="agree" initial />
      <Submit label="保存" busy={false} primary />
    </Form>,
  );
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  expect(submit).toHaveBeenCalledExactlyOnceWith(["草案", undefined, "on"]);

  submit.mockClear();
  rerender(
    <Form readOnly onSubmit={submit}>
      <Field label="标题" name="title" initial="草案" />
      <Submit label="保存" busy={false} />
    </Form>,
  );
  expect(screen.getByRole("textbox", { name: "标题" })).toBeDisabled();
  fireEvent.submit(screen.getByRole("button", { name: "保存" }).closest("form")!);
  expect(submit).not.toHaveBeenCalled();
});

it("Search 按 Escape 清除非空查询并阻止冒泡，输入法组合期间不触发", () => {
  const parentKeyDown = vi.fn();
  const onSearch = vi.fn();
  render(
    <div onKeyDown={parentKeyDown}>
      <Search scope="项目技能" label="技能关键词" action="搜索技能" keyword="" onSearch={onSearch} />
    </div>,
  );
  const input = screen.getByRole("searchbox", { name: "技能关键词" });
  fireEvent.change(input, { target: { value: "导出" } });

  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, { key: "Escape", isComposing: true });
  fireEvent.keyDown(input, { key: "Escape", keyCode: 229 });
  expect(input).toHaveValue("导出");
  expect(onSearch).not.toHaveBeenCalled();
  fireEvent.compositionEnd(input);

  parentKeyDown.mockClear();
  fireEvent.keyDown(input, { key: "Escape" });
  expect(onSearch).toHaveBeenCalledExactlyOnceWith("");
  expect(input).toHaveValue("");
  expect(input).toHaveFocus();
  expect(parentKeyDown).not.toHaveBeenCalled();
});

it("Select 仅渲染原生下拉框并支持占位项与受控变更", () => {
  const onChange = vi.fn();
  render(
    <Select
      label="任务类型"
      name="kind"
      placeholder="请选择类型"
      selected=""
      options={[["general", "通用"], ["coding", "编码"]]}
      onChange={onChange}
    />,
  );
  const select = screen.getByRole("combobox", { name: "任务类型" });
  expect(select.tagName).toBe("SELECT");
  expect(within(select).getAllByRole("option").map(item => item.textContent)).toEqual(["请选择类型", "通用", "编码"]);
  fireEvent.change(select, { target: { value: "coding" } });
  expect(onChange).toHaveBeenCalledExactlyOnceWith("coding");
});

it("Select 拦截必填占位项，只提交所选值，重置后恢复初始值", () => {
  const submit = vi.fn();
  render(<Form onSubmit={data => submit([...data.entries()])}>
    <Select label="来源" name="source" placeholder="请选择来源" options={[["message", "消息"]]} required />
    <Select label="终端程序" name="provider" initial="local" options={[["remote", "远程"], ["local", "本机"]]} />
    <Submit label="保存" busy={false} />
  </Form>);
  const source = screen.getByRole("combobox", { name: "来源" });
  const provider = screen.getByRole("combobox", { name: "终端程序" });
  const save = screen.getByRole("button", { name: "保存" });
  expect(source).toBeInvalid();
  fireEvent.click(save);
  expect(submit).not.toHaveBeenCalled();
  fireEvent.change(source, { target: { value: "message" } });
  fireEvent.change(provider, { target: { value: "remote" } });
  fireEvent.click(save);
  expect(submit).toHaveBeenCalledExactlyOnceWith([["source", "message"], ["provider", "remote"]]);
  save.closest("form")!.reset();
  expect(source).toHaveDisplayValue("请选择来源");
  expect(provider).toHaveValue("local");
});

it("Submit 禁用时保留操作名称，恢复后按原生表单值提交", () => {
  const submit = vi.fn();
  const form = (busy: boolean) => <Form onSubmit={data => submit(data.get("name"))}>
    <Field name="name" label="项目名" initial="计划" />
    <Submit label="确认停用" tone="danger-solid" busy={busy} />
  </Form>;
  const { rerender } = render(form(true));
  const button = screen.getByRole("button", { name: "确认停用" });
  expect(button).toBeDisabled();
  fireEvent.click(button);
  expect(submit).not.toHaveBeenCalled();
  rerender(form(false));
  fireEvent.click(button);
  expect(submit).toHaveBeenCalledExactlyOnceWith("计划");
});
