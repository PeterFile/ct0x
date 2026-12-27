import { useLayoutEffect, useRef, useState } from "react";
import type { ProviderBinary, ProviderInstallations } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { Form, Submit } from "../../ui/FormControls";
import { Select } from "../../ui/Select";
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

function candidateLabel(candidate: ProviderInstallations["candidates"][number]) {
  const version = candidate.version?.trim() ? candidate.version : "版本未知";
  const state = candidate.install === "incompatible" ? "（不兼容）" : candidate.install === "missing" ? "（未找到）" : "";
  return version + " " + candidate.path + state;
}

export function ProviderSelector({ group, name, write, drafts, unchecked }: {
  group: ProviderInstallations; name: string; write: Write; drafts: Map<string, ProviderBinary>; unchecked?: boolean;
}) {
  const { choice, candidates, configured_path } = group;
  const [draft, setDraft] = useState(() => drafts.get(group.id));
  const [clipped, setClipped] = useState(false);
  const field = useRef<HTMLSelectElement>(null);
  const mirror = useRef<HTMLSpanElement>(null);
  const path = selectionPath(group.id);
  const saved = choice && candidates.find(item => sameBinary(choice, item) && selectable(item));
  const stale = !!choice?.path && !saved;
  const changed = !!draft && !sameBinary(draft, choice);
  const requested = draft ?? choice;
  const picked = requested?.path && (changed || !stale) ? candidates.find(item => sameBinary(requested, item)) : undefined;
  const missing = !!requested?.path && !picked;
  const pathOnly = choice && !choice.version && candidates.some(item => item.path === choice.path && item.install === "installed");
  const problem = pathOnly ? "已固定路径" : choice?.version ? "已保存的版本 " + choice.version + " 不可用" : "已保存的路径不可用";
  const automatic = configured_path ? "使用启动参数" : "自动查找";
  const available = changed && (!requested?.path || (picked && selectable(picked)));
  const notice = write.path === path ? write.feedback : null;
  const checking = unchecked && !changed && (!notice || write.confirmed);

  function key(item: ProviderBinary) {
    return candidates.some(other => other.path === item.path && other.version !== item.version)
      ? JSON.stringify([item.path, item.version]) : item.path;
  }

  const display = picked ? candidateLabel(picked) : "";
  useLayoutEffect(() => {
    const text = field.current?.querySelector("selectedcontent") ?? mirror.current;
    if (!text) return;
    const update = () => setClipped(text.scrollWidth > text.clientWidth + 1);
    update();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(update);
    observer.observe(text);
    return () => observer.disconnect();
  }, [display]);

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
    {stale && <div className="provider-stale">
      <strong>已保存的版本需核对</strong>
      <p>{changed ? problem : "已保存路径"} <code>{choice.path}</code></p>
    </div>}
    {configured_path && <Disclosure className="provider-configured" label="启动参数路径">
      <code>{configured_path}</code>
    </Disclosure>}
    <Form onSubmit={async () => {
      if (write.busy || !available || !draft) return;
      const binary = draft.path ? { path: draft.path, version: draft.version } : { path: "" };
      const result = await write.send<ProviderBinary>(path, "POST", binary, {
        target: name + " 运行器", action: binary.path ? "保存版本选择" : "恢复默认查找方式",
        receipt: binary.path ? "已保存，下次执行生效。" : "已恢复默认查找方式，下次执行生效。",
      });
      if (result && drafts.get(group.id) === draft) {
        drafts.delete(group.id);
        setDraft(undefined);
      }
    }}>
      <label>
        <span>{name} 版本与路径{changed && <small>待保存</small>}</span>
        <span className="provider-binary-field">
          <Select ref={field} aria-label={name + " 版本与路径"} disabled={write.busy}
            value={picked ? key(picked) : missing ? "saved" : ""}
            onChange={event => change(event.target.value)}>
            <option value="">{automatic}</option>
            {missing && <option value="saved" disabled>{changed ? "待保存的版本已不可用" : problem}</option>}
            {candidates.map(item => <option key={key(item)} value={key(item)} disabled={!selectable(item)}>
              {candidateLabel(item)}
            </option>)}
          </Select>
          <span ref={mirror} aria-hidden="true">{display}</span>
        </span>
      </label>
      <Submit label="保存选择" busy={write.busy || !available} />
      {requested?.path && ((picked && clipped) || (changed && missing)) &&
        <p className="provider-path-review"><code>{requested.version && requested.version + " "}{requested.path}</code></p>}
      {checking ? <p role="status" className="provider-effect">
        {choice?.path ? "版本选择已保存，下次执行生效。" : "已恢复默认查找方式，下次执行生效。"}检测尚未完成。
      </p> : notice || <p className="provider-effect">{changed && !draft.path ? "保存后清除指定路径。" : ""}更换 Agent 版本后，下次执行生效。</p>}
    </Form>
  </div>;
}
