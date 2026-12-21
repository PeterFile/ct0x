import type { RunChanges } from "../../api/types";

export function ChangeLinks({ run, onLocate }: { run: RunChanges; onLocate?: (id: string) => void }) {
  const { reply_message_id: reply, trigger_message_id: trigger } = run;
  if (!onLocate || (!reply && !trigger)) return null;
  const pair = !!reply && !!trigger;
  return <div className="change-locations">
    {pair && <span aria-hidden="true">定位</span>}
    {reply && <button type="button" className="button-link" aria-label="定位成员消息"
      onClick={() => onLocate(reply)}>{pair ? "成员消息" : "定位成员消息"}</button>}
    {trigger && <button type="button" className="button-link" aria-label="定位触发消息"
      onClick={() => onLocate(trigger)}>{pair ? "触发消息" : "定位触发消息"}</button>}
  </div>;
}
