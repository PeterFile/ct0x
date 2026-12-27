import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { expect, it, vi } from "vitest";
import { DataTable, type DataTableColumn, type DataTableSort } from "./DataTable";

const rows = [
  { id: "a", name: "甲", total: 3 },
  { id: "b", name: "乙", total: 0 },
  { id: "c", name: "丙", total: 2 },
  { id: "d", name: "丁", total: 1 },
];

type Row = typeof rows[number];

const columns: DataTableColumn<Row>[] = [
  { key: "name", header: "成员", rowHeader: true, cell: row => <strong>{row.name}</strong> },
  { key: "total", header: "总数", align: "right", cell: row => row.total, compare: (a, b) => a.total - b.total },
];
const rowKey = (row: Row) => row.id;
const checkbox = (name: string) => screen.getByRole("checkbox", { name });
const button = (name: string) => screen.getByRole("button", { name });
const names = () => screen.getAllByRole("rowheader").map(cell => cell.textContent);

function Members({ submit }: { submit: (ids: string[]) => void }) {
  const [selected, setSelected] = useState(new Set<string>());
  const [query, setQuery] = useState("");
  const [order, setOrder] = useState<DataTableSort>();
  const [page, setPage] = useState(1);
  return <DataTable aria-label="用量" rows={rows} rowKey={rowKey} columns={columns}
    search={{ value: query, onChange: setQuery, matches: (row, term) => row.name.includes(term) }}
    sort={{ value: order, onChange: setOrder }}
    pagination={{ page, pageSize: 2, onPageChange: setPage }}
    actions={<button type="button" onClick={() => submit([])}>新建</button>}
    selection={{ mode: "multiple", selected, onChange: setSelected, label: row => row.name,
      disabled: row => row.id === "d", actions: <button onClick={() => submit([...selected])}>查看选中项</button> }}
    rowActions={row => <button type="button" onClick={() => submit([row.id])}>查看{row.name}</button>} />;
}

it("全选仅操作本页可选行，翻页和排序都按行键保留选择，清空后回到表头", () => {
  const submit = vi.fn();
  render(<Members submit={submit} />);
  expect(screen.getByRole("table", { name: "用量" })).toBeVisible();
  expect(names()).toEqual(["甲", "乙"]);
  expect(screen.getByRole("cell", { name: "0" })).toBeVisible();
  fireEvent.click(button("查看乙"));
  expect(submit).toHaveBeenLastCalledWith(["b"]);
  fireEvent.click(checkbox("甲"));
  const all = checkbox("全选本页");
  expect(all).toHaveProperty("indeterminate", true);
  expect(screen.queryByRole("searchbox")).toBeNull();
  expect(screen.queryByText("新建")).toBeNull();
  fireEvent.click(all);
  expect(all).toBeChecked();
  expect(screen.getByText("已选 2 项")).toBeVisible();
  fireEvent.click(button("下一页"));
  expect(all).not.toBeChecked();
  expect(all).toHaveProperty("indeterminate", false);
  expect(checkbox("丁")).toBeDisabled();
  fireEvent.click(all);
  expect(all).toBeChecked();
  expect(checkbox("丁")).not.toBeChecked();
  fireEvent.click(all);
  expect(checkbox("丙")).not.toBeChecked();
  fireEvent.click(button("总数"));
  expect(names()).toEqual(["乙", "丁"]);
  expect(checkbox("乙")).toBeChecked();
  expect(checkbox("丁")).not.toBeChecked();
  expect(screen.getByRole("columnheader", { name: "总数" })).toHaveAttribute("aria-sort", "ascending");
  fireEvent.click(button("总数"));
  expect(names()).toEqual(["甲", "丙"]);
  expect(checkbox("甲")).toBeChecked();
  expect(screen.getByRole("columnheader", { name: "总数" })).toHaveAttribute("aria-sort", "descending");
  fireEvent.click(button("查看选中项"));
  expect(submit).toHaveBeenLastCalledWith(["a", "b"]);
  fireEvent.click(button("取消选择"));
  expect(all).toHaveFocus();
  expect(checkbox("甲")).not.toBeChecked();
  expect(button("新建")).toBeVisible();
});

it("中文输入期间保留当前页，提交后过滤整表，空结果不会继续翻页", () => {
  render(<Members submit={vi.fn()} />);
  fireEvent.click(button("下一页"));
  const search = screen.getByRole("searchbox", { name: "搜索" });
  fireEvent.compositionStart(search);
  fireEvent.change(search, { target: { value: "yi" } });
  expect(names()).toEqual(["丙", "丁"]);
  fireEvent.compositionEnd(search, { target: { value: "乙" } });
  expect(names()).toEqual(["乙"]);
  expect(screen.getByText("1–1，共 1 条")).toBeVisible();
  fireEvent.change(search, { target: { value: "不存在" } });
  expect(screen.getByText("暂无数据")).toBeVisible();
  expect(checkbox("全选本页")).toBeDisabled();
  expect(button("下一页")).toHaveAttribute("aria-disabled", "true");
  fireEvent.change(search, { target: { value: "" } });
  expect(names()).toEqual(["甲", "乙"]);
});

it("单选行按键互斥，不会出现全选，列表更新后仍选中原项", () => {
  function Single({ data }: { data: Row[] }) {
    const [selected, setSelected] = useState<string | null>(null);
    return <DataTable rows={data} rowKey={rowKey} columns={columns}
      selection={{ mode: "single", selected, onChange: setSelected, label: row => row.name }} />;
  }
  const view = render(<Single data={rows} />);
  expect(screen.queryByRole("checkbox")).toBeNull();
  const radio = (name: string) => screen.getByRole("radio", { name });
  fireEvent.click(radio("甲"));
  fireEvent.click(radio("乙"));
  expect(radio("甲")).not.toBeChecked();
  view.rerender(<Single data={[...rows].reverse()} />);
  expect(radio("乙")).toBeChecked();
  fireEvent.click(button("取消选择"));
  expect(radio("乙")).not.toBeChecked();
});
