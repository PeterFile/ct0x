import { readLocal, removeLocal, writeLocal } from "../../api/client";
import type { ProviderStatus } from "../../api/types";
import { connectionCandidates, connectionModelRef } from "../ConnectionModelSelect";

export type ModelPreference = { provider_id: string; model: string };
const key = "aw:v1:default-model";

export function availableModels(providers: ProviderStatus[]) {
  return providers.flatMap(provider => {
    if (provider.install !== "installed" || provider.transport === "pty" && !provider.pty_agent ||
        provider.account === "logged_out" || provider.connectivity === "unavailable" ||
        provider.connectivity === "limited" || provider.native_execution?.ready === false) return [];
    const models = provider.models?.length ? provider.models.filter(model => !model.is_hidden) :
      connectionCandidates(provider).map(item => ({ id: connectionModelRef(item), name: item.model }));
    return models.map(model => ({
      provider_id: provider.id, model: model.id,
      label: [provider.display_name, model.name || model.id].filter(Boolean).join(" · "),
    }));
  });
}

export function storedModel() {
  const value = readLocal<ModelPreference | undefined>(key, undefined);
  if (typeof value?.provider_id === "string" && typeof value.model === "string") return value;
}

export function saveModel(value?: ModelPreference) {
  if (!value) return removeLocal(key);
  return writeLocal(key, { provider_id: value.provider_id, model: value.model });
}

export function newAgentModel(providers: ProviderStatus[]): ModelPreference | undefined {
  const saved = storedModel();
  if (saved && availableModels(providers).some(item => item.provider_id === saved.provider_id && item.model === saved.model)) {
    return { provider_id: saved.provider_id, model: saved.model };
  }
}
