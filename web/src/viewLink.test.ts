import { expect, it } from "vitest";
import { readView, viewLink } from "./viewLink";

it.each([
  ["general", "general"], ["models", "models"], ["providers", "models"], ["devices", "devices"], ["remote", "devices"], ["automation", "schedules"],
  ["accounts", "models"], ["usage", "usage"], ["skills", "skills"], ["profiles", "profiles"],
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

it.each(["runs", "reconcile", "journal"])("旧 %s 链接只把可核实的成员交给收件箱", route => {
  const member = "e".repeat(32);
  const params = new URLSearchParams({ page: route, member, q: "不应传递的原内容" });
  const view = readView(params);
  expect(view.inbox).toBe("pending");
  expect(view.page).toBeUndefined();
  expect(view.work).toBe(route === "runs" ? member : undefined);
  expect(viewLink(params)).toBe("/#aw?inbox=pending" + (route === "runs" ? "&work=" + member : ""));
  params.set("member", "错误标识");
  expect(viewLink(params)).toBe("/#aw?inbox=pending" + (route === "runs" ? "&work=history" : ""));
});

it.each(["page=runs", "page=runs&member=expired", "page=runs&member=&q=secret"])("旧链接 %s 没有可核实的成员时仍能找回工作记录入口", value => {
  const params = new URLSearchParams(value);
  expect(readView(params).work).toBe("history");
  const link = viewLink(params);
  expect(link).toBe("/#aw?inbox=pending&work=history");
  const restored = new URLSearchParams(link.split("#aw?")[1]);
  expect(readView(restored)).toMatchObject({ inbox: "pending", work: "history" });
  expect(viewLink(restored)).toBe(link);
});

it("普通收件箱和其他标签不显示工作记录提示", () => {
  expect(readView(new URLSearchParams("inbox=pending")).work).toBeUndefined();
  expect(readView(new URLSearchParams("inbox=unread&work=history")).work).toBeUndefined();
});
