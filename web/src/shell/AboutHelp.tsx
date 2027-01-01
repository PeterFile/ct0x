import { useState } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../Icon";
import { diagnosticReport } from "../api/diagnostics";
import { t } from "../i18n/help";
import { AlertBanner } from "../ui/Alert";
import { Button } from "../ui/Button";
import { Dialog, useDialogEntry, useDialogExit } from "../ui/Dialog";
import "./about-help.css";

export function AboutHelp() {
  const [trigger, show, key] = useDialogEntry<HTMLButtonElement>();
  return <div className="workspace-link settings-help">
    <Button variant="ghost" size="sm" aria-haspopup="dialog" leadingIcon={<Icon name="help" size={15} />}
      onClick={event => show(event.currentTarget)}>{t("关于与帮助")}</Button>
    {trigger && createPortal(<HelpDialog key={key} trigger={trigger} close={() => show(undefined)} />, document.body)}
  </div>;
}

function HelpDialog({ trigger, close }: { trigger: HTMLButtonElement; close: () => void }) {
  const dialog = useDialogExit(close);
  const [failed, setFailed] = useState(false);

  function download() {
    setFailed(false);
    try {
      const file = new Blob([diagnosticReport()], { type: "application/json" });
      const anchor = document.createElement("a");
      const url = URL.createObjectURL(file);
      try {
        anchor.href = url;
        anchor.download = "ct0x-diagnostics.json";
        anchor.click();
      } finally {
        URL.revokeObjectURL(url);
      }
    } catch {
      setFailed(true);
    }
  }

  return <Dialog {...dialog} trigger={trigger} title={t("关于与帮助")} description={t("ct0x · 本地协作工作台")}
    bodyClassName="settings-help-body" footer={<Button variant="secondary" onClick={download}>{t("导出诊断日志")}</Button>}>
    <p>{t("连接中断后，先回到原对话或任务查看结果。结果未确认时，请勿重复提交。")}</p>
    <div className="settings-help-links">
      <a href="https://github.com/PeterFile/ct0x#readme" target="_blank" rel="noopener noreferrer">
        {t("使用指南")} <Icon name="external" size={14} />
      </a>
      <a href="https://github.com/PeterFile/ct0x/issues" target="_blank" rel="noopener noreferrer">
        {t("在 GitHub 反馈")} <Icon name="external" size={14} />
      </a>
    </div>
    <p>{t("反馈内容公开可见。请勿提交密钥、对话或文件内容。")}</p>
    <div className="settings-help-log">
      <h3>{t("本地诊断日志")}</h3>
      <p>{t("此标签页仅记录连接与操作恢复的时间和事件类型，最多保留 24 小时、100 条。导出文件只保存到本机，不自动上传。")}</p>
    </div>
    {failed && <AlertBanner size="sm" variant="danger" title={t("无法导出。请检查浏览器的下载权限后重试。")} />}
  </Dialog>;
}
