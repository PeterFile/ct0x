import { t } from "../i18n/accounts";
import type { ConnectionModel, ProviderStatus } from "../api/types";
import { Select } from "../ui/Select";

export function connectionCandidates(status?: ProviderStatus) {
  return status?.capabilities?.connection_config ? status.connection?.candidates ?? [] : [];
}

export function connectionModelRef(model?: ConnectionModel) {
  return model ? `${model.provider}/${model.model}` : "";
}

export function inheritedModel(status?: ProviderStatus) {
  const models = status?.models ?? [];
  const resolved = connectionModelRef(status?.connection?.resolved_model);
  if (!models.length) return resolved;
  const matches = models.filter(model => model.is_default || model.id === resolved);
  if (matches.length !== 1) return "";
  const [model] = matches;
  return model.is_hidden || (resolved && resolved !== model.id) ? "" : model.id;
}

export function ConnectionModelSelect({ name, models, selection, onSelect, disabled, changed }: {
  name: string; models: ConnectionModel[]; selection: string; onSelect: (value: string) => void; disabled: boolean; changed: boolean;
}) {
  const groups = new Map<string, ConnectionModel[]>();
  for (const model of models) {
    const entries = groups.get(model.provider) ?? [];
    entries.push(model);
    groups.set(model.provider, entries);
  }
  return <label>
    <span>{t("{0} 模型选择", name)}{changed && <small>{t("未保存")}</small>}</span>
    <Select name="selection" aria-label={t("{0} 模型选择", name)} disabled={disabled} value={selection}
      onChange={event => onSelect(event.currentTarget.value)}>
      <option value="">{t("自动选择 沿用 {0} 默认模型", name)}</option>
      {Array.from(groups, ([provider, entries]) => <optgroup key={provider} label={`${name} ${provider}`}>
        {entries.map(model => <option key={model.model} value={connectionModelRef(model)}>{connectionModelRef(model)}</option>)}
      </optgroup>)}
      <option value="manual">{t("手动填写")}</option>
    </Select>
  </label>;
}
