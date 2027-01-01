import { afterEach, expect, it } from "vitest";
import { errorMessage } from "./remote";
import { byLocale, getLocale, restoreLocale, setLocale, translator } from "./index";

afterEach(() => {
  localStorage.clear();
  restoreLocale();
});

it("启动时恢复语言，未知或损坏的偏好回退到中文", () => {
  for (const [value, locale] of [['"en-US"', "en-US"], ['"fr-FR"', "zh-CN"], ['"en-US"', "en-US"], ["{", "zh-CN"]]) {
    localStorage.setItem("aw:v1:locale", value);
    restoreLocale();
    expect(getLocale()).toBe(locale);
    expect(document.documentElement.lang).toBe(locale);
  }
});

it("语言切换后重用格式器，参数按翻译指定的顺序插入，保留原文和特殊字符", async () => {
  const t = translator({ "来自 {0} 的 {1}": "{1} from {0}" });
  const date = byLocale(locale => new Intl.DateTimeFormat(locale, { month: "long", timeZone: "UTC" }));
  const stamp = Date.UTC(2026, 0, 1);
  expect(t("来自 {0} 的 {1}", "林青", "消息 {0} $&")).toBe("来自 林青 的 消息 {0} $&");
  expect(date().format(stamp)).toBe("一月");
  await setLocale("en-US");
  expect(t("来自 {0} 的 {1}", "林青", "消息 {0} $&")).toBe("消息 {0} $& from 林青");
  expect(date().format(stamp)).toBe("January");
  await setLocale("zh-CN");
  expect(date().format(stamp)).toBe("一月");
});

it("语言偏好只在请求保存时写入，窗口状态可独立切换", async () => {
  await setLocale("en-US");
  await setLocale("zh-CN", false);
  expect(getLocale()).toBe("zh-CN");
  restoreLocale();
  expect(getLocale()).toBe("en-US");
});

it("历史预算与巡检回执指向现有入口，未匹配的原文保持不变", async () => {
  const price = "未配置当前模型单价，无法预留执行预算。请在工作区用量中设置价格";
  const interrupted = "服务重启，巡检已中断。请在工作区用量中核对费用";
  expect(errorMessage(price)).toContain("用量分析的「设置消费上限」");
  expect(errorMessage(interrupted)).toContain("请在用量分析中核对费用");
  await setLocale("en-US", false);
  expect(errorMessage(price)).toContain("Manage spending limits under Usage analytics");
  expect(errorMessage(interrupted)).toContain("Usage analytics");
  expect(errorMessage("核对工作区用量")).toBe("核对工作区用量");
});
