import type { SkillSnapshot } from "../../api/types";
import { useScrollableContent } from "../../ui/useScrollableContent";
import { Facts, TechnicalFacts } from "../../ui/RecordDisplay";
import "./skill-record.css";

const sources = { builtin: "内置", user: "用户安装", native: "CLI 原生", project_draft: "项目草稿" };

export function skillSource(skill: SkillSnapshot) {
  return sources[skill.source] ?? "来源未知";
}

export function skillLabel(skill: SkillSnapshot) {
  const state = skill.source_missing ? "来源缺失" : skill.conflict ? "名称冲突" : undefined;
  return [skill.name, skillSource(skill), state].filter(Boolean).join(" · ");
}

export function SkillRecord({ skill }: { skill: SkillSnapshot }) {
  const text = useScrollableContent<HTMLPreElement>(skill.content);
  const hasContent = skill.content !== undefined;
  return <>
    <div className="skill-identity">
      <h3>{skill.name}</h3>
      <span className="skill-source">{skillSource(skill)}</span>
    </div>
    {skill.description && <p className="skill-description">{skill.description}</p>}
    {skill.source_missing ? <p className="skill-notice">
      <span>{hasContent ? "来源缺失 · 快照保留" : "来源缺失"}</span>
      {hasContent && <span>此版本需按快照 ID 加载。</span>}
    </p> : skill.conflict && <p className="skill-notice">名称冲突</p>}
    {(skill.compatibility || skill.tools?.length || skill.resources?.length) ? <Facts rows={[
      ["兼容环境", skill.compatibility], ["工具", skill.tools?.join("，")], ["资源", skill.resources?.join("，")],
    ]} /> : null}
    {hasContent && <pre ref={text} className="skill-body" aria-label="技能正文">{skill.content}</pre>}
    <TechnicalFacts rows={[
      ["快照 ID", skill.id], ["SHA-256", skill.content_sha256], ["来源地址", skill.source_uri],
      ["项目 ID", skill.project_id], ["频道 ID", skill.channel_id],
    ]} />
  </>;
}
