import type { ConnectionModel, ProviderStatus } from "../api/types";
import { Select } from "../ui/Select";

export function connectionCandidates(status?: ProviderStatus) {
  return status?.capabilities?.connection_config ? status.connection?.candidates ?? [] : [];
}

export function connectionModelRef(model?: ConnectionModel) {
  return model ? `${model.provider}/${model.model}` : "";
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
    <span>{name} 模型选择{changed && <small>未保存</small>}</span>
    <Select name="selection" aria-label={name + " 模型选择"} disabled={disabled} value={selection}
      onChange={event => onSelect(event.currentTarget.value)}>
      <option value="">自动选择 沿用 {name} 默认模型</option>
      {Array.from(groups, ([provider, entries]) => <optgroup key={provider} label={`${name} ${provider}`}>
        {entries.map(model => <option key={model.model} value={connectionModelRef(model)}>{connectionModelRef(model)}</option>)}
      </optgroup>)}
      <option value="manual">手动填写</option>
    </Select>
  </label>;
}
