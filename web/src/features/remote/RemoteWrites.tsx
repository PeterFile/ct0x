import { t } from "../../i18n/remote";
import { useEffect, useState, useSyncExternalStore } from "react";
import { checkRemoteWrite, subscribeJournal, unconfirmedWrites } from "../../api/client";
import { branchesPath } from "../../api/directChats";
import { Button } from "../../ui/Button";
import { clearSentDraft } from "../chat/draft";

export function RemoteWrites({ online, teamHostID }: { online: boolean; teamHostID?: string }) {
  const count = useSyncExternalStore(subscribeJournal, () => unconfirmedWrites().length);
  const [retry, setRetry] = useState(0);
  const [checking, setChecking] = useState(false);

  useEffect(() => {
    setChecking(false);
    if (!online) return;
    const controller = new AbortController();
    const { signal } = controller;
    const checked = new Set<string>();
    let running = 0;
    function check() {
      for (const write of unconfirmedWrites()) {
        if (checked.has(write.key)) continue;
        if ((write.path === branchesPath || write.path.endsWith("/primary-chat")) &&
          (write.body as { team_host_id?: string } | undefined)?.team_host_id !== teamHostID) continue;
        checked.add(write.key);
        running++;
        setChecking(true);
        checkRemoteWrite(write, signal).then(result => {
          if (signal.aborted || result === undefined) return;
          if (write.path.endsWith("/messages")) clearSentDraft(write.path, write.body);
          window.dispatchEvent(new CustomEvent("aw:remote-confirmed", { detail: { write, result } }));
        }).catch(() => {}).finally(() => {
          if (!--running && !signal.aborted) setChecking(false);
        });
      }
    }
    const unsubscribe = subscribeJournal(check);
    check();
    return () => { unsubscribe(); controller.abort(); };
  }, [online, retry, teamHostID]);

  if (!count) return null;
  return <div className="client-writes">
    <span role="status">{t("{0} 笔写入待确认", count)}</span>
    <Button variant="link" disabled={!online || checking} onClick={() => setRetry(n => n + 1)}>
      {online && checking ? t("正在核对…") : t("核对结果")}
    </Button>
  </div>;
}
