import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { deferredPage } from "./deferredPage";
import { useWrite } from "./shared";

it("页面载入失败只重试当前页，保留外部编辑和最新上下文", async () => {
  const request = vi.fn();
  const load = vi.fn().mockRejectedValueOnce(new Error("internal path"))
    .mockResolvedValue({ default: ({ context }: { context: { revision: number } }) => <p>当前版本 {context.revision}</p> });
  const Usage = deferredPage("工作区用量", load);
  function Panel({ revision }: { revision: number }) {
    const write = useWrite(request, vi.fn());
    return <><input aria-label="聊天草稿" /><Usage context={{ revision, members: [], request }} write={write} /></>;
  }
  const page = render(<Panel revision={1} />);
  expect(screen.getByRole("status")).toHaveTextContent("正在载入工作区用量…");
  fireEvent.change(screen.getByLabelText("聊天草稿"), { target: { value: "未发的正文" } });
  const failure = await screen.findByRole("alert");
  expect(failure).toHaveTextContent("工作区用量页面载入失败");
  expect(failure).not.toHaveTextContent("internal path");
  expect(screen.queryByRole("status")).toBeNull();
  page.rerender(<Panel revision={2} />);
  expect(load).toHaveBeenCalledTimes(1);
  fireEvent.click(screen.getByRole("button", { name: "重新载入页面" }));
  expect(screen.getByRole("status")).toHaveTextContent("正在载入工作区用量…");
  expect(await screen.findByText("当前版本 2")).toBeVisible();
  expect(screen.getByLabelText("聊天草稿")).toHaveValue("未发的正文");
  page.rerender(<Panel revision={3} key="reopen" />);
  expect(screen.getByText("当前版本 3")).toBeVisible();
  expect(load).toHaveBeenCalledTimes(2);
  expect(request).not.toHaveBeenCalled();
});
