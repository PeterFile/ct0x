import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import type { Message } from "../../api/types";
import { CollectExperience } from "./CollectExperience";

const items = ["用户原话", "保留列顺序", "无关讨论"].map((content, index): Message => ({
  project_id: "project", channel_id: "channel", sender_id: "user", source_kind: "local_user_chat",
  id: String(index), content, sequence: index + 1, created_at: "2026-12-15T01:02:03Z",
}));

afterEach(() => vi.unstubAllGlobals());

it("只收录勾选的原话，取消不保存也不产生待答", async () => {
  stubDialogMethods();
  const save = vi.fn(async (_path: string, _options: RequestInit) => Response.json({ id: "saved" }));
  vi.stubGlobal("fetch", save);
  render(<CollectExperience message={items[1]} items={items} />);
  const open = screen.getByRole("button", { name: "收录项目经验" });
  fireEvent.click(open);
  fireEvent.click(screen.getByRole("button", { name: "取消" }));
  expect(save).not.toHaveBeenCalled();
  fireEvent.click(open);
  expect(screen.getByRole("checkbox", { name: /保留列顺序/ })).toBeChecked();
  fireEvent.click(screen.getByRole("checkbox", { name: /用户原话/ }));
  fireEvent.click(screen.getByRole("button", { name: /确认收录/ }));
  await waitFor(() => expect(save).toHaveBeenCalledTimes(2));
  expect(save.mock.calls.map(([path, options]) => {
    const body = JSON.parse(String(options.body));
    return [path, body.original_message_id, body.decision];
  })).toEqual([
    ["/api/v1/projects/project/project-experiences", "0", "用户原话"],
    ["/api/v1/projects/project/project-experiences", "1", "保留列顺序"],
  ]);
});
