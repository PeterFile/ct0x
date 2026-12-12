import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { request } from "../../api/client";
import { Journal } from "./Journal";

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

it("写入待确认时按原标识重试，收到回执后清除待确认项", async () => {
  const path = "/api/v1/projects/p/channels/c/messages";
  const body = { content: "核对发票" };
  const send = vi.fn(async (_path: string, _init: RequestInit) => Response.json({ id: "m" }));
  send.mockRejectedValueOnce(new TypeError("连接中断"));
  vi.stubGlobal("fetch", send);
  await expect(request(path, { method: "POST", body, key: "original" })).rejects.toThrow();
  const onRetry = vi.fn();
  render(<Journal onRetry={onRetry} />);
  expect(screen.getByText("核对发票")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByText("暂无等待系统回执的写入")).toBeVisible();
  expect(screen.getByRole("status")).toHaveTextContent("已收到消息请求的回执。");
  expect(onRetry).toHaveBeenCalledWith({ path, body, key: "original", method: "POST" }, { id: "m" });
  expect(send.mock.calls[1]).toEqual(send.mock.calls[0]);
});
