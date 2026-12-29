import { useId } from "react";
import type { ConnectionModel, ProviderStatus } from "../../api/types";
import { connectionModelRef } from "../ConnectionModelSelect";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Form } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Select, type SelectGroup, type SelectOption } from "../../ui/Select";
import { ProviderIcon } from "./ProviderIcon";
import { providerBrand } from "./providerBrands";
import { id, type Write } from "./shared";
import "./provider-connection.css";

export function configurationPath(provider: string) {
  return "/api/v1/providers/" + id(provider) + "/configuration";
}

export type ConnectionDraft = {
  selection: ConnectionModel | "manual" | undefined;
  fields: ConnectionModel;
};

export function ProviderConnection({ status, write, draft, onChange, unchecked }: {
  status: ProviderStatus; write: Write; draft?: ConnectionDraft; onChange: (draft?: ConnectionDraft) => void; unchecked?: boolean;
}) {
  const effectId = useId(), riskId = useId(), resetId = useId();
  const name = status.display_name || status.id;
  const path = configurationPath(status.id);
  const notice = write.path === path && write.feedback;
  const { selected_model: saved, default_model: standard, candidates: models = [] } = status.connection ?? {};
  const initial = connectionModelRef(saved);
  const selected = draft ? draft.selection : saved;
  const selection = selected === "manual" ? "manual" : connectionModelRef(selected);
  const picked = models.find(model => connectionModelRef(model) === selection);
  const manual = !models.length || (!!selection && !picked);
  const fields = manual && selected && selected !== "manual" ? selected :
    draft?.fields ?? saved ?? { provider: "", model: "" };
  const provider = manual ? fields.provider.trim() : picked?.provider;
  const model = manual ? fields.model.trim() : picked?.model;
  const automatic = models.length ? !manual && !picked : !saved && !fields.provider && !fields.model;
  const differs = provider !== (saved?.provider || "") || model !== (saved?.model || "");
  const changed = !!draft && (manual ? differs || !initial && !!models.length : selection !== initial);
  const disabled = write.busy && write.path === path;
  const setup = status.install === "missing" || status.install === "incompatible";
  const blocked = write.busy || (!automatic && (!provider || !model));
  const effect = automatic ? saved ? "清除指定模型，恢复自动" : "重检默认模型" : "保存指定模型";
  const local = models.filter(item => item.local_http);
  const localDefault = local.some(item => connectionModelRef(item) === connectionModelRef(standard));
  const risk = automatic ? localDefault && "默认模型使用本地 HTTP。" :
    local.some(item => item.provider === provider && item.model === model) ? "所选模型使用本地 HTTP。" :
    manual && local.length > 0 && "部分候选使用本地 HTTP，请核对手填模型的服务。";
  const resetRisk = saved && localDefault && !automatic;

  const grouped = new Map<string, typeof models>();
  for (const item of models) {
    const entries = grouped.get(item.provider) ?? [];
    entries.push(item);
    grouped.set(item.provider, entries);
  }
  const selectOptions: (SelectOption | SelectGroup)[] = [
    {
      value: "",
      label: standard ? `自动选择（${connectionModelRef(standard)}）` : "自动选择",
      icon: standard && providerBrand(`vendor:${standard.provider}`)
        ? <ProviderIcon identity={`vendor:${standard.provider}`} />
        : undefined,
    },
    ...Array.from(grouped, ([vendor, entries]): SelectGroup => ({
      label: vendor,
      options: entries.map(item => ({
        value: connectionModelRef(item),
        label: connectionModelRef(item),
        description: item.local_http ? "本地 HTTP" : undefined,
        icon: providerBrand(`vendor:${vendor}`)
          ? <ProviderIcon identity={`vendor:${vendor}`} />
          : undefined,
      })),
    })),
    { value: "manual", label: "手动填写" },
  ];

  function edit(next: ConnectionDraft) {
    onChange(next);
    if (notice) write.dismiss();
  }

  function select(value: string) {
    const next = value === "manual" ? "manual" : models.find(item => connectionModelRef(item) === value);
    edit({ selection: next, fields });
  }

  async function connect(choice?: ConnectionModel) {
    if (write.busy) return;
    const receipt = choice ? `已保存 ${name} 模型选择。` :
      saved ? `已恢复 ${name} 自动选择。` : `已请求重新检测 ${name} 默认模型。`;
    const result = await write.send<ConnectionModel>(path, "POST", choice || {}, {
      target: name, action: choice ? "保存指定模型" : saved ? "恢复自动选择" : "重检默认模型", receipt,
    });
    if (result) onChange();
  }

  return <div className="provider-connection" data-changed={changed}>
    <Form onSubmit={() => {
      if (blocked) return;
      if (automatic) return connect();
      if (provider && model) return connect({ provider, model });
    }}>
      {!!models.length && <label>
        <span>模型选择{changed && <small>未保存</small>}</span>
        <Select name="selection" aria-label="模型选择" disabled={disabled} value={manual ? "manual" : selection}
          options={selectOptions} onChange={event => select(event.currentTarget.value)} />
      </label>}
      {manual && <div className="connection-fields">
        <Input label={<span>厂商{!models.length && changed && <small>未保存</small>}</span>}
          name="provider" aria-label="厂商" required={!automatic} disabled={disabled} value={fields.provider}
          onChange={event => edit({ selection: "manual", fields: { ...fields, provider: event.currentTarget.value } })} />
        <Input label="模型 ID"
          name="model" required={!automatic} disabled={disabled} value={fields.model}
          onChange={event => edit({ selection: "manual", fields: { ...fields, model: event.currentTarget.value } })} />
      </div>}
      {(risk || resetRisk) && <AlertBanner id={riskId} size="sm" variant="warning"
        title={`${risk || ""}${resetRisk ? "恢复自动后，默认模型使用本地 HTTP。" : ""}`}>
        HTTP 会明文传输消息和凭据，请仅使用可信的服务和网络。平台无法验证服务进程身份。
      </AlertBanner>}
      <div className="connection-actions">
        <span id={effectId} className="sr-only">{effect}</span>
        {saved && <>
          <span id={resetId} className="sr-only">立即生效，清除指定模型</span>
          <Button type="button" variant="secondary" size="sm" disabled={write.busy}
            aria-describedby={localDefault ? `${resetId} ${riskId}` : resetId} onClick={() => void connect()}>
            恢复自动选择
          </Button>
        </>}
        <Button type="submit" variant="primary" size="sm" disabled={blocked}
          aria-describedby={risk ? `${effectId} ${riskId}` : effectId}>
          {setup ? "保存配置" : "检测并连接"}
        </Button>
      </div>
      {unchecked && !changed && (!notice || write.confirmed) ?
        <p className="connection-status" role="status">模型选择已保存，检测尚未完成。</p> : notice}
    </Form>
  </div>;
}
