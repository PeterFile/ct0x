import { t } from "../../i18n/ops";
import { importKind, localWatch } from "../../api/skills";
import type { SkillLocation, SkillSnapshot } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { useScrollableContent } from "../../ui/useScrollableContent";
import { Facts, TechnicalFacts } from "../../ui/RecordDisplay";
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
  get watching() { return t("监听中"); },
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

export function SkillOrigin({ source }: { source: SkillLocation & { commit?: string } }) {
  return <Facts rows={[
    [source.kind === "git" ? t("Git 仓库") : t("本地目录"), <code>{source.location}</code>],
    [t("Git 引用"), source.kind === "git" && (source.ref || "HEAD")], [t("子目录"), source.subdir],
    [t("本次提交"), source.commit && <code>{source.commit}</code>],
  ]} />;
}

export function SkillContents({ skill, preview }: { skill: SkillSnapshot; preview?: boolean }) {
  const text = useScrollableContent<HTMLPreElement>(skill.content);
  const body = skill.content !== undefined && <pre ref={text} className="skill-body" aria-label={t("技能正文")}>{skill.content}</pre>;
  return <>
    <Facts rows={[
      [t("当前提交"), !preview && skill.commit && <code>{skill.commit}</code>],
      [t("兼容环境"), skill.compatibility], [t("工具"), skill.tools?.join(t("，"))],
      [t("资源"), skill.resources?.join(t("，")) || (preview ? t("无") : undefined)],
    ]} />
    {preview && body ? <Disclosure label={t("查看技能正文")}>{body}</Disclosure> : body}
    <TechnicalFacts rows={[
      [t("版本 ID"), skill.id], ["SHA-256", skill.content_sha256], [t("来源地址"), skill.source_uri],
      [t("项目 ID"), skill.project_id], [t("频道 ID"), skill.channel_id],
    ]} />
  </>;
}

export function SkillRecord({ skill }: { skill: SkillSnapshot }) {
  const hasContent = skill.content !== undefined;
  return <>
    <div className="skill-identity">
      <h3>{skill.name}</h3>
      <span className="skill-source">{skillSource(skill)}</span>
    </div>
    {skill.description && <p className="skill-description">{skill.description}</p>}
    {skill.source_missing ? <AlertBanner size="sm" variant="warning"
      title={hasContent ? t("来源缺失，已保留当前版本") : t("来源缺失")}>
      {hasContent && t("此版本需按版本 ID 加载。")}
    </AlertBanner> : skill.conflict && <AlertBanner size="sm" variant="warning" title={t("名称冲突")} />}
    <SkillContents skill={skill} />
  </>;
}
