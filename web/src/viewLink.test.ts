import { expect, it } from "vitest";
import { readView, viewLink } from "./viewLink";

it.each([
  ["general", "general"], ["models", "providers"], ["devices", "remote"], ["automation", "schedules"],
  ["accounts", "accounts"], ["usage", "usage"], ["skills", "skills"], ["profiles", "profiles"],
  ["runs", "runs"], ["reconcile", "reconcile"], ["journal", "journal"],
])("打开 %s 保留原有上下文", (key, page) => {
  const params = new URLSearchParams({ page: key, q: "汇总", direct: "a".repeat(32) });
  const link = new URL(viewLink(params), location.href);
  const restored = new URLSearchParams(link.hash.slice(4));
  expect(readView(restored).page).toBe(page);
  expect(restored.get("q")).toBe("汇总");
  expect(restored.get("direct")).toBe("a".repeat(32));
});

it("项目技能保留项目和频道范围", () => {
  const scope = { project: "a".repeat(32), channel: "b".repeat(32) };
  expect(readView(new URLSearchParams({ panel: "skills", ...scope }))).toMatchObject({ panel: "skills", scope, page: undefined });
});
