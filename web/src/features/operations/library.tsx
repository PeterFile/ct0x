import { Fragment, useState } from "react";
import { useCatalog } from "../../api/queries";
import type {
  Artifact, ArtifactContent, ArtifactDiff, ArtifactReadGrant, ArtifactReadGrantInput, ArtifactVersion, Decision,
  ExperienceInput, Member, Message, MessageResult, ProjectExperience, PublishInput, RetireExperienceInput,
  Review, Scope, ShareExperienceInput, SkillInput, SkillSnapshot, Submission, Task, Thread,
} from "../../api/types";
import {
  artifactRef, channelPath, Check, Data, Facts, Field, Form, id, memberOptions, optional, PickList,
  projectPath, query, scopedQuery, Select, Submit, TechnicalFacts, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";
import { ChannelScopePicker, selectedChannelScope, sourceChannelFields, type ChannelSelection } from "./ChannelScopePicker";
import { ArtifactPreview } from "../chat/MessageContent";

type ViewProps = { context: PanelContext; write: Write };

export function Artifacts({ context, write }: ViewProps) {
  const path = channelPath(context.scope as Scope) + "/artifacts";
  const artifacts = usePage<Artifact>(context, path);
  const [selected, setSelected] = useState<string>();
  const artifact = artifacts.data?.items.find(item => item.id === selected);
  return <>
    {write.feedback}
    <ArtifactReadGrants context={context} write={write} />
    <div className="ops-split">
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
    </div>
  </>;
}

function ArtifactReadGrants({ context, write }: ViewProps) {
  const [opened, setOpened] = useState(false);
  const [selectedGrant, setSelectedGrant] = useState<string>();
  const target = channelPath(context.scope as Scope);
  const path = target + "/artifact-read-grants";
  const grants = usePage<ArtifactReadGrant>(context, opened ? path : "");
  const preview = opened ? grants.data?.items.find(grant => grant.id === selectedGrant && grant.status === "active") : undefined;
  return <details onToggle={event => {
    setOpened(event.currentTarget.open);
    if (!event.currentTarget.open) setSelectedGrant(undefined);
  }}>
    <summary>本频道的成果读取授权</summary>
    {opened && <section><Data {...grants}>
      {grants.data?.items.length ? grants.data.items.map(grant => <article key={grant.id}>
        <Facts rows={[
          ["接收话题", context.threads?.find(thread => thread.id === grant.thread_id)?.title],
          ["接收成员", context.members.find(member => member.id === grant.recipient_member_id)?.name],
          ["授权状态", grant.status === "active" ? "有效" : "已撤回"],
          ["授权时间", grant.created_at], ["撤回时间", grant.revoked_at],
        ]} />
        <TechnicalFacts rows={[
          ["授权 ID", grant.id], ["来源项目 ID", grant.source_project_id], ["来源频道 ID", grant.source_channel_id],
          ["成果 ID", grant.artifact_id], ["固定版本", grant.version_id],
          ["接收话题 ID", grant.thread_id], ["接收成员 ID", grant.recipient_member_id],
        ]} />
        {grant.status === "active" && <div className="ops-actions">
          <button type="button" onClick={() => setSelectedGrant(grant.id)}>查看授权成果</button>
          <button type="button" disabled={write.busy} onClick={async () => {
            const revoked = await write.send<ArtifactReadGrant>(path + "/" + id(grant.id), "DELETE", null, "成果读取授权已撤回。");
            if (revoked) setSelectedGrant(current => current === grant.id ? undefined : current);
          }}>撤回读取授权</button>
        </div>}
      </article>) : <p>此页没有显式读取授权。</p>}
      {grants.controls}
    </Data></section>}
    {preview && <ArtifactPreview key={preview.id} reference={{
      url: query(target + "/artifacts/" + id(preview.artifact_id) + "/versions/" + id(preview.version_id) + "/content", {
        thread_id: preview.thread_id, read_grant_id: preview.id,
      }), name: "已授权成果",
    }} onClose={() => setSelectedGrant(undefined)} />}
  </details>;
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
      ? "已发布成果。"
      : "版本冲突。已保留你的版本，可在版本列表中查看和比较。");
    if (result && draft) setDraft(undefined);
  }}>
    <Field label="成果名称" name="name" initial={artifact?.name} disabled={write.busy} required />
    <Field label="成果正文" name="content" disabled={write.busy} multiline required />
    <Submit label={artifact ? "发布成果版本" : "发布成果"} busy={write.busy} />
  </Form>;

  if (!artifact) return <details open><summary>发布成果</summary>{form}</details>;
  return <>
    <button type="button" aria-expanded={draft?.expanded ?? false} onClick={() => setDraft(current => current
      ? { ...current, expanded: !current.expanded }
      : { base: artifact.current_version_id, expanded: true })}>发布新版本</button>
    {draft && <div hidden={!draft.expanded}>{form}</div>}
  </>;
}

