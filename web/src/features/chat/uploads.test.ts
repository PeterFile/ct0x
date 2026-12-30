import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { readLocal, writeLocal } from "../../api/client";
import { clearSentDraft, draftContent, draftStorageKey, emptyDraft } from "./draft";
import { useChatUploads } from "./uploads";

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("retries the same file in its original channel and appends the attachment once", async () => {
  const path = "/api/v1/projects/p1/channels/c1";
  const other = "/api/v1/projects/p1/channels/c2";
  writeLocal(draftStorageKey(path), { ...emptyDraft, content: "原草稿" });
  writeLocal(draftStorageKey(other), { ...emptyDraft, content: "切换后的草稿" });
  const fetch = vi.fn()
    .mockRejectedValueOnce(new Error("response lost"))
    .mockResolvedValueOnce(new Response(JSON.stringify({ id: "file" }), { status: 201 }));
  vi.stubGlobal("fetch", fetch);
  const file = new File([new Uint8Array([255, 0])], "本地文件 [二].bin");
  const { result } = renderHook(useChatUploads);

  act(() => result.current.add(path, [file]));
  await waitFor(() => expect(result.current.uploads[0]?.error).toContain("写入结果未知"));
  const failed = result.current.uploads[0];
  await act(async () => { await result.current.retry(failed); });

  expect(result.current.uploads).toEqual([]);
  const [first, retry] = fetch.mock.calls;
  expect(retry).toEqual(first);
  expect(retry[0]).toContain(path + "/attachments?");
  expect(retry[1]).toMatchObject({
    method: "POST",
    body: file,
    headers: { "Content-Type": "application/octet-stream", "Idempotency-Key": failed.key },
  });
  expect(readLocal(draftStorageKey(path), emptyDraft)).toMatchObject({
    content: "原草稿",
    attachments: [{ id: "file", markdown: `[本地文件 \\[二\\].bin](${path}/attachments/file/content)` }],
  });
  expect(readLocal(draftStorageKey(other), emptyDraft)).toEqual({ ...emptyDraft, content: "切换后的草稿" });
});

it("团队群只发附件也能清除已发送的草稿，同路径另一个主机的草稿不变", async () => {
  const path = "/api/v1/projects/p1/channels/c1";
  const own = draftStorageKey(path, "team-a");
  const other = draftStorageKey(path, "team-b");
  const saved = { ...emptyDraft, content: "保留", recipients: ["other"], team_host_id: "team-b" };
  writeLocal(other, saved);
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(Response.json({ id: "file" }, { status: 201 })));
  const { result } = renderHook(useChatUploads);
  act(() => result.current.add(path, [new File(["选题"], "资料.txt")], undefined, "team-a"));
  await waitFor(() => expect(readLocal(own, emptyDraft).attachments).toHaveLength(1));
  const draft = readLocal(own, emptyDraft);
  expect(draft.team_host_id).toBe("team-a");
  expect(draft.recipients).toEqual([]);
  expect(clearSentDraft(path + "/messages", {
    content: draftContent(draft), attachment_ids: ["file"], team_host_id: "team-a",
  })).toBe(true);
  expect(readLocal(own, null)).toBeNull();
  expect(readLocal(other, null)).toEqual(saved);
});

it("团队回执到达时只去掉已消费的附件，其他主机、个人草稿或不同内容均保留", () => {
  const path = "/api/v1/projects/p/channels/c";
  const file = { id: "file", markdown: "[资料.txt](" + path + "/attachments/file/content)" };
  const sent = { team_host_id: "team-a", content: "原文\n\n" + file.markdown, attachment_ids: [file.id] };
  const changed = { ...emptyDraft, team_host_id: "team-a", content: "下一条", attachments: [file] };
  for (const next of [
    { ...changed, team_host_id: undefined },
    { ...changed, team_host_id: "team-b" },
    { ...changed, recipients: ["new"] },
    { ...changed, attachments: [{ ...file, id: "other" }] },
    { ...changed, attachments: [{ ...file, markdown: file.markdown.replace("资料", "改名") }] },
    { ...changed, attachments: [file, { id: "new", markdown: "后加的文件" }] },
    { ...changed, quote: { id: "other" } },
  ]) {
    const key = draftStorageKey(path, next.team_host_id);
    writeLocal(key, next);
    clearSentDraft(path + "/messages", next.team_host_id ? sent : { ...sent, team_host_id: undefined });
    expect(readLocal(key, null)).toEqual(next);
  }
  const key = draftStorageKey(path, sent.team_host_id);
  writeLocal(key, changed);
  clearSentDraft(path + "/messages", sent);
  expect(readLocal(key, null)).toEqual({ ...emptyDraft, team_host_id: sent.team_host_id, content: "下一条" });
});
