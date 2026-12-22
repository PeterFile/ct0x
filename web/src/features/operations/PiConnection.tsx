import { useId, type ReactNode } from "react";
import type { PiModel, ProviderStatus } from "../../api/types";
import { PiModelSelect, piModelRef } from "../PiModelSelect";
import { Form, type Write } from "./shared";
import "./pi-connection.css";

export const piPath = "/api/v1/providers/pi/connection";

export type PiDraft = {
  selection: PiModel | "manual" | undefined;
  fields: PiModel;
};

export function PiConnection({ status, write, draft, onChange, notice }: {
  status: ProviderStatus; write: Write; draft?: PiDraft; onChange: (draft?: PiDraft) => void; notice: ReactNode;
}) {
  const effectId = useId(), riskId = useId(), resetId = useId();
  const { pi_model: saved, pi_default_model: standard, pi_models: models = [] } = status;
  const initial = piModelRef(saved) || "";
  const selected = draft ? draft.selection : saved;
  const selection = selected === "manual" ? "manual" : piModelRef(selected) ?? "";
  const picked = models.find(model => piModelRef(model) === selection);
  const manual = !models.length || (!!selection && !picked);
  const fields = manual && selected && selected !== "manual" ? selected :
    draft?.fields ?? saved ?? { provider: "", model: "" };
  const provider = manual ? fields.provider.trim() : picked?.provider;
  const model = manual ? fields.model.trim() : picked?.model;
  const automatic = !manual && !picked;
  const differs = provider !== (saved?.provider || "") || model !== (saved?.model || "");
  const changed = !!draft && (manual ? differs || !initial && !!models.length : selection !== initial);
  const disabled = write.busy || status.install !== "installed";
  const blocked = disabled || (!automatic && (!provider || !model));
  const effect = automatic ? saved ? "清除指定模型，恢复自动" : "重检默认模型" : "保存指定模型";
  const local = models.filter(item => item.local_http);
  const localDefault = local.some(item => piModelRef(item) === piModelRef(standard));
  const risk = automatic ? localDefault && "默认模型使用本地 HTTP。" :
    local.some(item => item.provider === provider && item.model === model) ? "所选模型使用本地 HTTP。" :
    manual && local.length > 0 && "部分候选使用本地 HTTP，请核对手填模型的服务。";
  const resetRisk = saved && localDefault && !automatic;
  function edit(next: PiDraft) {
    onChange(next);
    if (notice) write.dismiss();
  }

  function select(value: string) {
    const next = value === "manual" ? "manual" : models.find(item => piModelRef(item) === value);
    edit({ selection: next, fields });
  }

  async function connect(choice?: PiModel) {
    if (write.busy) return;
    const receipt = choice ? "已保存 Pi 模型选择。请查看账户状态。" :
      saved ? "已恢复 Pi 自动选择。" : "已提交默认模型重检，请查看账户状态。";
    const result = await write.send<PiModel>(piPath, "POST", choice || {}, {
      target: "Pi", action: choice ? "保存指定模型" : saved ? "恢复自动选择" : "重检默认模型", receipt,
    });
    if (result) onChange();
  }

  return <div className="pi-connection" data-changed={changed}>
    <Form onSubmit={() => {
      if (blocked) return;
      if (automatic) return connect();
      if (provider && model) return connect({ provider, model });
    }}>
      {standard && <dl><dt>Pi 默认模型</dt><dd>{piModelRef(standard)}</dd></dl>}
      {!!models.length && <PiModelSelect models={models} selection={manual ? "manual" : selection}
        onSelect={select} disabled={disabled} changed={changed} />}
      {manual && <div className="pi-fields">
        <label><span>Pi 厂商{!models.length && changed && <small>未提交</small>}</span>
          <input name="provider" aria-label="Pi 厂商" required disabled={disabled} value={fields.provider}
            onChange={event => edit({ selection: "manual", fields: { ...fields, provider: event.currentTarget.value } })} />
        </label>
        <label>Pi 模型 ID
          <input name="model" required disabled={disabled} value={fields.model}
            onChange={event => edit({ selection: "manual", fields: { ...fields, model: event.currentTarget.value } })} />
        </label>
      </div>}
      {(risk || resetRisk) && <p id={riskId} className="pi-risk">{risk}{resetRisk && "恢复自动后，默认模型使用本地 HTTP。"}HTTP 会明文传输消息和凭据，请仅使用可信的服务和网络。平台无法验证服务进程身份。</p>}
      <p className="pi-limit">检测只核对本地配置和账户。模型响应与后台选人分别在实际使用后核验。</p>
      <div className="pi-actions">
        <span id={effectId}>{effect}</span>
        <button type="submit" className="primary" disabled={blocked}
          aria-describedby={risk ? effectId + " " + riskId : effectId}>检测并连接 Pi</button>
      </div>
      {notice}
      {saved && <div className="pi-actions pi-reset">
        <span id={resetId}>立即提交，清除指定模型</span>
        <button type="button" className="button-secondary" disabled={write.busy}
          aria-describedby={localDefault ? resetId + " " + riskId : resetId} onClick={() => void connect()}>恢复自动选择</button>
      </div>}
    </Form>
  </div>;
}
