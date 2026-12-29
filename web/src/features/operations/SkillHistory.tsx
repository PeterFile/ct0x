import { t } from "../../i18n/ops";
import { useLayoutEffect, useRef, useState } from "react";
import { importKind, matchesImport } from "../../api/skills";
import type { SkillRollbackInput, SkillSnapshot, SkillVersions } from "../../api/types";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime } from "../../ui/format";
import { Data } from "../../ui/ReadState";
import { SkillContents, SkillOrigin } from "./SkillRecord";
import { failure, id, query, usePage, type PanelContext, type Write } from "./shared";

type Props = {
  context: PanelContext; write: Write; skill: SkillSnapshot; target: string;
  locked: boolean; onSaved: (id: string) => void;
};

const collapsedLimit = 3;

function versionSummary(item: SkillSnapshot) {
  if (item.description) return item.description;
  if (item.resources?.length) return t("包含 {0} 个资源文件", item.resources.length);
  if (item.commit) return t("提交 {0}", item.commit.slice(0, 8));
  return t("已保存版本");
}

export function SkillHistory({ context, write, skill, target, locked, onSaved }: Props) {
  const [expanded, setExpanded] = useState<string>();
  const [showAll, setShowAll] = useState(false);
  const [confirming, setConfirming] = useState<string>();
  const confirm = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => { confirm.current?.scrollIntoView?.({ block: "nearest" }); }, [confirming]);
  const path = query("/api/v1/skills/" + id(skill.id) + "/versions", { project_id: skill.project_id, limit: "10" });
  const versions = usePage<SkillSnapshot, SkillVersions>(context, path, undefined, false, t("下一页版本"), t("回到版本首页"));
  const data = versions.data;
  const invalid = data && (!data.current_id || !data.location || data.kind !== importKind(skill) ||
    (data.kind === "git" && !data.current_commit) ||
    !Array.isArray(data.items) || data.items.some(item => !matchesImport(item, skill.project_id, data.kind) ||
      item.name !== skill.name || item.source_uri !== skill.source_uri || (data.kind === "git" && !item.commit)));
  const stale = data?.current_id !== skill.id || data.current_commit !== skill.commit;
  const disabled = locked || versions.loading || stale;
  const visibleItems = invalid || !data ? [] : showAll ? data.items : data.items.slice(0, collapsedLimit);

  async function rollback(version: SkillSnapshot) {
    const sameContent = version.id === skill.id;
    if (disabled || confirming !== version.id || (sameContent && version.commit === skill.commit)) return;
    const body: SkillRollbackInput = {
      ...(skill.project_id && { project_id: skill.project_id }), current_id: skill.id,
      ...(skill.commit && { current_commit: skill.commit }),
    };
    const result = await write.send<SkillSnapshot>("/api/v1/skills/" + id(version.id) + "/rollback", "POST", body, {
      target: skill.name + " " + target, action: t("回滚技能"), skillCommit: version.commit,
      receipt: sameContent ? t("已恢复首次导入提交，正文和资源未变。") : t("技能已回滚，正文和资源已恢复。"),
    }, error => {
      if (failure(error).status === 412) setConfirming(undefined);
    });
    if (result) onSaved(result.id);
  }

  return <Data {...versions} skeleton="rows" data={invalid ? undefined : data} label={t("版本历史")}
    error={invalid ? t("版本与当前技能或范围不符，请重新读取。") : versions.error}>
    {data && !invalid && <>
      <SkillOrigin source={data} />
      {stale && <AlertBanner size="sm" variant="warning" title={t("当前版本已更改，请重新核对后再回滚。")}
        action={{ label: t("查看当前版本"), onClick: () => onSaved(data.current_id) }} />}
      {visibleItems.map(item => {
        const time = formatDateTime(item.created_at);
        const sameContent = item.id === data.current_id;
        const active = sameContent && item.commit === data.current_commit;
        const isOpen = expanded === item.id;
        const openConfirm = confirming === item.id;
        return <article key={item.id} className="skill-version" aria-label={t("技能版本 {0}", time)}>
          <button type="button" className="skill-version-toggle" aria-expanded={isOpen} onClick={() => {
            const next = isOpen ? undefined : item.id;
            setExpanded(next);
            setConfirming(undefined);
          }}>
            <Icon name={isOpen ? "down" : "chevronRight"} size={14} />
            <strong className="skill-version-time">{time}</strong>
            <span className="skill-version-summary">{versionSummary(item)}</span>
            {sameContent && <span className="skill-version-tag">{active ? t("当前版本") : t("当前内容")}</span>}
          </button>
          {isOpen && <div className="skill-version-body">
            {item.commit && <div className="skill-target"><span>{t("首次导入提交")}</span> <code>{item.commit}</code></div>}
            {item.description && <p>{item.description}</p>}
            <SkillContents skill={item} preview />
            {!active && <div className="skill-version-actions">
              <Button variant="secondary" size="sm" type="button" aria-expanded={openConfirm} disabled={disabled}
                onClick={() => setConfirming(openConfirm ? undefined : item.id)}>
                {openConfirm ? t("取消回滚") : sameContent ? t("恢复首次提交") : t("回滚到此版本")}
              </Button>
              {openConfirm && !stale && <AlertBanner size="sm" variant="warning"
                title={sameContent ? t("确认将「{0}」恢复到首次导入提交？", skill.name) : t("确认将「{0}」恢复到 {1} 的版本？", skill.name, time)}>
                <p>{sameContent ? t("正文和资源保持不变。") : t("当前内容会保留在历史中。")}</p>
                <div className="skill-actions">
                  <Button ref={confirm} type="button" size="sm" variant="destructive" disabled={disabled}
                    onClick={() => void rollback(item)}>{t("确认回滚")}</Button>
                </div>
              </AlertBanner>}
            </div>}
          </div>}
        </article>;
      })}
      {!showAll && data.items.length > collapsedLimit && <Button type="button" variant="ghost" size="sm"
        className="skill-more" onClick={() => setShowAll(true)}>{t("显示更多")}</Button>}
      {data.items.length === 0 && <EmptyState compact announce={false} title={t("暂无历史版本。")} />}
      <fieldset className="ops-fields" disabled={write.busy} onClick={() => { setConfirming(undefined); setExpanded(undefined); setShowAll(false); }}>
        {versions.controls}
      </fieldset>
    </>}
  </Data>;
}
