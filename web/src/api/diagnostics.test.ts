import { afterEach, expect, it, vi } from "vitest";

const key = "aw:v1:diagnostics";

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
  vi.resetModules();
  sessionStorage.clear();
});

it("重开时只保留已知事件和有效时间，记录与导出均排除私密内容", async () => {
  vi.useFakeTimers();
  const at = Date.now();
  const secret = "sk-fake-never-export";
  sessionStorage.setItem(key, JSON.stringify([
    { event: "write.pending", at, token: secret, body: "私聊原文", file: "文件正文" },
    { event: secret, at }, { event: "write.confirmed", at: at + 1 }, null,
    { event: "write.failed", at: String(at) }, { event: "execution.failed", at: at - 86_400_000 },
  ]));
  const { diagnosticReport, recordDiagnostic } = await import("./diagnostics");
  expect(JSON.parse(diagnosticReport())).toEqual([{ event: "write.pending", at }]);
  Reflect.apply(recordDiagnostic, undefined, [secret]);
  recordDiagnostic("files.changed");
  const expected = [{ event: "write.pending", at }, { event: "files.changed", at }];
  expect(JSON.parse(diagnosticReport())).toEqual(expected);
  expect(JSON.parse(sessionStorage.getItem(key)!)).toEqual(expected);
});

it("保留最新 100 条，24 小时后自动清理，不影响未确认请求", async () => {
  vi.useFakeTimers();
  sessionStorage.setItem(key, "broken");
  localStorage.setItem("aw:v1:writes", "未确认");
  const { diagnosticReport, recordDiagnostic } = await import("./diagnostics");
  recordDiagnostic("execution.unknown");
  for (let i = 0; i < 100; i++) recordDiagnostic("write.pending");
  expect(JSON.parse(diagnosticReport())).toHaveLength(100);
  expect(diagnosticReport()).not.toContain("execution.unknown");
  vi.advanceTimersByTime(86_400_000);
  expect(sessionStorage.getItem(key)).toBeNull();
  expect(JSON.parse(diagnosticReport())).toEqual([]);
  expect(localStorage.getItem("aw:v1:writes")).toBe("未确认");
  localStorage.removeItem("aw:v1:writes");
});

it("浏览器禁止存储时只记录在内存", async () => {
  vi.useFakeTimers();
  const deny = () => { throw new Error("private error"); };
  vi.spyOn(Storage.prototype, "getItem").mockImplementation(deny);
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(deny);
  const { diagnosticReport, recordDiagnostic } = await import("./diagnostics");
  recordDiagnostic("write.unreadable");
  expect(JSON.parse(diagnosticReport())).toEqual([{ event: "write.unreadable", at: Date.now() }]);
});
