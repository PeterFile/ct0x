import { Fragment, useState } from "react";
import type {
  Artifact, ArtifactContent, ArtifactDiff, ArtifactReadGrant, ArtifactReadGrantInput, ArtifactVersion,
  ExperienceInput, ProjectExperience, PublishInput, RetireExperienceInput, Scope, SkillInput, SkillSnapshot, Thread,
} from "../../api/types";
import {
  artifactRef, ArtifactFields, channelPath, Check, Data, Facts, Field, Form, id, memberOptions, optional, PickList,
  projectPath, query, scopedQuery, Select, Submit, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";

type ViewProps = { context: PanelContext; write: Write };

export function Artifacts({ context, write }: ViewProps) {
  const path = channelPath(context.scope as Scope) + "/artifacts";
  const artifacts = usePage<Artifact>(context, path);
  const [selected, setSelected] = useState<string>();
  const artifact = artifacts.data?.items.find(item => item.id === selected);
  return <div className="ops-split">
    <section aria-label="成果列表">
      <Data {...artifacts}>
        <PickList items={artifacts.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)}
          render={item => item.name} empty="当前频道没有成果。" />
        {artifacts.controls}
      </Data>
      <button type="button" onClick={() => setSelected(undefined)}>发布新成果</button>
    </section>
    <section aria-label={artifact ? "成果详情" : "发布成果"}>
      <Fragment key={artifact?.id ?? "new"}>
        {artifact && <ArtifactVersions artifact={artifact} path={path} context={context} write={write} />}
        <ArtifactPublisher artifact={artifact} path={path} write={write} />
      </Fragment>
    </section>
  </div>;
}

function ArtifactPublisher({ artifact, path, write }: { artifact?: Artifact; path: string; write: Write }) {
  const [draft, setDraft] = useState<{ base: string; expanded: boolean }>();
  const form = <Form onSubmit={async data => {
    if (artifact && !draft) return;
    const body: PublishInput = {
      artifact_id: artifact?.id, name: value(data, "name"), content: String(data.get("content") ?? ""),
      expected_version_id: draft?.base,
    };
    const result = await write.send<ArtifactVersion>(path, "POST", body, version => version.applied
      ? `已发布成果版本 ${version.id}。`
      : `版本冲突。已保留你的版本 ${version.id}，可在版本列表中查看和比较。`);
    if (result && draft) setDraft(undefined);
  }}>
    {draft && <Facts rows={[["编辑基版", draft.base]]} />}
    <Field label="成果名称" name="name" initial={artifact?.name} disabled={write.busy} required />
    <Field label="成果正文" name="content" disabled={write.busy} multiline required />
    <Submit label={artifact ? "发布成果版本" : "发布成果"} busy={write.busy} />
  </Form>;

  if (!artifact) return <details open><summary>发布成果</summary>{write.feedback}{form}</details>;
  return <>
    {write.feedback}
    <button type="button" aria-expanded={draft?.expanded ?? false} onClick={() => setDraft(current => current
      ? { ...current, expanded: !current.expanded }
      : { base: artifact.current_version_id, expanded: true })}>发布新版本</button>
    {draft && <div hidden={!draft.expanded}>{form}</div>}
  </>;
}

