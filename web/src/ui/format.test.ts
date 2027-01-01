import { createElement, Fragment } from "react";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { setLocale } from "../i18n";
import { exactTokens, formatTokens, formatDateTime, formatShortDateTime, formatShortTime, statusTone, timestamp } from "./format";

describe("format", () => {
  it.each(["zh-CN", "en-US"] as const)("按十进制缩写 Token，保留完整读数 %s", async locale => {
    await setLocale(locale, false);
    try {
      for (const [value, expected] of [
        [0, "0"], [856, "856"], [999, "999"], [1_000, "1K"], [1_005, "1.01K"],
        [1_250, "1.25K"], [12_480, "12.48K"], [128_000, "128K"], [999_994, "999.99K"],
        [999_995, "1M"], [999_999, "1M"], [1_042_400, "1.04M"], [25_680_000, "25.68M"],
        [999_994_999, "999.99M"], [999_995_000, "1B"], [999_999_999, "1B"], [1_250_000_000, "1.25B"],
      ] as const) expect(formatTokens(value)).toBe(expected);
      expect(exactTokens(1_042_400)).toBe("1,042,400");
      expect(formatTokens(1_250, 1)).toBe("1.3K");
      expect(formatTokens(999_949, 1)).toBe("999.9K");
      expect(formatTokens(999_950, 1)).toBe("1M");
      expect(formatTokens(999_950_000, 1)).toBe("1B");
      for (const missing of [undefined, null, -1, 0.25, NaN, Infinity, Number.MAX_SAFE_INTEGER + 1]) {
        const unavailable = locale === "zh-CN" ? "暂不可用" : "Unavailable";
        expect(formatTokens(missing)).toBe(unavailable);
        expect(exactTokens(missing)).toBe(unavailable);
      }
    } finally {
      await setLocale("zh-CN", false);
    }
  });

  it("formats valid ISO timestamps and handles missing or invalid values", () => {
    const iso = "2026-12-17T03:32:19.321977Z";
    const full = formatDateTime(iso);
    expect(full).not.toContain("T");
    expect(full).not.toContain("Z");
    expect(full).toMatch(/\d{4}\/\d{2}\/\d{2}/);
    expect(formatShortTime(iso)).toMatch(/^\d{2}:\d{2}$/);
    expect(formatShortDateTime(iso)).toMatch(/^\d{2}\/\d{2}/);
    expect(formatDateTime(undefined)).toBe("未知");
    expect(formatDateTime("", "—")).toBe("—");
    expect(formatDateTime("not-a-date")).toBe("not-a-date");
  });

  it("filters Go zero-time in timestamp helper", () => {
    expect(timestamp(undefined)).toBeUndefined();
    expect(timestamp("")).toBeUndefined();
    const { rerender } = render(createElement(Fragment, null, timestamp("0001-01-01T00:00:00Z")));
    expect(screen.getByText("未检测")).toHaveClass("muted");
    rerender(createElement(Fragment, null, timestamp("2026-12-17T03:32:19Z")));
    expect(screen.getByText(formatDateTime("2026-12-17T03:32:19Z")).tagName).toBe("TIME");
  });

  it("maps operational states to semantic tones", () => {
    expect(statusTone("installed")).toBe("success");
    expect(statusTone("completed")).toBe("success");
    expect(statusTone("available")).toBe("success");
    expect(statusTone("passed")).toBe("success");
    expect(statusTone("reported")).toBe("success");
    expect(statusTone("running")).toBe("brand");
    expect(statusTone("queued")).toBe("brand");
    expect(statusTone("starting")).toBe("brand");
    expect(statusTone("paused")).toBe("warning");
    expect(statusTone("pause_requested")).toBe("warning");
    expect(statusTone("waiting_answer")).toBe("warning");
    expect(statusTone("partial")).toBe("warning");
    expect(statusTone("awaiting_review")).toBe("warning");
    expect(statusTone("uncertain")).toBe("warning");
    expect(statusTone("cancel_requested")).toBe("warning");
    expect(statusTone("logged_out")).toBe("warning");
    expect(statusTone("limited")).toBe("warning");
    expect(statusTone("unchecked")).toBe("warning");
    expect(statusTone("truncated")).toBe("warning");
    expect(statusTone("blocked")).toBe("danger");
    expect(statusTone("failed")).toBe("danger");
    expect(statusTone("missing")).toBe("danger");
    expect(statusTone("aborted")).toBe("danger");
    expect(statusTone("incompatible")).toBe("danger");
    expect(statusTone("failed_reconciled")).toBe("danger");
    expect(statusTone("aborted_after_crash")).toBe("danger");
    expect(statusTone("stopped")).toBe("neutral");
    expect(statusTone("cancelled")).toBe("neutral");
    expect(statusTone("exited")).toBe("neutral");
    expect(statusTone("not_started")).toBe("neutral");
    expect(statusTone("not_required")).toBe("neutral");
    expect(statusTone(undefined)).toBe("neutral");
    expect(statusTone("constructor")).toBe("neutral");
    expect(statusTone("toString")).toBe("neutral");
  });
});
