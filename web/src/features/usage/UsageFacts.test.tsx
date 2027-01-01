import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { UsageRow } from "../../api/usage";
import { UsageRecords } from "./UsageFacts";

it("会话用量保留费用、准确用量与消息定位，名称缺失时不展示内部标识", () => {
  const row: UsageRow = {
    kind: "call", id: "internal-row", session_id: "internal-session", run_id: "internal-run",
    project_id: "internal-project", channel_id: "internal-channel", member_id: "internal-member",
    task_id: "internal-task", message_id: "internal-message", account_id: "internal-account",
    member_name: "", project_name: "", channel_name: "", model: "分析模型", provider_id: "local",
    input: 1000, output: 100, cache_read: 120, cache_write: 30, time: "2026-12-01T11:14:15Z",
    cost_basis: "actual", cost_usd: 0.012,
  };
  const jump = vi.fn();
  const { container } = render(<UsageRecords rows={[row]} onMessageJump={jump} />);
  fireEvent.click(screen.getByText("成员 分析模型"));
  expect(screen.getByText("1.25K Token").closest("summary")).toHaveAccessibleDescription("1,250 Token");
  expect(screen.getByText("实际 $0.012")).toBeVisible();
  expect(screen.getByText("缓存写入").nextElementSibling).toHaveTextContent("30");
  expect(container).not.toHaveTextContent(/internal-|查看技术标识/);
  fireEvent.click(screen.getByRole("button", { name: "定位消息" }));
  expect(jump).toHaveBeenCalledExactlyOnceWith({ project_id: row.project_id, channel_id: row.channel_id, message_id: row.message_id });
});
