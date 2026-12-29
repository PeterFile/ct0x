import { useState } from "react";
import type { ProjectRepository } from "../../api/types";

const defaultSetup = ".agent-workspace/setup.sh";

type Editor = {
  step: "edit" | "directory" | "discard" | "remove";
  repo?: ProjectRepository;
  name: string;
  root: string;
  setup: string;
};

export function useRepositoryEditor() {
  const [editor, setEditor] = useState<Editor>();
  const repo = editor?.repo;
  const dirty = !!editor && (editor.name !== (repo?.name ?? "") || editor.root !== (repo?.root_path ?? "") ||
    editor.setup !== (repo?.setup_path ?? defaultSetup));

  function edit(repo?: ProjectRepository) {
    setEditor({ step: "edit", repo, name: repo?.name ?? "", root: repo?.root_path ?? "", setup: repo?.setup_path ?? defaultSetup });
  }

  function back() {
    if (!editor) return;
    if (editor.step !== "edit") setEditor({ ...editor, step: "edit" });
    else if (dirty) setEditor({ ...editor, step: "discard" });
    else setEditor(undefined);
  }

  return { editor, setEditor, edit, dirty, back };
}
