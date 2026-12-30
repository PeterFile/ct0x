import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { LanguagePicker } from "./GeneralSettings";
import { restoreLocale } from "../i18n";

afterEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
  restoreLocale();
});

it("无法访问本地存储时仍能切换语言，并提示偏好不会保存", async () => {
  vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw Error("denied"); });
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw Error("denied"); });
  restoreLocale();
  render(<LanguagePicker />);
  fireEvent.click(screen.getByRole("button", { name: "English" }));
  expect(await screen.findByRole("alert")).toHaveTextContent(/Could not save your language preference/);
  expect(screen.getByRole("group", { name: "Interface language" })).toBeVisible();
});
