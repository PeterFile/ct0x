import { useEffect, useRef, useState } from "react";
import { directPath, validId } from "../../api/directChats";
import { useCatalog } from "../../api/queries";
import type { Bot, DirectActivity, Message, Page, SkillDraftJob, SkillDraftRequest, SkillSnapshot } from "../../api/types";
import { t } from "../../i18n/ops";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Form, SelectField, value } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { Textarea } from "../../ui/Textarea";
import { type PanelContext, type Write } from "./shared";

type Props = { context: PanelContext; write: Write; onSaved: (id: string) => void };
type Draft = { name: string; description: string; content: string };
export type SkillCreation =
  | { mode: "prompt"; bot: string; description: string }
  | { mode: "job"; job: SkillDraftJob; description: string }
  | { mode: "review"; draft: Draft };
export type SkillCreator = { value?: SkillCreation; change: (next?: SkillCreation) => void };

function reviewDraft(text: string): Draft {
  const [title, ...lines] = text.trim().split(/\r?\n/);
  const name = title.replace(/^#\s+/, "").trim();
  const [description, ...instructions] = lines.join("\n").trim().split("\n");
  return /^[a-z0-9]+(-[a-z0-9]+)*$/.test(name) && description && instructions.join("").trim() ?
    { name, description, content: instructions.join("\n").trim() } : { name: "", description: "", content: text };
}

export function SkillAuthor({ context, write, onSaved, original, creator }: Props & (
  { original: SkillSnapshot; creator?: never } | { creator: SkillCreator; original?: never }
)) {
  const state = creator?.value;
  const change = creator?.change;
  const prompt = state?.mode === "prompt" ? state : { mode: "prompt" as const, bot: "", description: "" };
  const draft = state?.mode === "review" ? state.draft : original;
  const job = state?.mode === "job" ? state.job : undefined;
  const [attempt, setAttempt] = useState(0);
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  const bots = useCatalog<Bot>(draft || job ? "" : "/api/v1/bots", context.revision + retry, context.request);
  const composing = useRef(false);
  const blocked = !!context.readOnly || write.busy;
  const { request } = context;

  useEffect(() => {
    if (!job) return;
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout>;
    const path = directPath(job.chat_id);
    let queries = 0;
    async function check(current: SkillDraftJob) {
      try {
        const activity = await request<DirectActivity>(path + "/activity", { signal });
        if (signal.aborted) return;
        if (activity.turn_id !== current.turn_id) throw new Error();
        if (activity.state === "queued" || activity.state === "starting" || activity.state === "running") {
          if (++queries >= 40) return setError(t("草稿仍在生成，可稍后重新检查，也可在私聊查看进度。"));
          timer = setTimeout(() => void check(current), 1500);
          return;
        }
        if (activity.state !== "succeeded" || !validId(activity.message_id)) throw new Error();
        const page = await request<Page<Message>>(path + "/messages?message_id=" + encodeURIComponent(activity.message_id), { signal });
        const result = page.items.find(item => item.id === activity.message_id && item.direct_chat_id === current.chat_id &&
          item.sender_id === current.bot_id && item.source_kind === "member" && !item.inherited_author && item.content?.trim());
        if (!result) throw new Error();
        if (!signal.aborted) change?.({ mode: "review", draft: reviewDraft(result.content) });
      } catch {
        if (!signal.aborted) setError(t("无法确认生成结果。请在私聊查看，重新检查不会重复生成。"));
      }
    }
    void check(job);
    return () => { controller.abort(); clearTimeout(timer); };
  }, [request, job, attempt, change]);

  async function generate(data: FormData) {
    const bot = bots.data?.find(item => item.id === value(data, "bot_id"));
    const description = value(data, "description");
    if (blocked || composing.current || !bot || !description || bots.error) return;
    const body: SkillDraftRequest = { bot_id: bot.id, bot_version: bot.updated_at, description, title: t("技能草稿") };
    const result = await write.send<SkillDraftJob>("/api/v1/skill-drafts", "POST", body, {
      action: t("生成草稿"), target: bot.name, receipt: t("已交给 Agent 起草。"),
    });
    if (result) {
      write.dismiss();
      setError("");
      change?.({ mode: "job", job: result, description });
    }
  }

  async function save(data: FormData) {
    const name = value(data, "name");
    const description = value(data, "description");
    const instructions = String(data.get("instructions") ?? "");
    if (blocked || composing.current || !name || !description || !instructions.trim()) return;
    const content = "---\nname: " + JSON.stringify(name) + "\ndescription: " + JSON.stringify(description) + "\n---\n" + instructions;
    const result = await write.send<SkillSnapshot>("/api/v1/skills", "POST", { name, content, current_id: original?.id ?? "" }, {
      action: t("保存技能"), target: name, receipt: t("技能已保存。"),
    });
    if (result) {
      change?.(undefined);
      onSaved(result.id);
    }
  }

  function edit(patch: Partial<Draft>) {
    if (state?.mode === "review") change?.({ mode: "review", draft: { ...state.draft, ...patch } });
  }

  return <section onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }}>
    {draft ? <Form readOnly={blocked} onSubmit={save}>
      <Input label={t("技能名称")} name="name" required readOnly={!!original} maxLength={64} pattern="[a-z0-9]+(-[a-z0-9]+)*"
        hint={t("列表名称限小写字母、数字和连字符，最多 64 字符。")} defaultValue={draft.name} autoComplete="off" onValueChange={name => edit({ name })} />
      <Input label={t("技能用途")} name="description" required maxLength={1024} defaultValue={draft.description} autoComplete="off"
        onValueChange={description => edit({ description })} />
      <Textarea label={t("工作方式")} name="instructions" rows={7} required defaultValue={draft.content ?? ""} autoComplete="off"
        onValueChange={content => edit({ content })} />
      <p className="skill-description">{original ? t("仅更新按名称使用的版本，固定版本和使用范围保持不变。") :
        t("保存后可在工作区选用。请核对操作步骤并移除私密信息。")}</p>
      <p className="skill-description">{t("沿用 Agent 已有权限，不会新增授权。")}</p>
      <div className="skill-actions">
        {creator && !draft.name && !draft.description && !draft.content &&
          <Button type="button" variant="link" onClick={() => change?.(undefined)}>{t("描述一个新技能")}</Button>}
        <Button type="submit" disabled={blocked}>{t("确认保存")}</Button>
      </div>
    </Form> : state?.mode === "job" ? error ? <>
      <AlertBanner variant="warning" title={error}
        action={{ label: t("重新检查"), onClick: () => { setError(""); setAttempt(value => value + 1); } }} />
      <Button type="button" variant="link" disabled={blocked}
        onClick={() => change?.({ mode: "review", draft: { name: "", description: "", content: state.description } })}>{t("手动填写")}</Button>
    </> : <p role="status">{t("正在生成草稿，关闭后可在私聊查看。")}</p> :
      <>
        <Data data={bots.error ? undefined : bots.data} error={bots.error} retry={() => setRetry(value => value + 1)}
          label={t("Agent 列表")} empty={t("请先在工作区创建 Bot。")}>
          <Form readOnly={blocked} onSubmit={generate}>
            <SelectField label={t("起草 Agent")} name="bot_id" required placeholder={t("请选择")}
              selected={prompt.bot} onChange={bot => change?.({ ...prompt, bot })}
              options={(bots.data ?? []).map(bot => [bot.id, [bot.name, bot.model].filter(Boolean).join(" · ")])} />
            <Textarea label={t("描述一个新技能")} name="description" rows={4} required autoComplete="off"
              value={prompt.description} onValueChange={description => change?.({ ...prompt, description })}
              placeholder={t("希望在哪些场景使用？需要哪些步骤和确认？")} />
            <p className="skill-description">{t("向所选 Bot 新建私聊并发送描述，会消耗用量，可能产生费用。确认保存前不会安装技能。")}</p>
            <div className="skill-actions"><Button type="submit" disabled={blocked}>{t("生成草稿")}</Button></div>
          </Form>
        </Data>
        <Button type="button" variant="link" disabled={blocked}
          onClick={() => change?.({ mode: "review", draft: { name: "", description: "", content: prompt.description } })}>{t("手动填写")}</Button>
      </>}
  </section>;
}
