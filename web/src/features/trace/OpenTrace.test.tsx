import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import OperationsPanel from "../operations";
import type { ApiRequest } from "../operations/shared";

stubDialogMethods();

it("追踪脚本失败时保留本轮记录，重试只载入弹窗，关闭后回到原入口", async () => {
  const created_at = "2026-12-12T10:00:00Z";
  const run = { id: "turn", member_id: "member", member_name: "小林", state: "succeeded", trust: "trusted_local", created_at,
    receipt: { state: "succeeded", phases: [{ phase: "thinking", sequence: 1, started_at: created_at }] } };
  const request = vi.fn(async (path: string) => path.endsWith("/turn") ? run : { items: [run] });
  render(<OperationsPanel section="runs" members={[]} request={request as ApiRequest} revision={0} />);
  fireEvent.click(await screen.findByRole("button", { name: /^已完成/ }));
  const detail = within(await screen.findByRole("region", { name: "运行详情" }));
  const entry = detail.getByRole("button", { name: "查看追踪" });
  entry.focus();
  const failed = vi.fn(() => { throw new Error("internal module URL"); });
  vi.doMock("./TraceDialog", failed);
  try {
    fireEvent.click(entry);
    await act(() => vi.dynamicImportSettled());
    const alert = detail.getByRole("alert");
    expect(failed).toHaveBeenCalledOnce();
    expect(alert).toHaveFocus();
    expect(alert).toHaveTextContent("追踪载入失败。");
    expect(alert).not.toHaveTextContent("internal module URL");
    expect(entry).toHaveAttribute("aria-expanded", "true");
    expect(detail.getByRole("list", { name: "运行时间线" })).toBeVisible();
    expect(screen.queryByRole("dialog")).toBeNull();
  } finally {
    vi.doUnmock("./TraceDialog");
  }
  const before = request.mock.calls.length;
  fireEvent.click(detail.getByRole("button", { name: "重新载入" }));
  await act(() => vi.dynamicImportSettled());
  const dialog = within(screen.getByRole("dialog", { name: "追踪" }));
  expect(detail.queryByRole("alert")).toBeNull();
  expect(request).toHaveBeenCalledTimes(before);
  fireEvent.click(dialog.getByRole("button", { name: "关闭追踪" }));
  expect(entry).toHaveFocus();
  expect(entry).toHaveAttribute("aria-expanded", "false");
  expect(request.mock.calls.filter(([path]) => path.endsWith("/turn"))).toHaveLength(1);
});
