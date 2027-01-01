import { useState } from "react";
import type { ProviderStatus } from "../../api/types";
import { t } from "../../i18n/accounts";
import { Select } from "../../ui/Select";
import { availableModels, saveModel, storedModel, type ModelPreference } from "./defaultModel";

function key(item: ModelPreference) {
  return JSON.stringify([item.provider_id, item.model]);
}

export function DefaultModelSelect({ providers }: { providers: ProviderStatus[] }) {
  const [saved, setSaved] = useState(storedModel);
  const [failed, setFailed] = useState(false);
  const choices = availableModels(providers);
  const missing = saved && !choices.some(choice => key(choice) === key(saved));

  async function change(value: string) {
    const next = choices.find(choice => key(choice) === value);
    if (value && !next) return;
    try {
      await saveModel(next);
      setSaved(next);
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }

  return <section className="new-agent-model">
    <div className="account-heading">
      <h2>{t("默认模型")}</h2>
      <Select aria-label={t("默认模型")} value={saved ? key(saved) : ""} onChange={event => void change(event.target.value)}
        options={[
          { value: "", label: t("自动选择") },
          ...(missing ? [{ value: key(saved), label: t("原模型暂不可用"), disabled: true }] : []),
          ...choices.map(choice => ({ label: choice.label, value: key(choice) })),
        ]} />
    </div>
    <p>{t("只影响在此浏览器中新建的 Agent。已有 Agent、固定账号和当前任务保持不变。")}</p>
    {missing && <p role="status">{t("原模型暂不可用，新建时请重新选择。")}</p>}
    {failed && <p role="alert">{t("未能保存默认模型，已保留原选择。")}</p>}
  </section>;
}
