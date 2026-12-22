import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import type { Member, WorkDelegation, WorkReport } from "../../api/types";
import { recipientNames } from "../chat/mentions";
import { CollaborationRecord } from "./CollaborationRecord";

const names = recipientNames([
  { id: "a", name: "小林", role: "复核" },
  { id: "b", name: "小林", role: "起草" },
  { id: "c", name: "小周" },
] as Member[]);
const common = {
  id: "record", assignment_id: "assignment", task_revision: 2, author_id: "a",
  created_at: "2026-12-20T11:30:19Z", author_turn_id: "turn", author_attempt_id: "attempt",
};
const delegation = {
  ...common, delegate_member_id: "c", owner_member_id: "a", question: "复查\n初稿", status: "reported", execution_state: "failed",
} as WorkDelegation;
const report = {
  ...common, member_id: "a", report: "保留第一版", kind: "handback", coordinator_member_id: "c",
} as WorkReport;

it("委派按身份合并人员，历史版本、状态、时间和登记人标识可查", () => {
  const { rerender } = render(<CollaborationRecord item={delegation} names={names} revision={3} />);
  expect(screen.getByText("负责人兼登记人 小林 · 复核")).toBeVisible();
  expect(screen.getByText("已回报")).toBeVisible();
  const identity = screen.getByText("协作成员").closest("header");
  expect(identity).toHaveTextContent("小周");
  expect(identity?.querySelector("time")).toHaveAttribute("datetime", common.created_at);
  expect(screen.getAllByText("协作成员")).toHaveLength(1);
  expect(screen.queryByText("执行失败")).toBeNull();
  expect(screen.getByText("任务版本 2（当前 3）")).toBeVisible();
  expect(screen.getByText(/复查/).textContent).toBe(delegation.question);
  expect(screen.getByRole("button", { name: /^记录于/ })).toHaveAttribute("data-tip", expect.stringContaining(common.created_at));
  const show = screen.getByText("查看委派标识");
  expect(show).toHaveAccessibleDescription(/小周.*协作成员/);
  fireEvent.click(show);
  expect(screen.getByText("登记人轮次").nextSibling).toHaveTextContent("turn");
  expect(screen.getByText("登记人执行").nextSibling).toHaveTextContent("attempt");
  expect(screen.queryByText("通知消息")).toBeNull();
  rerender(<CollaborationRecord item={{ ...delegation, author_id: "b", status: "suppressed" }} names={names} revision={2} />);
  expect(screen.getByText("未投递")).toBeVisible();
  expect(screen.getByText("负责人 小林 · 复核")).toBeVisible();
  expect(screen.getByText("登记人 小林 · 起草")).toBeVisible();
  rerender(<CollaborationRecord item={{ ...delegation, status: "delivered", execution_state: "succeeded" }} names={names} revision={2} />);
  expect(screen.getByText("执行结束，未回报")).toHaveAttribute("data-tone", "warning");
  rerender(<CollaborationRecord item={{ ...delegation, status: "delivered", execution_state: "other" as WorkDelegation["execution_state"] }}
    names={names} revision={2} />);
  expect(screen.getByText("执行状态未知")).toHaveAttribute("data-tone", "neutral");
});

it("历史报告仅在登记人一致时合并，保留接收者、独立编号和缺失身份", () => {
  render(<>
    <CollaborationRecord item={report} names={names} revision={2} />
    <CollaborationRecord item={{ ...report, id: "other", member_id: "user", author_id: "missing", created_at: "" }}
      names={names} revision={2} />
  </>);
  const [one, two] = screen.getAllByRole("article").map(el => within(el));
  expect(one.getByText("已回交 · 兼登记人")).toBeVisible();
  expect(one.getByText("已回交 · 兼登记人").closest("header")).toHaveTextContent("小林 · 复核");
  expect(two.getByText("已回交").closest("header")).toHaveTextContent("本地用户");
  expect(two.getByText("已回交").closest("header")).toHaveTextContent("时间未检测");
  expect(one.getByText("该次接收协调员 小周")).toBeVisible();
  expect(one.queryByText(/^登记人 /)).toBeNull();
  expect(two.getByText("本地用户")).toBeVisible();
  expect(two.getByText("登记人 成员不可见")).toBeVisible();
  expect(two.getByText("时间未检测")).toBeVisible();
  fireEvent.click(one.getByText("查看报告标识"));
  expect(one.getByText("报告 ID")).toBeVisible();
  expect(two.getByText("报告 ID")).not.toBeVisible();
  expect(one.queryByText("关联委派")).toBeNull();
});
