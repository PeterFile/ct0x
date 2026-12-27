import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Check, Field, Form, optional, Search, SelectField, Submit, value } from "./FormControls";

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

it("Search 保留未提交草稿，显式提交才修剪关键词，删除草稿后仍可清除已生效搜索", () => {
  const search = vi.fn();
  const view = (keyword: string) =>
    <Search scope="技能库" label="关键词" action="搜索技能" keyword={keyword} onSearch={search} showScope={false} />;
  const { rerender } = render(view("本地"));
  const input = screen.getByRole("searchbox", { name: "关键词" });
  fireEvent.change(input, { target: { value: "  评审  " } });
  fireEvent.compositionStart(input);
  fireEvent.submit(screen.getByRole("search"));
  expect(search).not.toHaveBeenCalled();
  expect(input).toHaveValue("  评审  ");
  fireEvent.compositionEnd(input);
  fireEvent.click(screen.getByRole("button", { name: "搜索技能" }));
  expect(search).toHaveBeenCalledExactlyOnceWith("评审");
  expect(input).toHaveValue("评审");
  expect(input).toHaveFocus();
  rerender(view("评审"));
  fireEvent.change(input, { target: { value: "" } });
  fireEvent.click(screen.getByRole("button", { name: "清除技能库搜索" }));
  expect(search.mock.calls).toEqual([["评审"], [""]]);
  expect(input).toHaveFocus();
  rerender(view("测试"));
  expect(input).toHaveValue("测试");
});

it("Field 由原生校验阻止缺失项，保留字段修改并省略禁用值", () => {
  const save = vi.fn();
  const view = (initial?: string) => <Form onSubmit={data => save([...data])}>
    <Field label="任务名" name="name" required initial={initial} />
    <Field label="说明" name="description" multiline initial={" 一\n二 "} />
    <Field label="只读" name="ignored" disabled initial="禁用值" />
    <Submit label="保存" busy={false} />
  </Form>;
  const { rerender } = render(view());
  const submit = screen.getByRole("button", { name: "保存" });
  fireEvent.click(submit);
  expect(save).not.toHaveBeenCalled();
  fireEvent.change(screen.getByLabelText("任务名"), { target: { value: "草稿" } });
  rerender(view("新默认值"));
  fireEvent.click(submit);
  expect(save).toHaveBeenCalledExactlyOnceWith([["name", "草稿"], ["description", " 一\n二 "]]);
});

it("SelectField 仅渲染原生下拉框并支持占位项与受控变更", () => {
  const onChange = vi.fn();
  const field = (selected: string) => (
    <SelectField
      label="任务类型"
      name="kind"
      placeholder="请选择类型"
      initial="general"
      selected={selected}
      options={[["general", "通用"], ["coding", "编码"]]}
      onChange={onChange}
    />
  );
  const { rerender } = render(field(""));
  const select = screen.getByRole("combobox", { name: "任务类型" });
  expect(select.tagName).toBe("SELECT");
  expect(within(select).getAllByRole("option").map(item => item.textContent)).toEqual(["请选择类型", "通用", "编码"]);
  fireEvent.change(select, { target: { value: "coding" } });
  expect(onChange).toHaveBeenCalledExactlyOnceWith("coding");
  expect(select).toHaveDisplayValue("请选择类型");
  rerender(field("coding"));
  expect(select).toHaveDisplayValue("编码");
});

it("SelectField 拦截必填占位项，只提交所选值，重置后恢复初始值", () => {
  const submit = vi.fn();
  render(<Form onSubmit={data => submit([...data.entries()])}>
    <SelectField label="来源" name="source" placeholder="请选择来源" options={[["message", "消息"]]} required />
    <SelectField label="终端程序" name="provider" initial="local" options={[["remote", "远程"], ["local", "本机"]]} />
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