function ArtifactVersions({ artifact, path, context, write }: ViewProps & { artifact: Artifact; path: string }) {
  const versionPath = path + "/" + id(artifact.id) + "/versions";
  const versions = usePage<ArtifactVersion>(context, versionPath);
  const [selected, setSelected] = useState<string>();
  const [comparison, setComparison] = useState<{ target: string; base: string }>();
  const version = selected ?? artifact.current_version_id;
  const versionEndpoint = version ? versionPath + "/" + id(version) : undefined;
  const content = useRead<ArtifactContent>(context, versionEndpoint && versionEndpoint + "/content");
  const diff = useRead<ArtifactDiff>(context, versionEndpoint && comparison?.target === version ?
    query(versionEndpoint + "/diff", { against: comparison.base }) : undefined);
  const members = memberOptions(context.members);
  const threads = usePage<Thread>(context, channelPath(context.scope as Scope) + "/threads");
  const activeThread = context.scope?.thread_id;
  const threadOptions = threads.data?.items.map(thread => [thread.id, thread.title] as const) ?? [];
  if (activeThread && !threadOptions.some(([key]) => key === activeThread)) threadOptions.push([activeThread, "当前话题"]);
  return <>
    <h3>{artifact.name}</h3>
    <Facts rows={[["成果 ID", artifact.id], ["当前版本", artifact.current_version_id]]} />
    <Data {...versions}>
      <PickList items={versions.data?.items ?? []} selected={version} onPick={item => setSelected(item.id)}
        render={item => `${item.id} · ${item.created_at}${item.applied ? "" : " · 冲突版本"}`} empty="尚无版本。" />
      {versions.controls}
    </Data>
    {version && <Data {...content}>{content.data && <>
      <Facts rows={[
        ["编辑基版", content.data.version.expected_version_id],
        ["发布时的当前版本", content.data.version.applied ? undefined : content.data.version.observed_version_id],
        ["SHA-256", content.data.version.blob_hash], ["字节数", content.data.version.size],
        ["作者", content.data.version.author_id], ["来源任务", content.data.version.task_id],
        ["来源操作", content.data.version.source_operation_id],
      ]} />
      <h4>{content.data.encoding === "utf-8" ? "版本正文" : "版本正文（Base64）"}</h4>
      <pre>{content.data.content}</pre>
    </>}</Data>}
    {!!version && !!versions.data?.items.some(item => item.id !== version) && <Form key={version} onSubmit={data =>
      setComparison({ target: version, base: value(data, "against") })}>
      <Select name="against" label="对比基准版本" options={versions.data.items.filter(item => item.id !== version).map(item => [item.id, item.id])} />
      <Submit label="查看版本差异" busy={false} />
    </Form>}
    {comparison?.target === version && <Data {...diff}>
      {diff.data && <><h4>版本差异</h4><pre>{diff.data.diff || "两个版本无文本差异。"}</pre></>}
    </Data>}
    {version && <details><summary>授权读取此版本</summary>
      {threads.error && <p role="alert">{threads.error}</p>}
      {threads.controls}
      <Form key={version} onSubmit={data => {
        const body: ArtifactReadGrantInput = {
          artifact_id: artifact.id, version_id: version, thread_id: value(data, "thread_id"),
          recipient_member_id: value(data, "recipient_member_id"),
        };
        if (!body.thread_id || !body.recipient_member_id) return;
        return write.send<ArtifactReadGrant>(channelPath(context.scope as Scope) + "/artifact-read-grants", "POST", body,
          result => `已授权读取版本 ${result.version_id}。`);
      }}>
        <Select label="分享话题" name="thread_id" options={threadOptions} initial={activeThread} placeholder="选择话题" required />
        <Select label="接收成员" name="recipient_member_id" options={members} initial={members.length === 1 ? members[0][0] : undefined} placeholder="选择成员" required />
        <Submit label="确认只读分享" busy={write.busy || !threadOptions.length || !members.length} />
      </Form>
    </details>}
  </>;
}

const sources = { builtin: "内置", user: "用户安装", native: "CLI 原生", project_draft: "项目草稿" };

export function Skills({ context, write }: ViewProps) {
  const path = "/api/v1/skills";
  const [keyword, setKeyword] = useState("");
  const [selected, setSelected] = useState<string>();
  const skills = usePage<SkillSnapshot>(context, query(path, {
    project_id: context.scope?.project_id, channel_id: context.scope?.channel_id, q: keyword,
  }));
  const detail = useRead<SkillSnapshot>(context, selected ? scopedQuery(path + "/" + id(selected), context.scope) : undefined);
  const skill = detail.data;
  return <div className="ops-split">
    <section aria-label="技能列表">
      <Form onSubmit={data => { setKeyword(value(data, "q")); setSelected(undefined); }}>
        <Field label="技能关键词" name="q" />
        <Submit label="搜索技能" busy={false} />
      </Form>
      <Data {...skills}>
        <PickList items={skills.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)}
          render={item => `${item.name} · ${sources[item.source]}${item.conflict ? " · 名称冲突" : ""}`} empty="没有匹配的技能。" />
        {skills.controls}
      </Data>
      {context.scope?.channel_id && <button type="button" onClick={() => setSelected(undefined)}>新建技能草稿</button>}
    </section>
    <section aria-label="技能详情">
      {selected ? <Data {...detail}>{skill && <>
        <h3>{skill.name}</h3><p>{skill.description}</p>
        <Facts rows={[
          ["来源", sources[skill.source]], ["来源地址", skill.source_uri], ["SHA-256", skill.content_sha256],
          ["项目", skill.project_id], ["频道", skill.channel_id], ["兼容环境", skill.compatibility],
          ["工具", skill.tools?.join("，")], ["资源", skill.resources?.join("，")],
        ]} />
        {skill.content !== undefined && <pre>{skill.content}</pre>}
        {skill.source === "project_draft" && skill.content !== undefined && <details><summary>提升为全局技能</summary>
          <Form onSubmit={async () => {
            const body: SkillInput = {
              name: skill.name, content: "", project_id: skill.project_id, channel_id: skill.channel_id, promote_from: skill.id,
            };
            const result = await write.send<SkillSnapshot>(path, "POST", body, "已保存为全局复用技能。");
            if (result) setSelected(result.id);
          }}>
            <Check label="确认允许在全局技能库复用此正文" name="confirm" required />
            <Submit label="确认提升" busy={write.busy} />
          </Form>
        </details>}
      </>}</Data> : context.scope?.channel_id ? <Form onSubmit={async data => {
        const body: SkillInput = {
          name: value(data, "name"), content: String(data.get("content") ?? ""),
          project_id: context.scope?.project_id, channel_id: context.scope?.channel_id,
        };
        const result = await write.send<SkillSnapshot>(path, "POST", body, "技能草稿已保存。");
        if (result) setSelected(result.id);
      }}>
        <Field name="name" label="技能名称" required />
        <Field name="content" label="SKILL.md 正文" multiline required />
        <Submit label="保存频道技能草稿" busy={write.busy} />
      </Form> : <p>选择技能查看正文。打开频道后可保存技能草稿。</p>}
    </section>
  </div>;
}

