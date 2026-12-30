import { BrowserSettings } from "../features/browser/BrowserDevice";
import { useState } from "react";
import { BotMessaging } from "../features/chat/BotHandoffs";
import { getLocale, setLocale, useLocale, type Locale } from "../i18n";
import { t } from "../i18n/shell";
import { PageHeader } from "../ui/PageHeader";
import { SegmentedControl } from "../ui/SegmentedControl";

export function LanguagePicker({ persist = true }: { persist?: boolean }) {
  const locale = useLocale();
  const [failed, setFailed] = useState(false);
  return <div>
    <SegmentedControl<Locale> label={t("界面语言")} value={locale}
      items={[
        { value: "zh-CN", label: <span lang="zh-CN">简体中文</span> },
        { value: "en-US", label: <span lang="en-US">English</span> },
      ]}
      onChange={async next => {
        const saved = await setLocale(next, persist);
        if (getLocale() === next) setFailed(!saved);
      }} />
    {failed && <p role="alert">{t("无法保存语言偏好，仅在当前窗口生效。")}</p>}
  </div>;
}

export function GeneralSettings({ botRevision, browserSharing }: { botRevision: number; browserSharing?: boolean }) {
  return <div className="ws-stack">
    <PageHeader title={t("通用设置")} />
    <div className="settings-language">
      <div>
        <h2>{t("界面语言")}</h2>
        <p>{t("仅影响此浏览器的界面，消息内容保持原样。")}</p>
      </div>
      <LanguagePicker />
    </div>
    <BotMessaging revision={botRevision} />
    {browserSharing && <BrowserSettings />}
  </div>;
}
