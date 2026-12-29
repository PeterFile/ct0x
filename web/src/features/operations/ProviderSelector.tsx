import { t } from "../../i18n/accounts";
import { useState } from "react";
import type { ProviderBinary, ProviderInstallations } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import { Form } from "../../ui/FormControls";
import { Select, type SelectOption } from "../../ui/Select";
import { id, type Write } from "./shared";
import "./provider-selector.css";

export function selectionPath(provider: string) {
  return "/api/v1/providers/" + id(provider) + "/selection";
}

function sameBinary(a: ProviderBinary | undefined, b: ProviderBinary | undefined) {
  return (a?.path ?? "") === (b?.path ?? "") && (a?.version ?? "") === (b?.version ?? "");
}

function selectable(candidate: ProviderInstallations["candidates"][number]) {
  return candidate.install === "installed" && !!candidate.path && !!candidate.version?.trim();
}

function candidateTitle(candidate: ProviderInstallations["candidates"][number], duplicateVersion: boolean) {
  const version = candidate.version?.trim() ? candidate.version : t("版本未知");
  const state = candidate.install === "incompatible" ? t("（不兼容）") : candidate.install === "missing" ? t("（未找到）") : "";
  return duplicateVersion ? `${version} ${candidate.path}${state}` : `${version}${state}`;
}

export function ProviderSelector({ group, name, write, drafts, unchecked, primary = true }: {
  group: ProviderInstallations; name: string; write: Write; drafts: Map<string, ProviderBinary>; unchecked?: boolean; primary?: boolean;
}) {
  const { choice, candidates, configured_path } = group;
  const [draft, setDraft] = useState(() => drafts.get(group.id));
  const path = selectionPath(group.id);
  const saved = choice && candidates.find(item => sameBinary(choice, item) && selectable(item));
  const stale = !!choice?.path && !saved;
  const changed = !!draft && !sameBinary(draft, choice);
  const requested = draft ?? choice;
  const picked = requested?.path && (changed || !stale) ? candidates.find(item => sameBinary(requested, item)) : undefined;
  const missing = !!requested?.path && !picked;
  const pathOnly = choice && !choice.version && candidates.some(item => item.path === choice.path && item.install === "installed");
  const problem = pathOnly ? t("已固定路径") : choice?.version ? t("已保存的版本 {0} 不可用", choice.version) : t("已保存的路径不可用");
  const automatic = configured_path ? t("使用启动参数") : t("自动查找");
  const available = changed && (!requested?.path || (picked && selectable(picked)));
  const notice = write.path === path ? write.feedback : null;
  const checking = unchecked && !changed && (!notice || write.confirmed);

  const versionCounts = new Map<string, number>();
  for (const item of candidates) {
    const version = item.version?.trim() || "";
    versionCounts.set(version, (versionCounts.get(version) ?? 0) + 1);
  }

  function key(item: ProviderBinary) {
    return candidates.some(other => other.path === item.path && other.version !== item.version)
      ? JSON.stringify([item.path, item.version]) : item.path;
  }

  const options: SelectOption[] = [
    { value: "", label: automatic, description: configured_path },
    ...(missing ? [{ value: "saved", label: changed ? t("待保存的版本已不可用") : problem, disabled: true }] : []),
    ...candidates.map(item => {
      const versionKey = item.version?.trim() || "";
      const duplicate = (versionCounts.get(versionKey) ?? 0) > 1;
      return {
        value: key(item),
        label: candidateTitle(item, duplicate),
        description: duplicate ? undefined : item.path,
        disabled: !selectable(item),
      };
    }),
  ];

  function change(value: string) {
    const next: ProviderBinary | undefined = value ? candidates.find(item => key(item) === value) : { path: "" };
    if (!next) return;
    const candidate = sameBinary(next, choice) ? undefined : { path: next.path, version: next.version };
    if (candidate) drafts.set(group.id, candidate);
    else drafts.delete(group.id);
    setDraft(candidate);
    if (notice) write.dismiss();
  }

  return <div className="provider-selector" data-changed={changed}>
    {stale && <AlertBanner size="sm" variant="warning" title={t("已保存的版本需核对")}>
      <span>{changed ? problem : t("已保存路径")}</span> <code>{choice.path}</code>
    </AlertBanner>}
    {configured_path && <Disclosure className="provider-configured" label={t("启动参数路径")}>
      <code>{configured_path}</code>
    </Disclosure>}
    <Form onSubmit={async () => {
      if (write.busy || !available || !draft) return;
      const binary = draft.path ? { path: draft.path, version: draft.version } : { path: "" };
      const result = await write.send<ProviderBinary>(path, "POST", binary, {
        target: name, action: binary.path ? t("保存版本选择") : t("恢复默认查找方式"),
        receipt: binary.path ? t("已保存，下次执行生效。") : t("已恢复默认查找方式，下次执行生效。"),
      });
      if (result && drafts.get(group.id) === draft) {
        drafts.delete(group.id);
        setDraft(undefined);
      }
    }}>
      <label>
        <span>{t("版本与路径")}{changed && <small>{t("待保存")}</small>}</span>
        <Select aria-label={t("版本与路径")} disabled={write.busy} options={options}
          value={picked ? key(picked) : missing ? "saved" : ""}
          onChange={event => change(event.target.value)} />
      </label>
      <Button type="submit" variant={primary ? "primary" : "secondary"} size="sm"
        disabled={write.busy || !available}
        aria-description={t("更换版本后，下次执行生效。")}>
        {t("保存版本")}
      </Button>
      {requested?.path && changed && missing &&
        <p className="provider-path-review"><code>{requested.version && requested.version + " "}{requested.path}</code></p>}
      {checking ? <p role="status" className="provider-effect">
        {choice?.path ? t("版本选择已保存，下次执行生效。") : t("已恢复默认查找方式，下次执行生效。")}{t("检测尚未完成。")}
      </p> : notice}
    </Form>
  </div>;
}
