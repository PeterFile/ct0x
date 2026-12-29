import { afterEach, expect, it } from "vitest";
import { setLocale } from "../../i18n";
import { projectReplayMetrics, runTrace } from "./trace";

afterEach(async () => { await setLocale("zh-CN"); });

it("切换语言时保留追踪中的原始文件名、未确认状态和回放费用类型", async () => {
  const start = "2026-12-24T08:15:00Z";
  const finish = "2026-12-24T08:15:02Z";
  const process = { pid: 1, pgid: 1, boot_id: "b", started_at: start };
  const run = {
    project_id: "p", id: "r", session_id: "s", member_id: "m", delivery_id: "d", wakeup_id: "w",
    trust: "trusted_local" as const, process, state: "succeeded" as const, skills: [], created_at: start, updated_at: finish,
    receipt: {
      state: "succeeded" as const, process, finished_at: finish,
      tools: [{ kind: "read" as const, state: "running" as const, uncertain: true, index: 0,
        summary: "名单.csv", started_at: start, finished_at: finish }],
      accounting: { complete: true, cost: { amount: "0.024", basis: "cli_estimate" as const, currency: "USD" } },
    },
  };
  const trace = runTrace(run);
  expect(trace.rows[0].name).toBe("读取文件 名单.csv");
  await setLocale("en-US");
  const current = runTrace(run);
  expect(current.rows[0]).toMatchObject({ name: "Read file 名单.csv", badge: "Needs verification", tone: "warning" });
  expect(current.time).toBe("2 s");
  expect(projectReplayMetrics(trace, 1000, 2000, [], false).costs).toEqual(["Estimated $0.012"]);
});
