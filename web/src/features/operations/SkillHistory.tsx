import { useLayoutEffect, useRef, useState } from "react";
import { importKind, matchesImport } from "../../api/skills";
import type { SkillRollbackInput, SkillSnapshot, SkillVersions } from "../../api/types";
import { formatDateTime } from "../../ui/format";
import { Data } from "../../ui/ReadState";
import { SkillContents, SkillOrigin } from "./SkillRecord";
import { failure, id, query, usePage, type PanelContext, type Write } from "./shared";

type Props = {
  context: PanelContext; write: Write; skill: SkillSnapshot; target: string;
  locked: boolean; onSaved: (id: string) => void;
};

export function SkillHistory({ context, write, skill, target, locked, onSaved }: Props) {
  const [confirming, setConfirming] = useState<string>();
  const confirm = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => { confirm.current?.scrollIntoView?.({ block: "nearest" }); }, [confirming]);
  const path = query("/api/v1/skills/" + id(skill.id) + "/versions", { project_id: skill.project_id, limit: "10" });
  const versions = usePage<SkillSnapshot, SkillVersions>(context, path, undefined, false, "下一页版本", "回到版本首页");
  const data = versions.data;
  const invalid = data && (!data.current_id || !data.location || data.kind !== importKind(skill) ||
    !Array.isArray(data.items) || data.items.some(item => !matchesImport(item, skill.project_id, data.kind) ||
      item.name !== skill.name || item.source_uri !== skill.source_uri));
  const stale = data?.current_id !== skill.id;
  const disabled = locked || versions.loading || stale;

  async function rollback(version: SkillSnapshot) {
    if (disabled || confirming !== version.id || version.id === skill.id) return;
    const body: SkillRollbackInput = { ...(skill.project_id && { project_id: skill.project_id }), current_id: skill.id };
    const result = await write.send<SkillSnapshot>("/api/v1/skills/" + id(version.id) + "/rollback", "POST", body, {
      target: skill.name + " · " + target, action: "回滚技能", receipt: "技能已回滚，正文和资源已恢复。",
    }, error => {
      if (failure(error).status === 412) setConfirming(undefined);
    });
    if (result) onSaved(result.id);
  }

  return <Data {...versions} data={invalid ? undefined : data} label="版本历史"
    error={invalid ? "版本与当前技能或范围不符，请重新读取。" : versions.error}>
    {data && !invalid && <>
      <SkillOrigin source={data} />
      {stale && <div className="button-row">
        <p role="alert">当前版本已更改，请重新核对后再回滚。</p>
        <button type="button" onClick={() => onSaved(data.current_id)}>查看当前版本</button>
      </div>}
      {data.items.map(item => {
        const time = formatDateTime(item.created_at);
        const active = item.id === data.current_id;
        const open = confirming === item.id;
        return <article key={item.id} aria-label={"技能版本 " + time}>
          <div className="skill-destination">
            <strong>{time}</strong>
            {active && <span>当前版本</span>}
            <code>{(item.commit || item.content_sha256).slice(0, 12)}</code>
          </div>
          {item.description && <p>{item.description}</p>}
          <SkillContents skill={item} preview />
          {!active && <>
            <button type="button" aria-expanded={open} disabled={disabled}
              onClick={() => setConfirming(open ? undefined : item.id)}>{open ? "取消回滚" : "回滚到此版本"}</button>
            {open && !stale && <>
              <p>将「{skill.name}」的正文和资源恢复到 {time} 的版本。当前版本会保留在历史中。</p>
              <button ref={confirm} type="button" className="danger" disabled={disabled}
                onClick={() => void rollback(item)}>确认回滚</button>
            </>}
          </>}
        </article>;
      })}
      {data.items.length === 0 && <p className="ops-empty">暂无历史版本。</p>}
      <fieldset className="ops-fields" disabled={write.busy} onClick={() => setConfirming(undefined)}>
        {versions.controls}
      </fieldset>
    </>}
  </Data>;
}
