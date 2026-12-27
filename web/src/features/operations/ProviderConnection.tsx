import { useId } from "react";
import type { ConnectionModel, ProviderStatus } from "../../api/types";
import { ConnectionModelSelect, connectionModelRef } from "../ConnectionModelSelect";
import { Button } from "../../ui/Button";
import { Form } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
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
  const setup = status.install === "missing" ? "运行前请先安装程序。" :
    status.install === "incompatible" ? "运行前请更换为兼容版本。" : "";
  const blocked = write.busy || (!automatic && (!provider || !model));
  const effect = automatic ? saved ? "清除指定模型，恢复自动" : "重检默认模型" : "保存指定模型";
  const local = models.filter(item => item.local_http);
  const localDefault = local.some(item => connectionModelRef(item) === connectionModelRef(standard));
  const risk = automatic ? localDefault && "默认模型使用本地 HTTP。" :
    local.some(item => item.provider === provider && item.model === model) ? "所选模型使用本地 HTTP。" :
    manual && local.length > 0 && "部分候选使用本地 HTTP，请核对手填模型的服务。";
  const resetRisk = saved && localDefault && !automatic;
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
      {standard && <dl><dt>{name} 默认模型</dt><dd>{connectionModelRef(standard)}</dd></dl>}
      {!!models.length && <ConnectionModelSelect name={name} models={models} selection={manual ? "manual" : selection}
        onSelect={select} disabled={disabled} changed={changed} />}
      {manual && <div className="connection-fields">
        <Input label={<span>{name} 厂商{!models.length && changed && <small>未保存</small>}</span>}
          name="provider" aria-label={name + " 厂商"} required={!automatic} disabled={disabled} value={fields.provider}
          onChange={event => edit({ selection: "manual", fields: { ...fields, provider: event.currentTarget.value } })} />
        <Input label={name + " 模型 ID"}
          name="model" required={!automatic} disabled={disabled} value={fields.model}
          onChange={event => edit({ selection: "manual", fields: { ...fields, model: event.currentTarget.value } })} />
      </div>}
      {(risk || resetRisk) && <p id={riskId} className="connection-risk">{risk}{resetRisk && "恢复自动后，默认模型使用本地 HTTP。"}HTTP 会明文传输消息和凭据，请仅使用可信的服务和网络。平台无法验证服务进程身份。</p>}
      <p className="connection-limit">{setup}本地检测只核对配置。
        {status.capabilities.machine_model ? "模型响应与后台选人分别在实际使用后核验。" : "模型是否响应需在实际运行后核验。"}
      </p>
      <div className="connection-actions">
        <span id={effectId}>{effect}</span>
        <Button type="submit" variant="primary" shape="rounded" disabled={blocked}
          aria-describedby={risk ? effectId + " " + riskId : effectId}>
          {setup ? `保存 ${name} 配置` : `检测并连接 ${name}`}
        </Button>
      </div>
      {unchecked && !changed && (!notice || write.confirmed) ?
        <p className="connection-limit" role="status">{name} 模型选择已保存，检测尚未完成。</p> : notice}
      {saved && <div className="connection-actions connection-reset">
        <span id={resetId}>立即生效，清除指定模型</span>
        <Button type="button" variant="secondary" disabled={write.busy}
          aria-describedby={localDefault ? resetId + " " + riskId : resetId} onClick={() => void connect()}>恢复自动选择</Button>
      </div>}
    </Form>
  </div>;
}
