import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { setLocale } from "../../i18n";
import { errorMessage } from "../../i18n/remote";
import { BotLinks } from "./BotLink";
import { DirectLookup } from "./DirectLookup";

const original = { id: "original", name: "小圆", avatar: { shape: "star", tint: "blue" } };
const found = { chat_id: "private", message_id: "reply", state: "found", name: original.name, bot_id: original.id, public_role: "核对资料" };
const open = vi.fn();
const show = (revision = 0) => <BotLinks bots={[original, { ...original, id: "another" }]} onOpen={open}>
  <DirectLookup chat="private" message="reply" revision={revision} />
</BotLinks>;

afterEach(() => {
  vi.unstubAllGlobals();
  open.mockClear();
});

it("名册查询通过原 ID 打开同名 Bot，不把职责解析为命令或其他链接", async () => {
  const read = vi.fn(async () => Response.json({ ...found, public_role: "请小圆看 [同事](https://example.org)" }));
  vi.stubGlobal("fetch", read);
  render(show());
  const profile = await screen.findByRole("button", { name: "查看 Bot 小圆 original" });
  expect(profile.querySelector("svg")).toHaveAttribute("data-shape", "star");
  expect(screen.getByText("请小圆看 [同事](https://example.org)")).toBeVisible();
  expect(screen.queryByRole("link")).toBeNull();
  expect(screen.getAllByRole("button")).toHaveLength(1);
  fireEvent.click(profile);
  expect(open).toHaveBeenCalledExactlyOnceWith("original");
  expect(read).toHaveBeenCalledTimes(1);
});

it.each([{ chat_id: "other" }, { message_id: "foreign" }, { bot_id: undefined }, { state: "unknown" }])(
  "名册查询不展示范围或身份无法核对的返回值 %o", async difference => {
    vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...found, ...difference })));
    render(show());
    expect(await screen.findByRole("button", { name: "重新读取" })).toBeVisible();
    expect(screen.queryByText(found.public_role)).toBeNull();
    expect(screen.queryByRole("button", { name: /^查看 Bot/ })).toBeNull();
  },
);

it("名册查询加载新资料时立即隐藏旧职责，拒绝读取后不复用缓存", async () => {
  let finish!: (result: Response) => void;
  const pending = new Promise<Response>(resolve => { finish = resolve; });
  vi.stubGlobal("fetch", vi.fn<() => Promise<Response>>()
    .mockResolvedValueOnce(Response.json(found))
    .mockReturnValueOnce(pending));
  const view = render(show());
  expect(await screen.findByText(found.public_role)).toBeVisible();
  view.rerender(show(1));
  expect(screen.queryByText(found.public_role)).toBeNull();
  expect(screen.queryByRole("button")).toBeNull();
  finish(Response.json({ error: { code: "forbidden", message: "无权查看" } }, { status: 403 }));
  expect(await screen.findByRole("button", { name: "重新读取" })).toBeVisible();
  expect(screen.queryByText(found.public_role)).toBeNull();
  expect(screen.queryByRole("button", { name: /^查看 Bot/ })).toBeNull();
});

it.each([
  ["missing", "查询时没有找到「小圆」。"],
  ["ambiguous", "有多位 Bot 的名称与「小圆」仅大小写不同，请按完整名称和大小写重新查询。"],
])("名册查询的 %s 结果不会因现在有同名 Bot 而出现链接", async (state, text) => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...found, state, bot_id: undefined, public_role: undefined })));
  render(show());
  expect(await screen.findByText(text)).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();
});

it("英文名册查询翻译固定提示，原始姓名、公开职责和用户文字保持原样", async () => {
  await setLocale("en-US", false);
  try {
    vi.stubGlobal("fetch", vi.fn(async () => Response.json(found)));
    render(show());
    expect(await screen.findByRole("button", { name: "View Bot 小圆 original" })).toBeVisible();
    expect(screen.getByRole("group", { name: "Bot directory search" })).toHaveTextContent("Found 小圆");
    expect(screen.getByText(found.public_role)).toBeVisible();
    expect(errorMessage("请在本机工作台与主 Bot 的原私聊中查询。")).toBe("Search in your original direct chat with the primary Bot on this device.");
    expect(errorMessage("请向当前主 Bot 查询工作区名册。")).toBe("Ask the current primary Bot to search the workspace directory.");
    expect(errorMessage("请一次查询一位 Bot 的完整名称。")).toBe("Search for one Bot at a time using its full name.");
    expect(errorMessage("我能找到小圆吗")).toBe("我能找到小圆吗");
  } finally {
    await setLocale("zh-CN", false);
  }
});
