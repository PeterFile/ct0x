import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { SettingsActions, SettingsHeader } from "./SettingsHeader";

it("固定标题操作保留页面上下文，独立打开时仍有标题和操作", () => {
  const save = vi.fn();
  const header = <SettingsHeader title="技能" actions={<button onClick={save}>添加技能</button>} />;
  const view = render(<><header aria-label="固定操作" />{header}</>);
  const slot = screen.getByRole("banner", { name: "固定操作" });
  expect(within(slot).queryByRole("button")).toBeNull();
  expect(screen.getByRole("heading", { name: "技能" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "添加技能" }));
  view.rerender(<><header aria-label="固定操作" /><SettingsActions.Provider value={slot}>{header}</SettingsActions.Provider></>);
  expect(screen.getByRole("heading", { name: "技能" })).toBeInTheDocument();
  expect(screen.getAllByRole("button")).toHaveLength(1);
  fireEvent.click(within(slot).getByRole("button", { name: "添加技能" }));
  expect(save).toHaveBeenCalledTimes(2);
});
