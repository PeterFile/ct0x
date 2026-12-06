import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { readLocal, writeLocal } from "../../api/client";
import { draftStorageKey, emptyDraft } from "./draft";
import { useChatUploads } from "./uploads";

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("retries the same file in its original channel and appends the version once", async () => {
  const path = "/api/v1/projects/p1/channels/c1";
  const other = "/api/v1/projects/p1/channels/c2";
  writeLocal(draftStorageKey(path), { ...emptyDraft, content: "原草稿" });
  writeLocal(draftStorageKey(other), { ...emptyDraft, content: "切换后的草稿" });
  const fetch = vi.fn()
    .mockRejectedValueOnce(new Error("response lost"))
    .mockResolvedValueOnce(new Response(JSON.stringify({ artifact_id: "artifact", id: "version" }), { status: 201 }));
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
  expect(retry[0]).toContain(path + "/artifacts/uploads?");
  expect(retry[1]).toMatchObject({
    method: "POST",
    body: file,
    headers: { "Content-Type": "application/octet-stream", "Idempotency-Key": failed.key },
  });
  expect(readLocal(draftStorageKey(path), emptyDraft)).toMatchObject({
    content: "原草稿",
    attachments: [`[本地文件 \\[二\\].bin](${path}/artifacts/artifact/versions/version/content)`],
  });
  expect(readLocal(draftStorageKey(other), emptyDraft)).toEqual({ ...emptyDraft, content: "切换后的草稿" });
});