function artifactChatLink(name: string, content: ArtifactContent, endpoint: string) {
  const label = name.replace(/[\r\n]+/g, " ").replace(/[\\[\]]/g, character => "\\" + character);
  const image = content.encoding === "base64" && /\.(?:png|jpe?g|gif|webp|avif)$/i.test(name);
  return `${image ? "!" : ""}[${label}](${endpoint}/content)`;
}

function artifactVersionLabel(version: ArtifactVersion) {
  const createdAt = new Date(version.created_at);
  const created = Number.isFinite(createdAt.getTime()) ? createdAt.toLocaleString("zh-CN") : "";
  return [version.applied ? "已发布" : "冲突版本", created].filter(Boolean).join(" · ");
}

function ArtifactVersions({ artifact, path, context, write }: ViewProps & { artifact: Artifact; path: string }) {
  const versionPath = path + "/" + id(artifact.id) + "/versions";
  const versions = usePage<ArtifactVersion>(context, versionPath);
  const [selected, setSelected] = useState<string>();
  const [comparison, setComparison] = useState<{ target: string; base: string }>();
  const [previewVersion, setPreviewVersion] = useState<string>();
  const [sharing, setSharing] = useState(false);
  const version = selected ?? artifact.current_version_id;
  const versionEndpoint = version ? versionPath + "/" + id(version) : undefined;
  const content = useRead<ArtifactContent>(context, versionEndpoint && versionEndpoint + "/content");
  const diff = useRead<ArtifactDiff>(context, versionEndpoint && comparison?.target === version ?
    query(versionEndpoint + "/diff", { against: comparison.base }) : undefined);
  return <>
    <h3>{artifact.name}</h3>
    <Data {...versions}>
      <PickList items={versions.data?.items ?? []} selected={version} onPick={item => setSelected(item.id)}
        render={item => item.id === artifact.current_version_id ? `当前版本 · ${artifactVersionLabel(item)}` : artifactVersionLabel(item)}
        empty="尚无版本。" />
      {versions.controls}
    </Data>
    {version && <Data {...content}>{content.data && <>
      {versionEndpoint && context.onAttachToChat && <button type="button" onClick={() => {
        if (content.data) context.onAttachToChat?.(artifactChatLink(artifact.name, content.data, versionEndpoint));
      }}>引用到聊天</button>}
      <details>
        <summary>版本证据</summary>
        <Facts rows={[
          ["编辑基版", content.data.version.expected_version_id],
          ["发布时的当前版本", content.data.version.applied ? undefined : content.data.version.observed_version_id],
          ["SHA-256", content.data.version.blob_hash], ["字节数", content.data.version.size],
          ["作者", content.data.version.author_id], ["来源任务", content.data.version.task_id],
          ["来源操作", content.data.version.source_operation_id],
        ]} />
      </details>
      {content.data.encoding === "utf-8" ? <>
        <h4>版本正文</h4>
        <pre>{content.data.content}</pre>
      </> : versionEndpoint && <>
        <button type="button" onClick={() => setPreviewVersion(version)}>预览或下载</button>
        {previewVersion === version && <ArtifactPreview key={version}
          reference={{ url: versionEndpoint + "/content", name: artifact.name }}
          content={content.data} onClose={() => setPreviewVersion(undefined)} />}
      </>}
    </>}</Data>}
    {!!version && !!versions.data?.items.some(item => item.id !== version) && <Form key={version} onSubmit={data =>
      setComparison({ target: version, base: value(data, "against") })}>
      <Select name="against" label="对比基准版本" options={versions.data.items.filter(item => item.id !== version).map(item => [item.id, artifactVersionLabel(item)])} />
      <Submit label="查看版本差异" busy={false} />
    </Form>}
    {comparison?.target === version && <Data {...diff}>
      {diff.data && <><h4>版本差异</h4><pre>{diff.data.diff || "两个版本无文本差异。"}</pre></>}
    </Data>}
    {version && <details onToggle={event => {
      if (event.currentTarget.open) {
        setSelected(version);
        setSharing(true);
      }
    }}>
      <summary>授权读取此版本</summary>
      {sharing && <ShareArtifactVersion key={version} artifactId={artifact.id} version={version} context={context} write={write} />}
    </details>}
  </>;
}

