import { useRef, useState } from "react";
import type { BudgetScope } from "../../api/budgets";
import { request, type ApiRequest } from "../../api/client";
import { t } from "../../i18n/accounts";
import { Button } from "../../ui/Button";
import { deferredDialog } from "../../ui/deferredView";

export type BoundBudget = {
  scope: Exclude<BudgetScope, "workspace">;
  target_id: string;
  target_name: string;
};

type Props = {
  target: BoundBudget;
  trigger: HTMLElement | null;
  request: ApiRequest;
  onClose: () => void;
};

export const BudgetDialog = deferredDialog<Props>(() => t("设置消费上限"),
  () => import("./Budgets").then(module => ({ default: module.BoundBudgetDialog })));

export function BudgetAction({ target, disabled }: { target: BoundBudget; disabled?: boolean }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return <>
    <Button ref={trigger} variant="secondary" size="sm" disabled={disabled} onClick={() => setOpen(true)}>{t("设置消费上限")}</Button>
    {open && <BudgetDialog key={target.target_id} target={target} trigger={trigger.current} request={request} onClose={() => setOpen(false)} />}
  </>;
}
