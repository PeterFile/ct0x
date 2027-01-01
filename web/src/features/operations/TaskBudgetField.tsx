import { isClient } from "../../api/clientState";
import { t } from "../../i18n/tasks";
import { Input } from "../../ui/Input";

export function taskBudgetUSD(value?: string) {
  const amount = value?.trim();
  if (!amount) return undefined;
  const budget = Number(amount);
  if (!/^(?:\d+(?:\.\d{0,6})?|\.\d{1,6})$/.test(amount) || !budget || budget > 1_000_000) return null;
  return budget;
}

export function TaskBudgetField({ value, disabled, onChange }: {
  value?: string; disabled: boolean; onChange: (value?: string) => void;
}) {
  if (isClient) return null;
  const budget = taskBudgetUSD(value);
  return <Input name="budgetUSD" inputMode="decimal" label={t("任务消费上限（美元，可选）")}
    disabled={disabled} value={value ?? ""} onValueChange={amount => onChange(amount || undefined)}
    error={budget === null ? t("请输入大于 0 且不超过 100 万的金额，最多 6 位小数。") : undefined}
    hint={budget ? t("从首轮起按预计费用预留。按量模型缺少单价或预算不足时无法启动，实际费用可能超过上限。") : undefined} />;
}
