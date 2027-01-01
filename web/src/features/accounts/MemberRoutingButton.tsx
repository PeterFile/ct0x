import { useState } from "react";
import { createPortal } from "react-dom";
import { accountsPath, type ProviderAccount } from "../../api/accounts";
import { request } from "../../api/client";
import type { RoutingPolicy } from "../../api/routing";
import type { ProviderStatus } from "../../api/types";
import { t } from "../../i18n/accounts";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { Data } from "../../ui/ReadState";
import { useRead, useWrite } from "../operations/shared";
import { RoutingSettings } from "./RoutingSettings";
import "./accounts.css";

export function MemberRoutingButton({ owner, providers }: { owner: string; providers: ProviderStatus[] }) {
  const [trigger, setTrigger] = useState<HTMLButtonElement>();
  return <>
    <Button type="button" variant="link" onClick={event => setTrigger(event.currentTarget)}>{t("成员自动切换")}</Button>
    {trigger && createPortal(<MemberRoutingDialog owner={owner} providers={providers} trigger={trigger}
      close={() => setTrigger(undefined)} />, document.body)}
  </>;
}

function MemberRoutingDialog({ owner, providers, trigger, close }: {
  owner: string; providers: ProviderStatus[]; trigger: HTMLButtonElement; close: () => void;
}) {
  const { onDismiss, ...layer } = useDialogExit(close);
  const [revision, setRevision] = useState(0);
  const [draft, setDraft] = useState<RoutingPolicy>();
  const context = { revision, request, members: [] };
  const accounts = useRead<ProviderAccount[]>(context, accountsPath);
  const write = useWrite(request, () => setRevision(n => n + 1));
  return <Dialog {...layer} trigger={trigger} title={t("成员自动切换")} busy={write.busy}
    onDismiss={() => draft ? setDraft(undefined) : onDismiss()}>
    <Data {...accounts} label={t("账号列表")} skeleton="rows">
      <RoutingSettings context={context} write={write} providers={providers} accounts={accounts.data ?? []}
        owner={owner} draft={draft} onDraftChange={setDraft} />
    </Data>
    {write.feedback}
  </Dialog>;
}
