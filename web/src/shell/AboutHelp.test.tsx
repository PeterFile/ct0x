import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { recordDiagnostic } from "../api/diagnostics";
import { setLocale } from "../i18n";
import { stubDialogMethods } from "../test/dialog";
import { AboutHelp } from "./AboutHelp";

stubDialogMethods();

afterEach(async () => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.removeItem("aw:v1:writes");
  await setLocale("zh-CN", false);
});

it("打开帮助不上传或下载，主动导出只写入事件和时间，关闭时回到入口", async () => {
  const create = vi.fn((_file: Blob) => "blob:report");
  const revoke = vi.fn();
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = create;
    static revokeObjectURL = revoke;
  });
  const download = vi.fn();
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    download(this.download, this.href);
  });
  const upload = vi.fn();
  vi.stubGlobal("fetch", upload);
  const pending = JSON.stringify([{ token: "sk-bogus", body: "保密的消息原文" }]);
  localStorage.setItem("aw:v1:writes", pending);
  recordDiagnostic("write.pending");
  render(<AboutHelp />);
  const trigger = screen.getByRole("button", { name: "关于与帮助" });
  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "关于与帮助" });
  expect(dialog).toBeVisible();
  expect(screen.getByRole("link", { name: "在 GitHub 反馈" })).toHaveAttribute("rel", "noopener noreferrer");
  expect(dialog).toHaveTextContent("不自动上传");
  expect(create).not.toHaveBeenCalled();
  expect(download).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "导出诊断日志" }));
  const file = create.mock.calls[0][0];
  expect(file.type).toBe("application/json");
  expect(JSON.parse(await file.text())).toEqual([{ event: "write.pending", at: expect.any(Number) }]);
  expect(localStorage.getItem("aw:v1:writes")).toBe(pending);
  expect(download).toHaveBeenCalledExactlyOnceWith("ct0x-diagnostics.json", "blob:report");
  expect(revoke).toHaveBeenCalledExactlyOnceWith("blob:report");
  expect(upload).not.toHaveBeenCalled();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("英文导出失败时隐藏内部错误，允许在原处重试", async () => {
  await setLocale("en-US", false);
  const create = vi.fn().mockImplementationOnce(() => { throw Error("sk-fake-secret"); }).mockReturnValue("blob:report");
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = create;
    static revokeObjectURL = vi.fn();
  });
  const download = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  render(<AboutHelp />);
  fireEvent.click(screen.getByRole("button", { name: "About and help" }));
  const button = screen.getByRole("button", { name: "Export diagnostics" });
  fireEvent.click(button);
  expect(screen.getByRole("alert")).toHaveTextContent("Check your browser");
  expect(document.body).not.toHaveTextContent("sk-fake-secret");
  expect(download).not.toHaveBeenCalled();
  fireEvent.click(button);
  expect(download).toHaveBeenCalledOnce();
  expect(screen.queryByRole("alert")).toBeNull();
});
