import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./tokens.css";
import "./styles.css";
import "./ui/components.css";
import { startPreferences } from "./preferences";
import { restoreLocale } from "./i18n";
import { t } from "./i18n/core";
import { App } from "./App";
import { readJournal } from "./api/client";
import { isClient, restoreClientState } from "./api/clientState";
import { EmptyState } from "./ui/EmptyState";

const root = createRoot(document.getElementById("root")!);
if (isClient) {
  window.addEventListener("aw:storage-error", () => {
    root.render(<EmptyState variant="error" title={t("无法保存设备记录")} description={t("请重新打开客户端并核对待确认的写入。")} />);
  }, { once: true });
  Promise.all([restoreClientState(), import("./features/remote/RemoteClient")]).then(([, { RemoteClient }]) => {
    restoreLocale();
    if (!readJournal()) throw new Error(t("待确认的写入格式有误。"));
    root.render(<RemoteClient />);
  }).catch(() => {
    root.render(<EmptyState variant="error" title={t("无法恢复设备记录")} description={t("请重新打开客户端。")} />);
  });
} else {
  startPreferences();
  restoreLocale();
  root.render(<StrictMode><App /></StrictMode>);
}
