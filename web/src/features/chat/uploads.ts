import { useRef, useState } from "react";
import { errorText, uploadChatArtifact } from "../../api/client";
import { appendDraftAttachment } from "./draft";

export type ChatUpload = { key: string; path: string; file: File; error?: string };

export function useChatUploads() {
  const [uploads, setUploads] = useState<ChatUpload[]>([]);
  const active = useRef(new Set<string>());

  function remove(key: string) {
    setUploads(current => current.filter(entry => entry.key !== key));
  }

  async function upload(entry: ChatUpload) {
    if (active.current.has(entry.key)) return;
    active.current.add(entry.key);
    setUploads(current => [...current.filter(item => item.key !== entry.key), { ...entry, error: undefined }]);
    try {
      const version = await uploadChatArtifact(entry.path, entry.file, entry.key);
      const label = entry.file.name.replace(/[\\[\]\`*_~<&!]/g, "\\$&");
      const url = `${entry.path}/artifacts/${encodeURIComponent(version.artifact_id)}/versions/${encodeURIComponent(version.id)}/content`;
      appendDraftAttachment(entry.path, `[${label}](${url})`);
      remove(entry.key);
    } catch (error) {
      setUploads(current => current.map(item => item.key === entry.key ? { ...item, error: errorText(error) } : item));
    } finally {
      active.current.delete(entry.key);
    }
  }

  function add(path: string, files: Iterable<File>) {
    for (const file of files) void upload({ key: crypto.randomUUID(), path, file });
  }

  return { uploads, add, retry: upload, remove };
}
