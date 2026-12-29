import { importKind, localWatch } from "../../api/skills";
import type { SkillLocation, SkillSnapshot } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { useScrollableContent } from "../../ui/useScrollableContent";
import { Facts, TechnicalFacts } from "../../ui/RecordDisplay";
import "./skill-record.css";

const sources = { builtin: "内置", user: "用户安装", native: "工具自带", project_draft: "项目草稿" };

export function skillSource(skill: SkillSnapshot) {
  const kind = importKind(skill);
  if (kind) return (skill.project_id ? "项目" : "工作区") + (kind === "git" ? " Git 导入" : "本地导入");
  return sources[skill.source] ?? "来源未知";
}

export const watchLabels = { watching: "监听中", update: "有更新", unavailable: "来源不可用" };

export function skillWarnings(skill: SkillSnapshot) {
  const state = skill.source_missing ? "来源缺失" : skill.conflict ? "名称冲突" : undefined;
  const watch = localWatch(skill);
  return [state, watch && watch !== "watching" && watchLabels[watch]].filter(value => typeof value === "string");
}

export function skillLabel(skill: SkillSnapshot) {
  return [skill.name, skillSource(skill), ...skillWarnings(skill)].join(" ");
}

export function SkillOrigin({ source }: { source: SkillLocation & { commit?: string } }) {
  return <Facts rows={[
    [source.kind === "git" ? "Git 仓库" : "本地目录", <code>{source.location}</code>],
    ["Git 引用", source.kind === "git" && (source.ref || "HEAD")], ["子目录", source.subdir],
    ["本次提交", source.commit && <code>{source.commit}</code>],
  ]} />;
}

export function SkillContents({ skill, preview }: { skill: SkillSnapshot; preview?: boolean }) {
  const text = useScrollableContent<HTMLPreElement>(skill.content);
  const body = skill.content !== undefined && <pre ref={text} className="skill-body" aria-label="技能正文">{skill.content}</pre>;
  return <>
    <Facts rows={[
      ["当前提交", !preview && skill.commit && <code>{skill.commit}</code>],
      ["兼容环境", skill.compatibility], ["工具", skill.tools?.join("，")],
      ["资源", skill.resources?.join("，") || (preview ? "无" : undefined)],
    ]} />
    {preview && body ? <Disclosure label="查看技能正文">{body}</Disclosure> : body}
    <TechnicalFacts rows={[
      ["版本 ID", skill.id], ["SHA-256", skill.content_sha256], ["来源地址", skill.source_uri],
      ["项目 ID", skill.project_id], ["频道 ID", skill.channel_id],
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
      title={hasContent ? "来源缺失，已保留当前版本" : "来源缺失"}>
      {hasContent && "此版本需按版本 ID 加载。"}
    </AlertBanner> : skill.conflict && <AlertBanner size="sm" variant="warning" title="名称冲突" />}
    <SkillContents skill={skill} />
  </>;
}
