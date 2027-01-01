import { BrowserSettings } from "../features/browser/BrowserDevice";
import { useState } from "react";
import { BotMessaging } from "../features/chat/BotHandoffs";
import { getLocale, setLocale, useLocale, type Locale } from "../i18n";
import { t as shell } from "../i18n/shell";
import { t } from "../i18n/general";
import { notificationPermission, setPreferences, usePreferences } from "../preferences";
import { AlertBanner } from "../ui/Alert";
import { Switch } from "../ui/Switch";
import { SettingsHeader } from "./SettingsHeader";
import { SegmentedControl } from "../ui/SegmentedControl";
import "./general-settings.css";

export function LanguagePicker({ persist = true }: { persist?: boolean }) {
  const locale = useLocale();
  const [failed, setFailed] = useState(false);
  return <div>
    <SegmentedControl<Locale> label={shell("界面语言")} value={locale}
      items={[
        { value: "zh-CN", label: <span lang="zh-CN">简体中文</span> },
        { value: "en-US", label: <span lang="en-US">English</span> },
      ]}
      onChange={async next => {
        const saved = await setLocale(next, persist);
        if (getLocale() === next) setFailed(!saved);
      }} />
    {failed && <p role="alert">{shell("无法保存语言偏好，仅在当前窗口生效。")}</p>}
  </div>;
}

function NotificationSettings() {
  const { desktop, permission, completed, decisions, sound, notificationError } = usePreferences();
  const [requesting, setRequesting] = useState(false);
  const [dismissed, setDismissed] = useState(false);
  const enabled = desktop && permission === "granted";
  const canMute = enabled && "silent" in Notification.prototype;
  const description = permission === "unsupported" ? t("当前浏览器不支持桌面通知。")
    : requesting ? t("请在浏览器中选择是否允许通知。")
    : permission === "denied" ? t("通知已被阻止。请在浏览器的网站设置中允许通知。")
    : notificationError ? t("无法显示通知，请检查浏览器和系统权限后重新开启。")
    : dismissed || desktop && !enabled ? t("尚未获得通知权限，请重新开启。")
    : t("保持工作区打开即可接收通知，通知中不显示对话内容。");

  async function toggle(next: boolean) {
    setDismissed(false);
    if (next && notificationPermission() !== "granted") {
      setRequesting(true);
      try {
        if (await Notification.requestPermission() !== "granted" || notificationPermission() !== "granted") {
          setDismissed(true);
          return;
        }
      } catch {
        setDismissed(true);
        return;
      } finally {
        setRequesting(false);
      }
    }
    setPreferences({ desktop: next });
  }

  return <section>
    <h2>{t("通知")}</h2>
    <Switch side="left" label={t("桌面通知")} checked={enabled} onCheckedChange={toggle}
      disabled={requesting || permission === "unsupported" || permission === "denied"}
      description={<span aria-live="polite">{description}</span>} />
    {enabled && <>
      <Switch side="left" label={t("任务完成")} checked={completed}
        onCheckedChange={value => setPreferences({ completed: value })} />
      <Switch side="left" label={t("需要我确认")} checked={decisions}
        onCheckedChange={value => setPreferences({ decisions: value })} />
      <Switch side="left" label={t("通知声音")} checked={canMute && sound} disabled={!canMute}
        description={canMute ? t("声音由系统通知设置控制。") : t("当前浏览器不支持设置通知声音。")}
        onCheckedChange={value => setPreferences({ sound: value })} />
    </>}
  </section>;
}

export function GeneralSettings({ botRevision, browserSharing }: { botRevision: number; browserSharing?: boolean }) {
  useLocale();
  const { theme, fontSize, sendKey, storageError } = usePreferences();
  return <div className="general-settings">
    <SettingsHeader title={t("通用")} />
    {storageError && <AlertBanner size="sm" variant="warning" title={storageError === "write" ?
      t("无法保存偏好，仅在当前窗口生效。") : t("无法读取偏好，当前窗口使用默认设置。")} />}
    <section>
      <h2>{t("外观")}</h2>
      <div className="preference-row">
        <h3>{t("主题")}</h3>
        <SegmentedControl label={t("主题")} value={theme} onChange={theme => setPreferences({ theme })}
          items={[
            { value: "system", label: t("跟随系统") },
            { value: "light", label: t("浅色") },
            { value: "dark", label: t("深色") },
          ]} />
      </div>
      <div className="preference-row">
        <div>
          <h3>{shell("界面语言")}</h3>
          <p>{shell("仅影响此浏览器的界面，消息内容保持原样。")}</p>
        </div>
        <LanguagePicker />
      </div>
      <div className="preference-row">
        <h3>{t("字号")}</h3>
        <SegmentedControl label={t("字号")} value={fontSize} onChange={fontSize => setPreferences({ fontSize })}
          items={[
            { value: "small", label: t("小") },
            { value: "standard", label: t("标准") },
            { value: "large", label: t("大") },
          ]} />
      </div>
    </section>
    <section>
      <h2>{t("聊天")}</h2>
      <div className="preference-row">
        <div>
          <h3>{t("发送快捷键")}</h3>
          <p>{sendKey === "enter" ? t("按 Shift + Enter 换行。") : t("按 Enter 换行。")}</p>
        </div>
        <SegmentedControl label={t("发送快捷键")} value={sendKey} onChange={sendKey => setPreferences({ sendKey })}
          items={[{ value: "enter", label: "Enter" }, { value: "ctrl", label: "Ctrl + Enter" }]} />
      </div>
      <BotMessaging revision={botRevision} />
      {browserSharing && <BrowserSettings />}
    </section>
    <NotificationSettings />
  </div>;
}
