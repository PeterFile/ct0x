import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import { Members, Profiles } from "./People";

stubDialogMethods();

it("浏览和管理模板时区分 Agent、模型及推理级别，缺失目录时保留已存 ID", () => {
  const at = "2026-12-01T00:00:00Z";
  const base = { id: "one", role: "编码", name: "开发", workspace_id: "w", provider_id: "codex", created_at: at, updated_at: at };
  const profiles = [base, { ...base, id: "two", model: "org/group/model", thinking_level: "xhigh" }];
  const props = { profiles, providers: [], onMutation: vi.fn() };
  const { rerender } = render(<Profiles {...props} />);
  function verify() {
    expect(screen.getByText("codex", { selector: ".profile-summary > span" })).toBeVisible();
    expect(screen.queryByText(/默认模型 默认推理/)).toBeNull();
    const summary = screen.getByText("codex org/group/model 极高").closest(".profile-summary")!;
    expect(summary).not.toHaveAttribute("title");
    expect(summary.querySelector("img")).toHaveAttribute("src", "/brands/codex-color.svg");
  }
  verify();
  rerender(<Members {...props} path="/channel" members={[]} onMention={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "添加 Bot" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  verify();
});
