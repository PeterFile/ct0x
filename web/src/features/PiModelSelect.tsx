import { useState, type ReactNode } from "react";
import type { PiModel, ProviderStatus } from "../api/types";

export function piModelRef(model?: PiModel) {
  return model && `${model.provider}/${model.model}`;
}

export function PiModelSelect({ models, initial, label, automatic, inherited, name, disabled, children }: {
  models?: ProviderStatus["pi_models"]; inherited?: string; initial?: string; label: string; automatic: string; name: string; disabled?: boolean; children: ReactNode;
}) {
  const [draft, setDraft] = useState<string>();
  if (!models?.length) return <>{children}</>;
  const selected = draft ?? initial ?? "";
  const groups = new Map<string, PiModel[]>();
  for (const model of models) {
    const entries = groups.get(model.provider) ?? [];
    entries.push(model);
    groups.set(model.provider, entries);
  }
  const manual = selected !== "" && !models.some(model => piModelRef(model) === selected);
  const local = models.some(model => model.local_http && (manual || piModelRef(model) === (selected || inherited)));
  return <>
    <label>{label}
      <select name={manual ? undefined : name} disabled={disabled} value={manual ? "manual" : selected}
        onChange={event => setDraft(event.currentTarget.value)}>
        <option value="">{automatic}</option>
        {Array.from(groups, ([provider, entries]) => <optgroup key={provider} label={`Pi · ${provider}`}>
          {entries.map(model => <option key={model.model} value={piModelRef(model)}>{piModelRef(model)}</option>)}
        </optgroup>)}
        <option value="manual">手动填写</option>
      </select>
    </label>
    {manual && children}
    {local && <p className="ui-callout" data-tone="warning">HTTP 会明文传输消息和凭据，请仅使用可信的服务和网络。平台核对配置和模型 ID，无法验证服务进程身份。</p>}
  </>;
}
