import { setLocale } from "../../i18n";
import { expect, it } from "vitest";
import type { AccountQuota } from "../../api/quotas";
import {
  formatQuotaAmount,
  formatQuotaDetails,
  formatResetCountdown,
  quotaWindowAccessibleName,
  quotaWindowLabel,
  quotaWindowName,
} from "./quotaFormat";

const base: AccountQuota = {
  provider_id: "codex",
  account_id: "work",
  auth_revision: 1,
  default: true,
  paused: false,
  status: "ok",
  stale: false,
  plan: "pro",
};

it("统一窗口名称、倒计时与金额格式化", () => {
  expect(quotaWindowName("five_hour")).toBe("5 小时");
  expect(quotaWindowName("team/seven_day")).toBe("team 周");
  expect(quotaWindowLabel("five_hour")).toBe("5h 剩余");
  expect(quotaWindowAccessibleName("seven_day")).toBe("周额度");
  expect(formatQuotaAmount(120, "credits")).toBe("120 积分");
  expect(formatQuotaAmount(22, "USD")).toBe("22 USD");

  const now = Date.parse("2026-01-01T10:30:00Z");
  expect(formatResetCountdown("2026-01-05T03:30:00Z", now)).toEqual({ text: "3d 17h", expired: false });
  expect(formatResetCountdown("2026-01-01T15:19:00Z", now)).toEqual({ text: "4h 49m", expired: false });
  expect(formatResetCountdown("2026-01-01T11:00:00Z", now)).toEqual({ text: "30m", expired: false });
  expect(formatResetCountdown("2026-01-01T10:30:00Z", now)).toEqual({ text: "待确认恢复", expired: true });
});

it("隐藏零余额和未提供余额，保留正余额与额外消费", () => {
  expect(formatQuotaDetails({ ...base, balance: { amount: 0, unit: "credits" } }, { includePlan: true })).toBe("Pro");
  expect(formatQuotaDetails({ ...base, balance: undefined }, { includePlan: false })).toBe("");
  expect(formatQuotaDetails({ ...base, balance: { amount: 120, unit: "credits" } }, { includePlan: true })).toBe("Pro 余额 120 积分");
  expect(formatQuotaDetails({ ...base, extra_usage: { used: 22, limit: 50, unit: "USD" } }, { extraCount: 2 }))
    .toBe("额外消费 22 / 50 USD 另有 2 个账号");
});

it("切换语言后按当前语言描述额度，保留自定义窗口名称", async () => {
  await setLocale("en-US");
  try {
    expect(quotaWindowName("研发/seven_day")).toBe("研发 Weekly");
    expect(quotaWindowLabel("five_hour")).toBe("5h remaining");
    expect(quotaWindowAccessibleName("seven_day")).toBe("Weekly quota");
    expect(formatQuotaDetails({ ...base, balance: { amount: 120, unit: "credits" } })).toBe("Balance 120 credits");
  } finally {
    await setLocale("zh-CN");
  }
  expect(quotaWindowName("研发/seven_day")).toBe("研发 周");
});
