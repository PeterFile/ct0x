import { t } from "../../i18n/ops";
import { MessageContent } from "../chat/MessageContent";
import { importKind, localWatch } from "../../api/skills";
import type { SkillLocation, SkillSnapshot } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { useScrollableContent } from "../../ui/useScrollableContent";
import { Facts } from "../../ui/RecordDisplay";
import "./skill-record.css";

const sources = {
  get builtin() { return t("内置"); },
  get user() { return t("用户安装"); },
  get native() { return t("工具自带"); },
  get project_draft() { return t("项目草稿"); },
};

export function skillSource(skill: SkillSnapshot) {
  const kind = importKind(skill);
  if (kind) return skill.project_id ? (kind === "git" ? t("项目 Git 导入") : t("项目本地导入")) :
    (kind === "git" ? t("工作区 Git 导入") : t("工作区本地导入"));
  return sources[skill.source] ?? t("来源未知");
}

export const watchLabels = {
  get update() { return t("有更新"); },
  get unavailable() { return t("来源不可用"); },
};

export function skillWarnings(skill: SkillSnapshot) {
  const state = skill.source_missing ? t("来源缺失") : skill.conflict ? t("名称冲突") : undefined;
  const watch = localWatch(skill);
  return [state, watch && watch !== "watching" && watchLabels[watch]].filter(value => typeof value === "string");
}

export function skillLabel(skill: SkillSnapshot) {
  return [skill.name, skillSource(skill), ...skillWarnings(skill)].join(" ");
}

export function SkillOrigin({ source }: { source: SkillLocation }) {
  const origin = source.location.replace(/^https:\/\//i, "").replace(/\.git$/, "");
  return <Facts rows={[
    [source.kind === "git" ? t("Git 仓库") : t("本地目录"), origin],
    [t("子目录"), source.subdir],
  ]} />;
}

function SkillMarkdown({ content }: { content?: string }) {
  return <div className="skill-markdown" role="region" aria-label={t("技能正文")}>
    {content?.trim() ? <MessageContent path="" content={content} staticLinks /> :
      <p className="skill-description">{content === undefined ? t("技能正文暂不可用。") : t("此技能没有正文。")}</p>}
  </div>;
}

export function SkillContents({ skill, mode, previous }: {
  skill: SkillSnapshot; mode: "preview" | "reader" | "summary"; previous?: SkillSnapshot;
}) {
  const preview = mode === "preview";
  const added = previous && skill.tools?.filter(tool => !previous.tools?.includes(tool));
  const text = useScrollableContent<HTMLPreElement>(skill.content);
  const tools = mode !== "reader" && (skill.tools?.join(t("，")) || t("沿用 Agent 已有权限，不会新增授权。"));
  return <>
    <Facts rows={[
      [t("兼容环境"), skill.compatibility], [t("工具权限"), tools],
      [t("资源"), skill.resources?.join(t("，")) || (preview ? t("无") : undefined)],
    ]} />
    {!!added?.length && <AlertBanner size="sm" variant="warning" title={t("新增工具要求：{0}", added.join(t("，")))}>
      {t("沿用 Agent 已有权限，不会新增授权。")}
    </AlertBanner>}
    {mode === "reader" ? <SkillMarkdown content={skill.content} /> :
      skill.content !== undefined && <Disclosure label={preview ? t("查看技能正文") : t("查看工作方式")}>
        <pre ref={text} className="skill-body" aria-label={t("技能正文")}>{skill.content}</pre>
      </Disclosure>}
  </>;
}

export function SkillRecord({ skill, reader }: { skill: SkillSnapshot; reader?: boolean }) {
  const hasContent = skill.content !== undefined;
  return <>
    <div className="skill-identity">
      <h3>{skill.name}</h3>
      <span className="skill-source">{skillSource(skill)}</span>
    </div>
    {skill.description && <p className="skill-description">{skill.description}</p>}
    {skill.access?.removed ? <p>{t("已移除。恢复后才能使用。")}</p> :
      skill.access?.disabled && <p>{t("已停用。重新启用后按原范围使用。")}</p>}
    {skill.source_missing ? <AlertBanner size="sm" variant="warning"
      title={hasContent ? t("来源缺失，已保留当前版本") : t("来源缺失")}>
      {hasContent && t("原有绑定保持不变。请检查来源后再更新。")}
    </AlertBanner> : skill.conflict && <AlertBanner size="sm" variant="warning" title={t("名称冲突")} />}
    <SkillContents skill={skill} mode={reader ? "reader" : "summary"} />
  </>;
}
