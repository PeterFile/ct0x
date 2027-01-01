import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { ProfileEditor } from "./ProfileEditor";

it("新建 Bot 直接选颜色和造型，固定色保留原选择，恢复默认后不再标记未保存", () => {
  render(<ProfileEditor kind="bot" source={{ kind: "blank" }} providers={[]} close={vi.fn()} saved={vi.fn()} />);
  const radio = (name: string) => screen.getByRole("radio", { name });
  const preview = screen.getByRole("img", { name: /^预览 / });
  const original = preview.getAttribute("aria-label");
  expect(screen.getByRole("textbox", { name: "名称" })).toHaveFocus();
  expect(screen.getByRole("textbox", { name: "技能" })).not.toBeRequired();
  expect(screen.queryByText(/选填|用逗号或换行分隔|头像保存在工作区|创建后，可在多个频道/)).toBeNull();
  fireEvent.click(radio("蓝色"));
  fireEvent.click(radio("星星"));
  expect(preview).toHaveAccessibleName("预览 蓝色星星");
  expect(screen.getByText("未保存")).toBeVisible();
  fireEvent.click(radio("南瓜"));
  expect(preview).toHaveAccessibleName("预览 橙色南瓜");
  expect(radio("橙色")).toBeChecked();
  expect(radio("蓝色")).toBeDisabled();
  fireEvent.click(radio("星星"));
  expect(radio("蓝色")).toBeEnabled();
  expect(radio("蓝色")).toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "恢复默认头像" }));
  expect(preview).toHaveAttribute("aria-label", original);
  expect(screen.queryByText("未保存")).toBeNull();
});
