import { t } from "../../i18n/accounts";
import { useState } from "react";
import type { ProviderBinary, ProviderInstallations } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Form } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { id, type Write } from "./shared";
import "./provider-selector.css";

export function selectionPath(provider: string) {
  return "/api/v1/providers/" + id(provider) + "/selection";
}

export function ProviderSelector({ group, name, write, drafts, unchecked, primary = true }: {
  group: ProviderInstallations; name: string; write: Write; drafts: Map<string, ProviderBinary>; unchecked?: boolean; primary?: boolean;
}) {
  const [draft, setDraft] = useState(() => drafts.get(group.id));
  const [editing, setEditing] = useState(!!draft);
  const path = selectionPath(group.id);
  const installed = group.candidates.filter(item => item.install === "installed" && item.path && item.version?.trim());
  const saved = group.choice;
  const stale = saved?.path && !installed.some(item => item.path === saved.path && (!saved.version || item.version === saved.version));
  const changed = !!draft && (draft.path !== (saved?.path ?? "") || draft.version !== saved?.version);
  const valid = draft && (!draft.path || draft.version && draft.version === uniqueVersion(draft.path));
  const notice = write.path === path ? write.feedback : null;

  function uniqueVersion(value: string) {
    const matches = installed.filter(item => item.path === value);
    return matches.length === 1 ? matches[0].version : undefined;
  }

  function change(value: string) {
    const next = { path: value, version: uniqueVersion(value) };
    drafts.set(group.id, next);
    setDraft(next);
    if (notice) write.dismiss();
  }

  return <div className="provider-selector" data-changed={changed}>
    {stale && <AlertBanner size="sm" variant="warning" title={t("指定的程序不可用，请重新选择或恢复自动查找。")} />}
    {(saved?.path || installed.length > 0) && !editing && <Button type="button" variant="link" onClick={() => setEditing(true)}>
      {saved?.path ? t("更改运行程序") : t("指定运行程序")}
    </Button>}
    {editing && <Form onSubmit={async () => {
      if (write.busy || !changed || !valid) return;
      const binary = draft.path ? { path: draft.path, version: draft.version } : { path: "" };
      const result = await write.send<ProviderBinary>(path, "POST", binary, {
        target: name, action: binary.path ? t("保存运行程序") : t("恢复默认查找方式"),
        receipt: binary.path ? t("已保存，下次执行生效。") : t("已恢复默认查找方式，下次执行生效。"),
      });
      if (result && drafts.get(group.id) === draft) {
        drafts.delete(group.id);
        setDraft(undefined);
        setEditing(false);
      }
    }}>
      <Input label={t("运行程序路径")} value={draft?.path ?? ""} disabled={write.busy} onValueChange={change}
        error={draft?.path && !valid ? t("无法确认此程序，请检查路径或重新检测服务。") : undefined} />
      <Button type="submit" variant={primary ? "primary" : "secondary"} size="sm" disabled={write.busy || !valid || !changed}>
        {draft && !draft.path ? t("恢复自动查找") : t("保存运行程序")}
      </Button>
      {saved?.path && <Button type="button" variant="link" disabled={write.busy} onClick={() => change("")}>
        {t("改用自动查找")}
      </Button>}
    </Form>}
    {unchecked && !changed && (!notice || write.confirmed) ? <p role="status" className="provider-effect">
      {saved?.path ? t("运行程序已保存，下次执行生效。") : t("已恢复默认查找方式，下次执行生效。")}{t("检测尚未完成。")}
    </p> : notice}
  </div>;
}
