import { expect, it } from "vitest";
import type { Member } from "../../api/types";
import { recipientNames } from "./mentions";
import { chatNames } from "./authorNames";

function bot(id: string, name: string): Member {
  return { id, name, bot_id: "bot-" + id, project_id: "p", channel_id: "c", role: "内部配置",
    created_at: "2026-12-30T00:00:00Z", status: "active", lifecycle: "permanent", join_kind: "manual" };
}

it("完整编号和另一组作者短号冲突时，名单重排不改变分配", () => {
  const members = [bot("2fabcd", "星"), bot("abc012", "星"), bot("taken", "星 2fabcd"),
    bot("A02fabcd", "星 ·"), bot("B1234567", "星 ·")];
  const first = chatNames(members);
  const next = chatNames([...members].reverse());
  expect(first.recipients).toEqual(recipientNames(members));
  expect(first.authors).toEqual(next.authors);
  expect(members.map(item => first.authors.get(item.id)?.name)).toEqual([
    "星 · 2fabcd", "星 abc012", "星 2fabcd", "星 · 02fabcd", "星 · 234567",
  ]);
});

it("普通成员没有展示的编号不迫使名字唯一的 Bot 增加后缀", () => {
  const other = { ...bot("guest-abc123", "星"), bot_id: undefined, role: "校对" };
  const members = [other, bot("one", "星 abc123"), bot("two", "星 guest-abc123")];
  const { recipients, authors } = chatNames(members);
  expect(recipients).toEqual(recipientNames(members));
  expect(authors.has(other.id)).toBe(false);
  expect(authors.get("one")?.name).toBe("星 abc123");
  expect(authors.get("two")?.name).toBe("星 guest-abc123");
});

it("同一 Bot 多次入群时，退群旧名和短号都避开当前其他成员的真实姓名", () => {
  const active = bot("new", "星");
  const entries = [
    { ...active, id: "old1bcd099", status: "left" as const },
    { ...active, id: "old2bcd099", status: "left" as const },
    active, bot("other", "星（已退出）"), bot("literal", "星（已退出） 1bcd099"),
  ];
  const { authors } = chatNames(entries);
  expect(entries.map(item => authors.get(item.id)?.name)).toEqual([
    "星（已退出） d1bcd099", "星（已退出） 2bcd099", "星", "星（已退出） other", "星（已退出） 1bcd099",
  ]);
  for (const item of entries) expect(authors.get(item.id)?.description).toBe("成员 " + item.id);
});
