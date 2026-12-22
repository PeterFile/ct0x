import type { PiModel } from "../api/types";

export function piModelRef(model?: PiModel) {
  return model && `${model.provider}/${model.model}`;
}

export function PiModelSelect({ models, selection, onSelect, disabled, changed }: {
  models: PiModel[]; selection: string; onSelect: (value: string) => void; disabled: boolean; changed: boolean;
}) {
  const groups = new Map<string, PiModel[]>();
  for (const model of models) {
    const entries = groups.get(model.provider) ?? [];
    entries.push(model);
    groups.set(model.provider, entries);
  }
  return <label>
    <span>Pi 模型选择{changed && <small>未提交</small>}</span>
    <select name="selection" aria-label="Pi 模型选择" disabled={disabled} value={selection}
      onChange={event => onSelect(event.currentTarget.value)}>
      <option value="">自动选择 · 沿用 Pi 默认模型</option>
      {Array.from(groups, ([provider, entries]) => <optgroup key={provider} label={`Pi · ${provider}`}>
        {entries.map(model => <option key={model.model} value={piModelRef(model)}>{piModelRef(model)}</option>)}
      </optgroup>)}
      <option value="manual">手动填写</option>
    </select>
  </label>;
}
