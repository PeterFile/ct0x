import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Data } from "../../ui/ReadState";
import { usePage, type ApiRequest } from "./shared";

function Results({ request, path = "/items?q=one", revision = 0 }: {
  request: ApiRequest; path?: string; revision?: number;
}) {
  const page = usePage<string>({ request, members: [], revision }, path);
  return <Data {...page} label="消息">
    <div data-testid="results">{page.data?.items.join(",")}</div>
    {page.controls}
  </Data>;
}

const first = { items: ["第一页数据"], next_cursor: "second/2" };
const second = { items: ["第二页数据"], next_cursor: "third" };

it("刷新中禁用两个翻页方向，返回首页失败保留当前页并重试首页", async () => {
  let finish!: (data: typeof second) => void;
  const request = vi.fn().mockResolvedValueOnce(first).mockResolvedValueOnce(second)
    .mockImplementationOnce(() => new Promise(done => { finish = done; }))
    .mockRejectedValueOnce({ status: 503, problem: { message: "服务繁忙" } }).mockResolvedValueOnce(first);
  const view = render(<Results request={request} />);
  fireEvent.click(await screen.findByRole("button", { name: "下一页" }));
  await screen.findByText("第二页数据");
  view.rerender(<Results request={request} revision={1} />);
  const controls = within(screen.getByRole("navigation", { name: "分页" }));
  for (const name of ["回到第一页", "下一页"]) expect(controls.getByRole("button", { name })).toBeDisabled();
  await act(async () => finish(second));
  fireEvent.click(screen.getByRole("button", { name: "回到第一页" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("第一页读取失败，仍显示原页：服务繁忙");
  expect(screen.getByText("第二页数据")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试翻页" }));
  expect(await screen.findByText("第一页数据")).toBeVisible();
  expect(request.mock.calls.map(([url]) => url)).toEqual([
    "/items?q=one", "/items?q=one&before=second%2F2", "/items?q=one&before=second%2F2", "/items?q=one", "/items?q=one",
  ]);
});

it("翻页等待和失败保留原页，重试同一游标，重复游标不能循环", async () => {
  let reject!: (reason: unknown) => void;
  const request = vi.fn().mockResolvedValueOnce(first)
    .mockImplementationOnce(() => new Promise((_, fail) => { reject = fail; }))
    .mockResolvedValueOnce(second).mockResolvedValueOnce({ items: ["第三页数据"], next_cursor: first.next_cursor })
    .mockResolvedValueOnce(first);
  render(<Results request={request} />);
  const next = await screen.findByText("下一页");
  fireEvent.click(next);
  expect(screen.getByText("第一页数据")).toBeVisible();
  expect(screen.getByText("正在读取下一页…")).toBeVisible();
  expect(screen.queryByText("下一页")).toBeNull();
  await act(async () => reject({ status: 503, problem: { message: "暂时离线" } }));
  expect(screen.getByRole("alert")).toHaveTextContent("下一页读取失败，仍显示原页：暂时离线");
  expect(screen.getByText("第一页数据")).toBeVisible();
  fireEvent.click(screen.getByText("重试翻页"));
  expect(await screen.findByText("第二页数据")).toBeVisible();
  expect(screen.queryByRole("alert")).toBeNull();
  fireEvent.click(screen.getByText("下一页"));
  await screen.findByText("第三页数据");
  expect(screen.queryByText("下一页")).toBeNull();
  fireEvent.click(screen.getByText("回到第一页"));
  await screen.findByText("第一页数据");
  expect(request.mock.calls.map(([url]) => url)).toEqual([
    "/items?q=one", "/items?q=one&before=second%2F2", "/items?q=one&before=second%2F2",
    "/items?q=one&before=third", "/items?q=one",
  ]);
  for (const [, options] of request.mock.calls) expect(options.method ?? "GET").toBe("GET");
});

it("原页不能越过权限失败或范围切换，重试也不能提前恢复旧数据", async () => {
  let finish!: (data: typeof second) => void;
  const request = vi.fn().mockResolvedValueOnce(first)
    .mockRejectedValueOnce({ status: 403, problem: { message: "不再可读" } })
    .mockImplementationOnce(() => new Promise(done => { finish = done; }))
    .mockResolvedValueOnce({ items: ["新范围"] }).mockResolvedValueOnce(first);
  const view = render(<Results request={request} />);
  fireEvent.click(await screen.findByText("下一页"));
  expect(await screen.findByRole("alert")).toHaveTextContent("消息读取失败：不再可读");
  expect(screen.queryByText("第一页数据")).toBeNull();
  fireEvent.click(screen.getByText("重新读取消息"));
  expect(screen.queryByText("第一页数据")).toBeNull();
  expect(screen.getByRole("button", { name: "正在读取…" })).toBeDisabled();
  view.rerender(<Results request={request} path="/items?q=two" />);
  await screen.findByText("新范围");
  await act(async () => finish(second));
  expect(screen.queryByText("第二页数据")).toBeNull();
  view.rerender(<Results request={request} />);
  await screen.findByText("第一页数据");
  expect(request.mock.calls.slice(-2).map(([url]) => url)).toEqual(["/items?q=two", "/items?q=one"]);
});

it("暂停查询不等同于切换查询范围，恢复后仍用已选游标读取新数据", async () => {
  const request = vi.fn().mockResolvedValueOnce(first).mockResolvedValueOnce(second)
    .mockResolvedValueOnce({ items: ["当前记录"] });
  const view = render(<Results request={request} />);
  fireEvent.click(await screen.findByText("下一页"));
  await screen.findByText("第二页数据");
  view.rerender(<Results request={request} path="" revision={1} />);
  expect(screen.queryByText("第二页数据")).toBeNull();
  view.rerender(<Results request={request} revision={1} />);
  expect(await screen.findByText("当前记录")).toBeVisible();
  expect(request.mock.calls.map(([url]) => url)).toEqual([
    "/items?q=one", "/items?q=one&before=second%2F2", "/items?q=one&before=second%2F2",
  ]);
});

it("同页资料更新后不借用旧页，首屏错误有单独的重新读取入口", async () => {
  const request = vi.fn().mockRejectedValueOnce({ status: 503, problem: { message: "繁忙" } }).mockResolvedValueOnce(first)
    .mockRejectedValueOnce(new TypeError("断线")).mockResolvedValueOnce(second);
  const view = render(<Results request={request} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("消息读取失败：繁忙");
  fireEvent.click(screen.getByText("重新读取消息"));
  fireEvent.click(await screen.findByText("下一页"));
  await screen.findByText("重试翻页");
  view.rerender(<Results request={request} revision={1} />);
  expect(screen.queryByText("第一页数据")).toBeNull();
  await screen.findByText("第二页数据");
  expect(request).toHaveBeenCalledTimes(4);
});
