import { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ApiError, request } from "../../api/client";
import { isClient } from "../../api/clientState";
import { confirmedDirectWrite, directPath } from "../../api/directChats";
import type { DirectChat, MessageResult } from "../../api/types";
import { useLocale } from "../../i18n";
import { browserReason, t } from "../../i18n/browser";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { Textarea } from "../../ui/Textarea";

type Device = { running: boolean; model?: string; reason?: string; target?: string };
type Action = "status" | "start" | "stop" | "revoke";

function useBrowser(chatId?: string) {
  useLocale();
  const [device, setDevice] = useState<Device>();
  const [pending, setPending] = useState<Action>();
  const [revoked, setRevoked] = useState(false);
  const current = useRef<AbortController | undefined>(undefined);
  const change = useCallback(async (action: Action) => {
    if (isClient) return;
    current.current?.abort();
    const controller = new AbortController();
    current.current = controller;
    setPending(action);
    setRevoked(false);
    try {
      const result = await request<Device>("/api/v1/me/browser-device", {
        method: "POST", signal: controller.signal, body: { action, chat_id: chatId },
      });
      if (controller.signal.aborted) return;
      if (typeof result?.running !== "boolean") throw Error();
      setDevice(result);
      setRevoked(action === "revoke");
    } catch (error) {
      if (controller.signal.aborted) return;
      setDevice({ running: false, reason: error instanceof ApiError && error.status ? error.message : "无法核对专用浏览器，请在本机重新检查。" });
    } finally {
      if (!controller.signal.aborted) setPending(undefined);
    }
  }, [chatId]);
  useEffect(() => {
    void change("status");
    return () => current.current?.abort();
  }, [change]);
  const reason = isClient ? t("仅在个人主机上可用。") : device?.reason && browserReason(device.reason);
  return { device, reason, pending, revoked, change };
}

export function BrowserSettings() {
  const { device, reason, pending, revoked, change } = useBrowser();
  return <section className="settings-language" aria-label={t("专用浏览器")}>
    <div>
      <h2>{t("专用浏览器")}</h2>
      <p>{t("在专用窗口登录一次。每次只向当前私聊的 Bot 分享你确认的选区。停止后清除本次登录。")}</p>
      {reason ? <p role="alert">{reason}</p> : <p role="status">{pending ? t("正在核对设备…") :
        revoked ? t("已撤销待发送的分享，登录仍保留。已发送的内容无法撤回。") : device?.running ? t("已启动") : t("已停止")}</p>}
    </div>
    <div className="flex flex-wrap gap-2">
      {!isClient && (device?.running ? <>
        <Button size="sm" variant="secondary" disabled={!!pending} onClick={() => change("revoke")}>{t("撤销待发送授权")}</Button>
        <Button size="sm" variant="outline" disabled={!!pending} onClick={() => change("stop")}>{t("停止浏览器")}</Button>
      </> : reason ? <Button size="sm" disabled={!!pending} onClick={() => change("status")}>{t("重新检查")}</Button> :
        <Button size="sm" disabled={!device || !!pending} loading={pending === "start"} onClick={() => change("start")}>{t("启动浏览器")}</Button>)}
    </div>
  </section>;
}

type ShareProps = { chat: DirectChat; disabled: boolean; onSent: (result: MessageResult) => void };

export function BrowserShare(props: ShareProps) {
  const [trigger, setTrigger] = useState<HTMLElement>();
  return <>
    <Button variant="ghost" size="sm" disabled={props.disabled} aria-haspopup="dialog"
      leadingIcon={<Icon name="globe" size={16} />} onClick={event => setTrigger(event.currentTarget)}>
      {t("分享网页")}
    </Button>
    {trigger && createPortal(<ShareDialog {...props} trigger={trigger} onClose={() => setTrigger(undefined)} />, document.body)}
  </>;
}

function ShareDialog({ chat, disabled, trigger, onSent, onClose }: ShareProps & { trigger: HTMLElement; onClose: () => void }) {
  const layer = useDialogExit(onClose);
  const { device, reason, pending, change } = useBrowser(chat.id);
  const [content, setContent] = useState("");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [uncertain, setUncertain] = useState(false);
  const modal = useRef<HTMLDialogElement>(null);
  const ready = !!device?.running && !!device.target && !!device.model && !reason && !pending && !uncertain;
  const canSend = ready && !!content.trim() && !busy && !disabled;

  async function send() {
    if (!canSend || !device) return;
    setBusy(true);
    setFailure("");
    try {
      const path = directPath(chat.id);
      const body = { target: device.target, content: content.trim(), bot_id: chat.bot_id, project_id: chat.project_id };
      const key = crypto.randomUUID();
      const result = await request<MessageResult>(path + "/browser-messages", { method: "POST", body, key });
      if (!confirmedDirectWrite({ path: path + "/messages", method: "POST", body, key }, result) ||
          result.message.project_id !== (chat.project_id ?? "")) throw Error();
      if (!modal.current?.open) return;
      onSent(result);
      layer.onDismiss();
    } catch (error) {
      if (error instanceof ApiError && error.status >= 400 && error.status < 500) {
        setFailure(browserReason(error.message));
        void change("status");
      } else {
        setUncertain(true);
      }
    } finally {
      setBusy(false);
    }
  }

  return <Dialog {...layer} trigger={trigger} ref={modal} title={t("分享网页选区")} closeLabel={t("关闭网页分享")}
    busy={busy} dismissOnBackdrop={false} bodyClassName="ws-stack"
    footer={<>
      <Button variant="secondary" disabled={busy} onClick={layer.onDismiss}>{t("取消")}</Button>
      {reason && !isClient ? <Button disabled={!!pending} onClick={() => change("status")}>{t("重新检查")}</Button> :
        <Button disabled={!canSend} loading={busy} onClick={send}>{t("发起主机确认")}</Button>}
    </>}>
    <div className="scope-confirm-name">
      <p>{t("接收 Bot")}　{chat.bot_name}</p>
      <p>{t("当前私聊")}　{chat.title}</p>
      {device?.model && <p>{t("提供商与模型")}　{device.model}</p>}
    </div>
    <p>{t("仅限本机。专用浏览器中只保留要分享的页面，选中一段可见正文（最多 500 字），再回到这里发起确认。")}</p>
    <p>{t("你的消息会先显示在私聊中。你在主机窗口批准后，模型只会收到 Bot 名称、本轮问题和选区。不会分享历史、记忆、技能或项目文件。回复可能引用选区，获准查看私聊的配对设备也能看到回复。")}</p>
    {pending && <p role="status">{t("正在核对设备…")}</p>}
    {reason && <p role="alert">{reason}</p>}
    {!reason && <Textarea label={t("本轮消息")} placeholder={t("想让 Bot 如何处理选区？")}
      value={content} disabled={!ready || busy} onValueChange={setContent} />}
    {failure && <p role="alert">{failure}</p>}
    {uncertain && <p role="alert">{t("发送结果未知，请回到原私聊核对，勿重复提交。")}</p>}
  </Dialog>;
}
