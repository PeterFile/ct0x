import { afterEach, expect, it } from "vitest";
import { providerStatus } from "../../test/provider";
import { newAgentModel, saveModel } from "./defaultModel";

afterEach(() => localStorage.clear());

it("只对可用的明确模型组合应用新建偏好，临时失效保留原选择", async () => {
  const provider = { ...providerStatus, install: "installed" as const, models: [{ id: "small" }] };
  const choice = { provider_id: provider.id, model: "small" };
  expect(newAgentModel([provider])).toBeUndefined();
  await saveModel(choice);
  expect(newAgentModel([{ ...provider, id: "other" }])).toBeUndefined();
  expect(newAgentModel([{ ...provider, models: [{ id: "small", is_hidden: true }] }])).toBeUndefined();
  expect(newAgentModel([{ ...provider, account: "logged_out" }])).toBeUndefined();
  expect(newAgentModel([{ ...provider, connectivity: "limited" }])).toBeUndefined();
  expect(newAgentModel([{ ...provider, install: "missing" }])).toBeUndefined();
  expect(newAgentModel([provider])).toEqual(choice);
  await saveModel();
  expect(newAgentModel([provider])).toBeUndefined();
});
