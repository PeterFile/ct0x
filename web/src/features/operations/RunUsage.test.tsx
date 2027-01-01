import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import { setLocale } from "../../i18n";
import type { Usage } from "../../api/types";
import { RunUsage } from "./RunUsage";

const cumulative = { input_tokens: 12000, cache_read_tokens: 9500, output_tokens: 230 };
const first = { input_tokens: 0, cache_read_tokens: 0, output_tokens: 23 };
const open = (usage?: Usage, initial?: Usage) =>
  render(<RunUsage run={{ receipt: { usage, first_call_usage: initial }, skills: [] }} />);

it("单表按口径对照，两列共用指标，每列只读取自身回执", () => {
  open(cumulative, first);
  const table = within(screen.getByRole("table", { name: "本轮用量" }));
  const compare = screen.getByRole("button", { name: "首次调用" });
  expect(compare).toHaveAttribute("aria-expanded", "false");
  expect(table.getAllByRole("columnheader")).toHaveLength(2);
  expect(table.queryByText("23")).toBeNull();
  fireEvent.click(compare);
  expect(compare).toHaveAttribute("aria-expanded", "true");
  expect(table.getAllByRole("columnheader").map(cell => cell.textContent)).toEqual(["指标", "累计", "首次调用"]);
  expect(table.getAllByRole("rowheader").map(cell => cell.textContent)).toEqual(["输入 Token", "缓存读取 Token", "缓存命中率", "输出 Token"]);
  expect(table.getAllByRole("cell").map(cell => cell.textContent)).toEqual(["12K", "0", "9.5K", "0", "79.2%", "无输入 Token", "230", "23"]);
  fireEvent.click(compare);
  expect(table.queryByText("23")).toBeNull();
  expect(table.getByText("12K")).toHaveAccessibleDescription("12,000 Token");
});

it("只有首次调用时直接显示，未提供累计用量", () => {
  open(undefined, first);
  expect(screen.getByText("回执未提供累计用量。")).toBeVisible();
  expect(screen.getByRole("columnheader", { name: "首次调用" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "首次调用" })).toBeNull();
  expect(screen.getByText("23")).toBeVisible();
});

it("没有首次时注明缺项，不把异常读数换算成错误比例", () => {
  open({ ...cumulative, input_tokens: 70, cache_read_tokens: 71 });
  expect(screen.getByText("首次调用未提供")).toBeVisible();
  expect(screen.getByText("71")).toBeVisible();
  expect(screen.getByText("未知")).toBeVisible();
});

it("两种用量和快照均缺失时分别说明", () => {
  open();
  expect(screen.queryByRole("table")).toBeNull();
  expect(screen.getByText("回执未提供累计用量。")).toBeVisible();
  expect(screen.getByText("首次调用未提供")).toBeVisible();
  fireEvent.click(screen.getByText("本轮技能快照"));
  expect(screen.getByText("没有已记录的技能快照。")).toBeVisible();
});

it("同名技能按快照分列，全长校验值与来源可复制，缺失来源不生成链接", () => {
  const one = { id: "a", name: "校验", description: "第一份\n记录", content_sha256: "af".repeat(32), source_uri: "https://example.test/old" };
  const two = { ...one, id: "b", description: "第二份记录", content_sha256: "bf".repeat(32), source_uri: "" };
  render(<RunUsage run={{ skills: [one, two] }} />);
  expect(screen.getByText(one.content_sha256)).not.toBeVisible();
  fireEvent.click(screen.getByText("本轮技能快照"));
  const items = screen.getAllByRole("article");
  expect(screen.getAllByRole("heading", { name: "校验" })).toHaveLength(2);
  expect(within(items[0]).getByText(one.source_uri)).toBeVisible();
  expect(within(items[0]).getByText(one.content_sha256)).toBeVisible();
  expect(within(items[1]).getByText(two.id)).toBeVisible();
  expect(within(items[1]).getByText(two.content_sha256)).toBeVisible();
  expect(within(items[1]).queryByText("来源")).toBeNull();
  expect(screen.queryByRole("link")).toBeNull();
});

it("切换语言保留展开的首次调用对照和用量数据", async () => {
  const run = { receipt: { usage: cumulative, first_call_usage: first } };
  const view = render(<RunUsage run={run} />);
  fireEvent.click(screen.getByRole("button", { name: "首次调用" }));
  try {
    await setLocale("en-US");
    view.rerender(<RunUsage run={run} />);
    expect(screen.getByRole("button", { name: "First call" })).toHaveAttribute("aria-expanded", "true");
    const table = within(screen.getByRole("table", { name: "Usage for this run" }));
    expect(table.getByText("9.5K")).toHaveAccessibleDescription("9,500 Token");
    expect(table.getByRole("row", { name: "Cache hit rate 79.2% No input tokens" })).toBeVisible();
  } finally {
    await setLocale("zh-CN");
  }
  view.rerender(<RunUsage run={run} />);
  expect(screen.getByRole("row", { name: "缓存命中率 79.2% 无输入 Token" })).toBeVisible();
});
