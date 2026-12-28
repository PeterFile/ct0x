import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./tokens.css";
import "./styles.css";
import "./ui/components.css";
import { App } from "./App";
import { readJournal } from "./api/client";
import { isClient, restoreClientState } from "./api/clientState";
import { EmptyState } from "./ui/EmptyState";

const root = createRoot(document.getElementById("root")!);
if (isClient) {
  window.addEventListener("aw:storage-error", () => {
    root.render(<EmptyState variant="error" title="无法保存设备记录" description="请重新打开客户端并核对待确认的写入。" />);
  }, { once: true });
  restoreClientState().then(() => {
    if (!readJournal()) throw new Error("待确认的写入格式有误。");
    root.render(<EmptyState title="尚未配对主机" />);
  }).catch(() => {
    root.render(<EmptyState variant="error" title="无法恢复设备记录" description="请重新打开客户端。" />);
  });
} else {
  root.render(<StrictMode><App /></StrictMode>);
}