function ShareArtifactVersion({ artifactId, version, context, write }: ViewProps & { artifactId: string; version: string }) {
  const source = context.scope as Scope;
  const [selection, setSelection] = useState<ChannelSelection>();
  const [threadChoice, setThreadChoice] = useState<readonly [string, string]>();
  const [memberChoice, setMemberChoice] = useState<string>();
  const target = selectedChannelScope(source, selection);
  const path = target ? channelPath(target) : "";
  const readThreads = !!path && (!!selection || !context.threads);
  const threads = usePage<Thread>(context, readThreads ? path + "/threads" : "");
  const members = usePage<Member>(context, path && selection ? path + "/members" : "");
  const availableThreads = readThreads ? threads.data?.items : context.threads;
  const threadID = threadChoice?.[0] ?? (selection ? "" : source.thread_id ?? "");
  const threadOptions = availableThreads?.map(thread => [thread.id, thread.title] as const) ?? [];
  if (threadID && !threadOptions.some(([key]) => key === threadID)) threadOptions.push(threadChoice ?? [threadID, "当前话题"]);
  const targetMembers = selection ? members.data?.items ?? [] : context.members;
  const memberChoices = selection && !threadID ? [] : memberOptions(targetMembers.filter(member => !member.thread_id || member.thread_id === threadID));
  const pickedMember = memberChoice ?? (!selection && memberChoices.length === 1 ? memberChoices[0][0] : "");
  const memberID = memberChoices.some(([key]) => key === pickedMember) ? pickedMember : "";

  return <Form onSubmit={() => {
    if (!target || !threadID || !memberID) return;
    const body: ArtifactReadGrantInput = {
      ...sourceChannelFields(source, target), artifact_id: artifactId, version_id: version,
      thread_id: threadID, recipient_member_id: memberID,
    };
    return write.send<ArtifactReadGrant>(path + "/artifact-read-grants", "POST", body, "已授权读取所选版本。");
  }}>
    <ChannelScopePicker context={context} mode="target" selection={selection} onChange={next => {
      setSelection(next);
      setThreadChoice(undefined);
      setMemberChoice(undefined);
    }} />
    {target && <>
      <Select label="分享话题" name="thread_id" options={threadOptions} selected={threadID} placeholder="选择话题" required
        onChange={next => {
          setThreadChoice(threadOptions.find(([key]) => key === next) ?? ["", ""]);
          if (threadID || memberChoice !== undefined) setMemberChoice("");
        }} />
      {readThreads && <Data {...threads}>{threads.controls}</Data>}
      <Select label="接收成员" name="recipient_member_id" options={memberChoices} selected={memberID} placeholder="选择成员"
        onChange={setMemberChoice} required />
      {selection && <Data {...members}>{members.controls}</Data>}
    </>}
    <Submit label="确认只读分享" busy={write.busy || !target || !threadID || !memberID} />
  </Form>;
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
          render={item => `${item.name} · ${sources[item.source]}${item.source_missing ? " · 已归档" : item.conflict ? " · 名称冲突" : ""}`}
          empty="没有匹配的技能。" />
        {skills.controls}
      </Data>
      {context.scope?.channel_id && <button type="button" onClick={() => setSelected(undefined)}>新建技能草稿</button>}
    </section>
    <section aria-label="技能详情">
      {selected ? <Data {...detail}>{skill && <>
        <h3>{skill.name}</h3><p>{skill.description}</p>
        {skill.source_missing && <p>此版本需按快照 ID 加载。</p>}
        <Facts rows={[
          ["来源", sources[skill.source]], ["兼容环境", skill.compatibility],
          ["工具", skill.tools?.join("，")], ["资源", skill.resources?.join("，")],
        ]} />
        <TechnicalFacts rows={[
          ["快照 ID", skill.id], ["SHA-256", skill.content_sha256], ["来源地址", skill.source_uri],
          ["项目 ID", skill.project_id], ["频道 ID", skill.channel_id],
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
      {item ? <ExperienceDetails key={item.id} item={item} path={path} context={context} write={write} /> : scope.channel_id ?
        <NewExperience context={context} write={write} scope={scope} path={path}
          onSaved={record => { setKeyword(""); setSelected(record.id); }} /> : <p>打开来源频道后登记经验。</p>}
    </section>
  </div>;
}

function NewExperience({ context, write, scope, path, onSaved }: ViewProps & {
  scope: Scope; path: string; onSaved: (record: ProjectExperience) => void;
}) {
  const threads = usePage<Thread>(context, channelPath(scope) + "/threads");
  const [selection, setSelection] = useState<Thread | null>();
  const thread = selection === undefined ? threads.data?.items.find(item => item.id === scope.thread_id) : selection ?? undefined;
  const sourceScope = { ...scope, thread_id: thread?.id };
  return <Form onSubmit={async data => {
    if (!thread || !scope.channel_id) return;
    const body: ExperienceInput = {
      channel_id: scope.channel_id, thread_id: thread.id,
      problem: value(data, "problem"), decision: value(data, "decision"), component: value(data, "component"),
      applicable_version: value(data, "applicable_version"), conditions: optional(data, "conditions"),
      original_message_id: value(data, "original_message_id"), confirmation_message_id: optional(data, "confirmation_message_id"),
      ...experienceSources(data),
    };
    const result = await write.send<ProjectExperience>(path, "POST", body, "项目经验已保存。");
    if (result) onSaved(result);
  }}>
    <SourceSelect name="thread_id" label="来源话题" items={threads.data?.items ?? []} selected={thread}
      onPick={item => setSelection(item ?? null)} describe={item => item.title} required />
    {threads.error && <p role="alert">{threads.error}</p>}
    {threads.controls}
    <Field label="问题" name="problem" required />
    <Field label="确认的结论" name="decision" required multiline />
    <Field label="适用组件" name="component" required />
    <Field label="适用版本" name="applicable_version" required />
    <Field label="适用或失效条件" name="conditions" multiline />
    {thread && <Fragment key={thread.id}>
      <ExperienceMessages scope={sourceScope} context={context} />
      <ProvenanceFields scope={sourceScope} context={context} />
    </Fragment>}
    <Submit label="保存项目经验" busy={write.busy || !thread} />
  </Form>;
}

function experienceSources(data: FormData) {
  return {
    review_id: optional(data, "review_id"), submission_id: optional(data, "submission_id"),
    task_id: optional(data, "task_id"), artifact: artifactRef(data),
  };
}

function SourceSelect<T extends { id: string }>({ name, label, items, selected, onPick, describe, required }: {
  name: string; label: string; items: T[]; selected?: T; onPick: (item?: T) => void; describe: (item: T) => string; required?: boolean;
}) {
  const options = selected && !items.some(item => item.id === selected.id) ? [selected, ...items] : items;
  return <label>{label}<select name={name} value={selected?.id ?? ""} required={required}
    onChange={event => onPick(options.find(item => item.id === event.currentTarget.value))}>
    <option value="">请选择</option>
    {options.map(item => <option key={item.id} value={item.id}>{describe(item)}</option>)}
  </select></label>;
}

function ExperienceMessages({ scope, context, retiring }: { scope: Scope; context: PanelContext; retiring?: boolean }) {
  const history = usePage<Message>(context, query(channelPath(scope) + "/history", { thread_id: scope.thread_id }));
  const [original, setOriginal] = useState<Message>();
  const [confirmed, setConfirmed] = useState<Message>();
  const messages = (history.data?.items ?? []).filter(message => message.project_id === scope.project_id &&
    message.channel_id === scope.channel_id && message.thread_id === scope.thread_id &&
    (message.effective_thread_id ?? message.thread_id) === scope.thread_id);
  const policyReplies = new Map<string, Message>();
  for (const message of messages) {
    if (message.sender_id === "user" && message.source_kind === "local_user_policy" && message.reply_to_message_id) {
      policyReplies.set(message.id, message);
    }
  }
  const receiptPath = scope.channel_id && scope.thread_id && policyReplies.size ? query("/api/v1/me/pending-decisions", {
    status: "answered", project_id: scope.project_id, channel_id: scope.channel_id, thread_id: scope.thread_id,
  }) : "";
  const receipts = useCatalog<Decision>(receiptPath, context.revision, context.request);
  const verifiedAnswers = new Set<string>();
  for (const receipt of receipts.data ?? []) {
    if (!receipt.answer_message_id) continue;
    const message = policyReplies.get(receipt.answer_message_id);
    if (message && receipt.status === "answered" && receipt.project_id === scope.project_id &&
      receipt.channel_id === scope.channel_id && receipt.thread_id === scope.thread_id &&
      receipt.source_message_id === message.reply_to_message_id && receipt.answer_text === message.content) {
      verifiedAnswers.add(message.id);
    }
  }
  const originals = messages.filter(message => message.source_kind !== "local_user_policy" || verifiedAnswers.has(message.id));
  const confirmations = originals.filter(message => message.sender_id === "user" &&
    (message.source_kind === "local_user_chat" || message.source_kind === "local_user_policy"));
  function describe(message: Message) {
    const author = message.sender_id === "user" ? "你" : context.members.find(member => member.id === message.sender_id)?.name ?? "系统或成员";
    const text = message.content.trim().replace(/\s+/g, " ").slice(0, 120);
    return `${author} · ${text}`;
  }
  return <>
    {retiring ?
      <SourceSelect name="retirement_message_id" label="停用决定消息" items={confirmations} selected={confirmed}
        onPick={setConfirmed} describe={describe} required /> : <>
        <SourceSelect name="original_message_id" label="原始消息" items={originals} selected={original} onPick={setOriginal} describe={describe} required />
        <SourceSelect name="confirmation_message_id" label="确认消息" items={confirmations} selected={confirmed} onPick={setConfirmed} describe={describe} />
      </>}
    {receiptPath && <Data data={receipts.data} error={receipts.error}>{null}</Data>}
    <Data {...history}>
      {(!receiptPath || receipts.data) && !(retiring ? confirmations : originals).length && <p>此页没有可选的来源消息。</p>}
    </Data>
    {history.controls}
  </>;
}

function ProvenanceFields({ scope, context, retiring, onLinkedChange }: {
  scope: Scope; context: PanelContext; retiring?: boolean; onLinkedChange?: (linked: boolean) => void;
}) {
  const channel = channelPath(scope);
  const [opened, setOpened] = useState(false);
  const [task, setTask] = useState<Task>();
  const [receipt, setReceipt] = useState<{ id: string; submission: Submission }>();
  const [artifact, setArtifact] = useState<Artifact>();
  const [version, setVersion] = useState<ArtifactVersion>();
  const thread = { thread_id: scope.thread_id };
  const tasks = usePage<Task>(context, opened ? query(channel + "/tasks", thread) : "");
  const taskPath = task ? channel + "/tasks/" + id(task.id) : "";
  const submissions = usePage<Submission>(context, taskPath ? query(taskPath + "/submissions", thread) : "");
  const reviews = usePage<Review>(context, taskPath ? query(taskPath + "/reviews", thread) : "");
  const accepted = (reviews.data?.items ?? []).flatMap(review => {
    if (review.outcome !== "accepted" || review.reviewed_by !== "user") return [];
    const submission = submissions.data?.items.find(item => item.id === review.submission_id);
    if (!submission || (retiring && !submission.artifacts?.length)) return [];
    return [{ id: review.id, submission }];
  });
  const artifacts = usePage<Artifact>(context, opened && (!retiring || receipt) ? channel + "/artifacts" : "");
  const versions = usePage<ArtifactVersion>(context, artifact ? channel + "/artifacts/" + id(artifact.id) + "/versions" : "");
  const artifactOptions = (artifacts.data?.items ?? []).filter(item => !receipt ||
    receipt.submission.artifacts?.some(ref => ref.artifact_id === item.id));
  const versionOptions = (versions.data?.items ?? []).filter(item => !receipt ||
    receipt.submission.artifacts?.some(ref => ref.artifact_id === artifact?.id && ref.version_id === item.id));
  return <details onToggle={event => { if (event.currentTarget.open) setOpened(true); }}>
    <summary>关联任务与成果证据</summary>
    {opened && <>
      <SourceSelect name="task_id" label="来源任务" items={tasks.data?.items ?? []} selected={task} describe={item => item.title}
        onPick={item => { setTask(item); setReceipt(undefined); setArtifact(undefined); setVersion(undefined); onLinkedChange?.(Boolean(item)); }} />
      {tasks.controls}
      {task && <>
        <SourceSelect name="review_id" label="已接纳提交" items={accepted} selected={receipt} required={retiring}
          describe={item => item.submission.summary} onPick={item => { setReceipt(item); setArtifact(undefined); setVersion(undefined); }} />
        <input type="hidden" name="submission_id" value={receipt?.submission.id ?? ""} />
        {retiring && submissions.data && reviews.data && accepted.length === 0 &&
          <p>此任务没有带成果版本的已接纳提交，停用时可不关联任务证据。</p>}
        {submissions.controls}{reviews.controls}
      </>}
      {(!retiring || receipt) && <>
        <SourceSelect name="artifact_id" label="来源成果" items={artifactOptions} selected={artifact} required={retiring}
          onPick={item => { setArtifact(item); setVersion(undefined); }} describe={item => item.name} />
        {artifacts.controls}
        {artifact && <>
          <SourceSelect name="version_id" label="成果版本" items={versionOptions} selected={version} onPick={setVersion} required
            describe={item => `${item.applied ? "版本" : "冲突版本"} · ${new Date(item.created_at).toLocaleString("zh-CN")}`} />
          {versions.controls}
        </>}
      </>}
      {[tasks.error, submissions.error, reviews.error, artifacts.error, versions.error].filter(Boolean).map((error, index) =>
        <p key={index} role="alert">{error}</p>)}
    </>}
  </details>;
}

function ExperienceDetails({ item, path, context, write }: ViewProps & { item: ProjectExperience; path: string }) {
  const retired = item.retirement;
  const scope: Scope = { project_id: item.project_id, channel_id: item.channel_id, thread_id: item.thread_id };
  const [linkedRetirement, setLinkedRetirement] = useState(false);
  function sourceMessage(label: string, message_id?: string) {
    if (!message_id || !context.onMessageJump) return undefined;
    return <button type="button" onClick={() => context.onMessageJump?.({ project_id: item.project_id, channel_id: item.channel_id, message_id })}>
      {label}
    </button>;
  }
  return <>
    <h3>{item.problem}</h3><p>{item.decision}</p>
    <Facts rows={[
      ["适用组件", item.component], ["适用版本", item.applicable_version], ["适用条件", item.conditions],
      ["原始消息", sourceMessage("查看原始消息", item.original_message_id)],
      ["确认消息", sourceMessage("查看确认消息", item.confirmation_message_id)], ["确认时间", item.confirmed_at], ["收录时间", item.selected_at],
      ["停用时间", item.retired_at], ["停用消息", sourceMessage("查看停用消息", retired?.retirement_message_id)], ["替代版本", retired?.replacement_version],
    ]} />
    <TechnicalFacts rows={[
      ["经验 ID", item.id], ["项目 ID", item.project_id], ["频道 ID", item.channel_id], ["话题 ID", item.thread_id],
      ["原始消息 ID", item.original_message_id], ["确认消息 ID", item.confirmation_message_id],
      ["来源任务", item.task_id], ["来源提交", item.submission_id], ["来源验收", item.review_id],
      ["来源成果", item.artifact?.artifact_id], ["来源成果版本", item.artifact?.version_id],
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
        <ExperienceMessages scope={scope} context={context} retiring />
        <Field label="替代版本" name="replacement_version" required={linkedRetirement} />
        <ProvenanceFields scope={scope} context={context} retiring onLinkedChange={setLinkedRetirement} />
        <Submit label="确认停用经验" busy={write.busy} />
      </Form>
    </details>}
    {context.members.length > 0 && <ShareExperience item={item} scope={scope} path={path} context={context} write={write} />}
  </>;
}

function ShareExperience({ item, scope, path, context, write }: ViewProps & { item: ProjectExperience; scope: Scope; path: string }) {
  const [opened, setOpened] = useState(false);
  const [target, setTarget] = useState<Thread>();
  const threads = usePage<Thread>(context, opened ? channelPath(scope) + "/threads" : "");
  const recipients = memberOptions(context.members.filter(member => !member.task_id && (!member.thread_id || member.thread_id === target?.id)));
  return <details onToggle={event => { if (event.currentTarget.open) setOpened(true); }}>
    <summary>发送给其他话题</summary>
    {opened && <Form onSubmit={data => {
      const body: ShareExperienceInput = { thread_id: value(data, "thread_id"), recipient_member_id: value(data, "recipient_member_id") };
      return write.send<MessageResult>(path + "/" + id(item.id) + "/share", "POST", body, "所选经验已排队投递。");
    }}>
      <SourceSelect name="thread_id" label="接收话题" items={(threads.data?.items ?? []).filter(thread => thread.id !== item.thread_id)}
        selected={target} onPick={setTarget} describe={thread => thread.title} required />
      {threads.error && <p role="alert">{threads.error}</p>}
      {threads.controls}
      <Select key={target?.id} name="recipient_member_id" label="接收成员" options={recipients} placeholder="选择成员" required />
      <Submit label="发送此经验" busy={write.busy || !target || !recipients.length} />
    </Form>}
  </details>;
}
