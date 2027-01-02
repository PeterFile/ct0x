import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { type ApiRequest, useWrite } from "./shared";

afterEach(() => {
  vi.useRealTimers();
});

function Editor({ request, refresh }: { request: ApiRequest; refresh: () => void }) {
  const write = useWrite(request, refresh);
  return <dialog open aria-label="编辑">
    <button type="button" onClick={() => void write.send("/save", "POST", {}, {
      target: "配置", action: "保存", receipt: "已保存",
    })}>提交</button>
    <span>{write.path} {write.confirmed ? "已确认" : write.busy ? "正在提交" : "未确认"}</span>
    {write.feedback}
  </dialog>;
}

it.each(["关闭", "超时"])("%s通知保留原请求路径和已确认结果", async mode => {
  vi.useFakeTimers();
  let finish!: () => void;
  const request = vi.fn(() => new Promise<void>(resolve => { finish = resolve; }));
  const refresh = vi.fn();
  render(<Editor request={request as ApiRequest} refresh={refresh} />);
  const area = within(screen.getByRole("dialog"));
  fireEvent.click(area.getByRole("button", { name: "提交" }));
  expect(area.getByText("/save 正在提交")).toBeVisible();
  expect(area.queryByRole("status")).toBeNull();
  expect(area.queryByText(/等待回执/)).toBeNull();
  fireEvent.click(area.getByRole("button", { name: "提交" }));
  expect(request).toHaveBeenCalledOnce();
  await act(async () => finish());
  expect(area.getByRole("status")).toHaveTextContent(/配置.*已保存/);
  if (mode === "关闭") fireEvent.click(area.getByRole("button", { name: "关闭通知" }));
  else act(() => vi.advanceTimersByTime(10000));
  expect(area.queryByRole("status")).toBeNull();
  expect(area.getByText("/save 已确认")).toBeVisible();
  expect(refresh).toHaveBeenCalledOnce();
});

it("请求待确认时保留错误与核对说明，下一次写入以新回执为准", async () => {
  vi.useFakeTimers();
  const request = vi.fn().mockRejectedValueOnce({ status: 0, problem: { message: "未取得回执。" } }).mockResolvedValueOnce({});
  const refresh = vi.fn();
  render(<Editor request={request} refresh={refresh} />);
  const submit = screen.getByRole("button", { name: "提交" });
  await act(async () => { fireEvent.click(submit); });
  act(() => vi.advanceTimersByTime(60000));
  expect(screen.getByRole("alert")).toHaveTextContent("保存 未取得回执。请在「收件箱」核对原请求。");
  expect(screen.getByText("/save 未确认")).toBeVisible();
  expect(refresh).not.toHaveBeenCalled();
  await act(async () => { fireEvent.click(submit); });
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.getByRole("status")).toHaveTextContent("已保存");
  expect(request).toHaveBeenCalledTimes(2);
});

it("收到明确拒绝时显示失败原因，不提示核对或自动重复提交", async () => {
  const request = vi.fn().mockRejectedValue({ status: 403, problem: { message: "当前成员无权修改。" } });
  const refresh = vi.fn();
  render(<Editor request={request} refresh={refresh} />);
  fireEvent.click(screen.getByRole("button", { name: "提交" }));
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("当前成员无权修改。");
  expect(alert).not.toHaveTextContent("待确认");
  fireEvent.click(within(alert).getByRole("button", { name: "关闭通知" }));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.getByText("/save 未确认")).toBeVisible();
  expect(screen.queryByText("已保存")).toBeNull();
  expect(request).toHaveBeenCalledOnce();
  expect(refresh).not.toHaveBeenCalled();
});