export function Experiences({ context, write }: ViewProps) {
  const scope = context.scope as Scope;
  const path = projectPath(scope) + "/project-experiences";
  const [keyword, setKeyword] = useState("");
  const [selected, setSelected] = useState<string>();
  const experiences = usePage<ProjectExperience>(context, query(path, { channel_id: scope.channel_id, q: keyword }));
  const item = experiences.data?.items.find(experience => experience.id === selected);
  return <div className="ops-split">
    <section aria-label="经验列表">
      <Form onSubmit={data => { setKeyword(value(data, "q")); setSelected(undefined); }}>
        <Field label="问题、组件或版本" name="q" />
        <Submit label="搜索项目经验" busy={false} />
      </Form>
      <Data {...experiences}>
        <PickList items={experiences.data?.items ?? []} selected={selected} onPick={record => setSelected(record.id)}
          render={record => `${record.problem} · ${record.applicable_version}${record.retired_at ? " · 已停用" : ""}`} empty="没有匹配的项目经验。" />
        {experiences.controls}
      </Data>
      {scope.channel_id && <button type="button" onClick={() => setSelected(undefined)}>新建经验</button>}
    </section>
    <section aria-label="经验详情">
      {item ? <ExperienceDetails key={item.id} item={item} path={path} write={write} /> : scope.channel_id ?
        <Form onSubmit={async data => {
          const body: ExperienceInput = {
            channel_id: scope.channel_id as string, thread_id: value(data, "thread_id"),
            problem: value(data, "problem"), decision: value(data, "decision"), component: value(data, "component"),
            applicable_version: value(data, "applicable_version"), conditions: optional(data, "conditions"),
            original_message_id: value(data, "original_message_id"), confirmation_message_id: optional(data, "confirmation_message_id"),
            ...experienceSources(data),
          };
          const result = await write.send<ProjectExperience>(path, "POST", body, "项目经验已保存。");
          if (result) { setKeyword(""); setSelected(result.id); }
        }}>
          <Field label="来源话题 ID" name="thread_id" initial={scope.thread_id} required />
          <Field label="问题" name="problem" required />
          <Field label="确认的结论" name="decision" required multiline />
          <Field label="适用组件" name="component" required />
          <Field label="适用版本" name="applicable_version" required />
          <Field label="适用或失效条件" name="conditions" multiline />
          <Field label="原始消息 ID" name="original_message_id" required />
          <Field label="确认消息 ID" name="confirmation_message_id" />
          <ProvenanceFields />
          <Submit label="保存项目经验" busy={write.busy} />
        </Form> : <p>打开来源频道后登记经验。</p>}
    </section>
  </div>;
}

function experienceSources(data: FormData) {
  return {
    review_id: optional(data, "review_id"), submission_id: optional(data, "submission_id"),
    task_id: optional(data, "task_id"), artifact: artifactRef(data),
  };
}

function ProvenanceFields() {
  return <details><summary>关联任务与成果证据</summary>
    <Field label="任务 ID" name="task_id" /><Field label="提交 ID" name="submission_id" />
    <Field label="验收记录 ID" name="review_id" /><ArtifactFields />
  </details>;
}

function ExperienceDetails({ item, path, write }: { item: ProjectExperience; path: string; write: Write }) {
  const retired = item.retirement;
  return <>
    <h3>{item.problem}</h3><p>{item.decision}</p>
    <Facts rows={[
      ["适用组件", item.component], ["适用版本", item.applicable_version], ["适用条件", item.conditions],
      ["来源频道", item.channel_id], ["来源话题", item.thread_id], ["原始消息", item.original_message_id],
      ["确认消息", item.confirmation_message_id], ["确认时间", item.confirmed_at], ["收录时间", item.selected_at],
      ["来源任务", item.task_id], ["来源提交", item.submission_id], ["来源验收", item.review_id],
      ["来源成果", item.artifact?.artifact_id], ["来源成果版本", item.artifact?.version_id],
      ["停用时间", item.retired_at], ["停用消息", retired?.retirement_message_id], ["替代版本", retired?.replacement_version],
      ["停用任务", retired?.task_id], ["停用提交", retired?.submission_id], ["停用验收", retired?.review_id],
      ["替代成果", retired?.artifact?.artifact_id], ["替代成果版本", retired?.artifact?.version_id],
    ]} />
    {!item.retired_at && <details><summary>停用经验</summary>
      <Form onSubmit={data => {
        const body: RetireExperienceInput = {
          retirement_message_id: value(data, "retirement_message_id"), replacement_version: optional(data, "replacement_version"),
          ...experienceSources(data),
        };
        return write.send(path + "/" + id(item.id) + "/retire", "POST", body, "经验已停用，来源与原结论仍可查看。");
      }}>
        <Field label="停用决定消息 ID" name="retirement_message_id" required />
        <Field label="替代版本" name="replacement_version" />
        <ProvenanceFields />
        <Submit label="确认停用经验" busy={write.busy} />
      </Form>
    </details>}
  </>;
}
