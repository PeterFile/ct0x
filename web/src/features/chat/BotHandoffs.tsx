import { useReducer, useState } from "react";
import { api, errorText, request } from "../../api/client";
import { directPath, validId } from "../../api/directChats";
import { useQuery } from "../../api/queries";
import type { BotMessagingSettings, HandoffPreview, HandoffReceipt } from "../../api/types";
import { t } from "../../i18n/chat";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Switch } from "../../ui/Switch";

export function BotMessaging({ revision }: { revision: number }) {
  const [tick, reload] = useReducer(n => n + 1, 0);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const path = api + "/me/bot-messaging";
  const settings = useQuery<BotMessagingSettings>(path, revision + tick);
  const current = settings.data;

  async function update(enabled: boolean) {
    if (busy || !current || settings.error || settings.revision !== revision + tick) return;
    setBusy(true);
    setFailure("");
    try {
      const next = await request<BotMessagingSettings>(path, { method: "PUT", body: { enabled, version: current.version } });
      if (next.enabled !== enabled || next.version !== current.version + 1) setFailure(t("设置回执不符，请重新核对。"));
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
      reload();
    }
  }

  return <div className="ws-stack">
    {(settings.error || failure) && <AlertBanner variant="danger" title={settings.error || failure}
      action={{ label: t("重新读取"), onClick: () => { setFailure(""); reload(); } }} />}
    {current ? <Switch side="left" checked={current.enabled} disabled={busy || !!settings.error || settings.revision !== revision + tick}
      label={t("Bot 间互发消息")} onCheckedChange={update}
      description={t("关闭后，Bot 不能再接收新的私下交接，原交接也不会继续回传结果。")} /> :
      !settings.error && <p role="status">{t("正在读取协作设置…")}</p>}
    <Disclosure label={t("在私聊中交接")}>
      <p>{t("输入「发给小圆：请核对这份名单」或「@小圆：请核对这份名单」。请在完整的 Bot 名称后加冒号。只交接指定的文字，结果会回到原私聊。")}</p>
      <p>{t("你可以对单个 Bot 说「不要私下联系其他 Bot，先问我」「禁止联系其他 Bot」或「允许联系其他 Bot」。")}</p>
    </Disclosure>
  </div>;
}

export function HandoffApproval({ chat, item, fresh, refresh }: {
  chat: string; item: HandoffPreview; fresh: boolean; refresh: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [resolved, setResolved] = useState(false);
  const blocked = item.blocked || item.recipient_changed;

  async function decide(action: "confirm" | "dismiss") {
    if (busy || !fresh || !validId(item.id) || !validId(chat) || action === "confirm" && blocked) return;
    setBusy(true);
    setFailure("");
    try {
      const path = directPath(chat) + "/handoffs/" + item.id;
      const receipt = await request<HandoffReceipt>(path, { method: "POST", body: { action } });
      if (receipt.id !== item.id || receipt.state !== (action === "confirm" ? "sent" : "dismissed")) {
        setFailure(t("交接回执不符，请核对原消息。"));
      } else {
        setResolved(true);
      }
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
      refresh();
    }
  }

  if (resolved) return null;
  return <div className="handoff-approval" role="group" aria-label={t("确认交接")}>
    {blocked ? <AlertBanner size="sm" variant="danger" title={item.recipient_changed
      ? t("无法核实交接内容、收件人或当前权限，未发送。请取消后重新核对。") : t("交接含有敏感内容，已隐藏。请取消后重新填写。")} /> : <>
      <strong>{t("发送给 {0}？", item.recipient_name)}</strong>
      <p>{item.content}</p>
    </>}
    {failure && <AlertBanner size="sm" variant="danger" title={failure} />}
    <div>
      <Button size="sm" variant="secondary" disabled={busy || !fresh} onClick={() => void decide("dismiss")}>{t("取消交接")}</Button>
      {!blocked && <Button size="sm" disabled={busy || !fresh} onClick={() => void decide("confirm")}>{t("仅这一次")}</Button>}
    </div>
  </div>;
}
