import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { BotWorkEntry } from "../../api/types";
import { localDay } from "../../ui/DateRangePicker";
import { BotWorkLog } from "./BotWorkLog";

const current: BotWorkEntry = {
  id: "run", title: "检查原稿", state: "succeeded", created_at: "2026-12-29T03:00:00Z",
  source: { direct_chat_id: "chat", message_id: "reply" },
};
const previous: BotWorkEntry = {
  id: "task", title: "日常", project_name: "编辑部", task_title: "复核页码", state: "unknown", created_at: "2026-12-27T07:00:00Z",
  source: { project_id: "project", channel_id: "channel", subarea_id: "task", message_id: "input" },
};
const page = (items: BotWorkEntry[], next_cursor = "") => Response.json({ items, next_cursor });
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));

afterEach(() => vi.unstubAllGlobals());

it("按本地日期分组，完整回复与待核对执行分别回到原私聊和任务子区", async () => {
  const jump = vi.fn();
  vi.stubGlobal("fetch", async () => page([current, previous]));
  render(<BotWorkLog botId="bot" revision={1} onMessageJump={jump} />);
  const done = await screen.findByRole("link", { name: /检查原稿.*私聊.*已完成/ });
  const uncertain = screen.getByRole("link", { name: /复核页码.*频道.*编辑部.*日常.*运行结果待核对/ });
  expect(screen.getAllByRole("heading", { level: 3 })).toHaveLength(2);
  expect(done.getAttribute("href")).toContain("direct=chat&message=reply");
  expect(uncertain.getAttribute("href")).toContain("project=project&channel=channel&subarea=task&message=input");
  fireEvent.click(done);
  fireEvent.click(uncertain);
  expect(jump.mock.calls).toEqual([[current.source], [previous.source]]);
});

it("从较早记录改选日期会重置游标，不会显示上一页或上一 Bot 记录", async () => {
  const urls: string[] = [];
  vi.stubGlobal("fetch", async (url: string) => {
    urls.push(url);
    if (url.includes("/other/") || url.includes("day=")) return page([]);
    return url.includes("before=") ? page([previous]) : page([current], "before+02");
  });
  const { rerender } = render(<BotWorkLog botId="bot" revision={0} />);
  await screen.findByText("检查原稿");
  click("查看更早记录");
  await screen.findByText("复核页码");
  expect(urls.at(-1)).toContain("before=before%2B02");
  click("按日期筛选工作日志");
  click(localDay());
  await screen.findByText("当天没有工作记录");
  expect(urls.at(-1)).toBe("/api/v1/bots/bot/work-log?day=" + localDay() + "&limit=20");
  expect(screen.queryByRole("link")).toBeNull();
  click("全部日期");
  await screen.findByText("检查原稿");
  rerender(<BotWorkLog botId="other" revision={0} />);
  expect(screen.queryByText("检查原稿")).toBeNull();
  await screen.findByText("暂无工作记录");
});

it("排队、执行和失败不显示成功，刷新错误会隐藏旧记录并可重试", async () => {
  const fetch = vi.fn()
    .mockResolvedValueOnce(page([{ ...current, state: "queued" }]))
    .mockResolvedValueOnce(page([{ ...current, state: "running" }]))
    .mockResolvedValueOnce(Response.json({ error: { message: "权限已变更" } }, { status: 403 }))
    .mockResolvedValueOnce(page([{ ...current, state: "failed" }]));
  vi.stubGlobal("fetch", fetch);
  const view = (revision: number) => <BotWorkLog botId="bot" revision={revision} />;
  const { rerender } = render(view(1));
  await screen.findByText("已排队");
  rerender(view(2));
  await screen.findByText("执行中");
  rerender(view(3));
  await screen.findByRole("button", { name: "重试读取工作记录" });
  expect(screen.queryByRole("link")).toBeNull();
  click("重试读取工作记录");
  await waitFor(() => expect(screen.getByText("运行失败")).toBeVisible());
  expect(screen.queryByText("已完成")).toBeNull();
});
