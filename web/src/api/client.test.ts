import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "./client";

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("检查策略携带请求键且不进入写入日志", async () => {
  const fetch = vi.fn(async () => {
    expect(pendingWrites()).toEqual([]);
    return new Response(JSON.stringify({ eligible: false, policy_revision: 5 }), { status: 200 });
  });
  vi.stubGlobal("fetch", fetch);
  const path = "/api/v1/projects/project/channels/channel/policy/preview?thread_id=topic";
  const options = { method: "POST", body: { operation: "workspace_write", member_id: "worker" } } as const;
  await expect(request(path, options)).resolves.toEqual({ eligible: false, policy_revision: 5 });
  expect(fetch).toHaveBeenCalledWith(path, expect.objectContaining({
    method: "POST", body: JSON.stringify(options.body),
    headers: expect.objectContaining({ "Idempotency-Key": expect.any(String) }),
  }));
  expect(pendingWrites()).toEqual([]);
});

it("策略检查断线后仍可重试且保存策略继续使用写入日志", async () => {
  const policy = "/api/v1/projects/project/channels/channel/policy";
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("offline")));
  await expect(request(policy + "/preview", { method: "POST" })).rejects.toThrow("无法连接服务。");
  expect(pendingWrites()).toEqual([]);
  await expect(request(policy, { method: "PUT", body: { enabled: true } })).rejects.toThrow("写入结果未知");
  expect(pendingWrites()).toEqual([expect.objectContaining({ path: policy, method: "PUT" })]);
});
