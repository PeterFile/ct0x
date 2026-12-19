import { useState } from "react";
import type { MemberInput, ProviderModel, ProviderStatus } from "../../api/types";
import { ChoiceSelect } from "../ChoiceSelect";
import { piModelRef } from "../PiModelSelect";

const custom = "@custom";
export const levels = new Map(Object.entries({
  off: "关闭", none: "无", minimal: "最低", low: "低", medium: "中", high: "高", xhigh: "极高",
  max: "最高", ultra: "超高", persistent: "持续", auto: "自动",
}));

export function ModelFields({ provider, initial }: { provider?: ProviderStatus; initial?: MemberInput }) {
  const [model, setModel] = useState(initial?.model ?? "");
  const [level, setLevel] = useState(initial?.thinking_level ?? "");
  const [manual, setManual] = useState(false);
  const selected = manual ? custom : model;
  const pi = provider?.id === "pi" ? provider : undefined;
  const catalog: ProviderModel[] = provider?.models?.length ? provider.models :
    pi?.pi_models?.map(entry => ({ id: piModelRef(entry)! })) ?? [];
  const inherited = catalog.find(entry => entry.is_default)?.id ?? piModelRef(pi?.pi_resolved_model);
  const current = catalog.find(entry => entry.id === (model || inherited));
  const local = pi?.pi_models?.some(entry => entry.local_http && (manual || piModelRef(entry) === (model || inherited)));
  const choices = catalog.map(entry => ({
    value: entry.id, label: entry.name || entry.id, folded: entry.is_hidden, badge: entry.id === inherited,
    detail: entry.id === inherited ? "默认" : entry.name && entry.name.toLowerCase() !== entry.id.toLowerCase() ? entry.id : undefined,
  }));
  const strengths = current?.thinking_levels?.map(value => ({
    value, label: levels.get(value) ?? value, badge: value === current.default_thinking_level,
    detail: value === current.default_thinking_level ? "默认" : undefined,
  })) ?? [];

  return <>
    <ChoiceSelect label="模型" searchable foldedLabel="旧版模型" value={selected}
      options={[
        { value: "", label: inherited ? "沿用 Agent · " + inherited : "沿用 Agent 默认模型" },
        ...choices,
        ...(model && !current && !manual ? [{ value: model, label: model, detail: "已保存" }] : []),
        { value: custom, label: "自定义模型" },
      ]} onChange={value => {
        if (value === selected) return;
        setManual(value === custom);
        if (value !== custom) setModel(value);
        setLevel("");
      }} />
    {manual ? <label>模型 ID<input name="model" value={model} required onChange={event => {
      setModel(event.currentTarget.value);
      setLevel("");
    }} /></label> : <input type="hidden" name="model" value={model} />}
    {local && <p className="ui-callout" data-tone="warning">HTTP 会明文传输消息和凭据，请仅使用可信的服务和网络。平台核对配置和模型 ID，无法验证服务进程身份。</p>}
    <ChoiceSelect label="推理级别" name="thinking" value={level} disabled={!strengths.length && !level}
      options={[
        { value: "", label: "沿用默认" },
        ...strengths,
        ...(level && !strengths.some(item => item.value === level) ? [{ value: level, label: level, detail: "已保存" }] : []),
      ]} onChange={setLevel} />
  </>;
}
