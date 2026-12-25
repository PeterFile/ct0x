import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ComposerFileTray } from "./ComposerFileTray";
import { classifyFileIcon, fileBaseName } from "./FileTypeIcon";
import { emptyDraft } from "./draft";

const onePixelPngBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("ComposerFileTray", () => {
  it("classifies spreadsheet, image, pdf, code, data, and doc extensions accurately", () => {
    expect(classifyFileIcon("tea-towel-reorder.xlsx")).toBe("sheet");
    expect(classifyFileIcon("sage-towel-sample.webp")).toBe("image");
    expect(classifyFileIcon("brief.pdf")).toBe("pdf");
    expect(classifyFileIcon("src/Chat.tsx")).toBe("code");
    expect(classifyFileIcon("package.json")).toBe("data");
    expect(classifyFileIcon("README.md")).toBe("doc");
    expect(classifyFileIcon("archive.bin")).toBe("generic");
    expect(fileBaseName("docs/2026/tea-towel-reorder.xlsx")).toBe("tea-towel-reorder.xlsx");
  });

  it("renders uploaded image thumbnails and referenced files as rounded chips with remove controls", async () => {
    const createObjectURL = vi.fn(() => "blob:thumb-1");
    const revokeObjectURL = vi.fn();
    vi.stubGlobal("URL", { ...URL, createObjectURL, revokeObjectURL });
    vi.stubGlobal("fetch", vi.fn(async () => Response.json({
      encoding: "base64",
      content: onePixelPngBase64,
    })));

    const onRemoveAttachment = vi.fn();
    const onRemoveReference = vi.fn();
    const onPreview = vi.fn();
    const fileRef = {
      kind: "file" as const,
      copy_id: "p1",
      copy_name: "项目原目录",
      path: "sheets/tea-towel-reorder.xlsx",
    };

    const { container } = render(
      <ComposerFileTray
        draft={{
          ...emptyDraft,
          attachments: [
            {
              id: "att-1",
              markdown: "[sage-towel-sample.webp](/api/v1/projects/p1/channels/c1/attachments/att-1/content)",
            },
          ],
        }}
        uploads={[]}
        fileReferences={[fileRef]}
        retryAnswer={false}
        onRemoveAttachment={onRemoveAttachment}
        onRemoveReference={onRemoveReference}
        onPreview={onPreview}
        onRetryUpload={vi.fn()}
        onRemoveUpload={vi.fn()}
      />,
    );

    await waitFor(() => {
      const thumb = container.querySelector<HTMLImageElement>("img.composer-file-thumb");
      expect(thumb).not.toBeNull();
      expect(thumb?.src).toBe("blob:thumb-1");
    });

    expect(screen.getByText("sage-towel-sample.webp")).toBeVisible();
    expect(screen.getByText("tea-towel-reorder.xlsx")).toBeVisible();
    expect(container.querySelector('.file-type-icon[data-kind="sheet"]')).not.toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "sage-towel-sample.webp" }));
    expect(onPreview).toHaveBeenCalledWith({
      url: "/api/v1/projects/p1/channels/c1/attachments/att-1/content",
      name: "sage-towel-sample.webp",
    });

    fireEvent.click(screen.getByRole("button", { name: "移除附件 sage-towel-sample.webp" }));
    expect(onRemoveAttachment).toHaveBeenCalledWith(0);

    fireEvent.click(screen.getByRole("button", { name: "移除引用 项目原目录 sheets/tea-towel-reorder.xlsx" }));
    expect(onRemoveReference).toHaveBeenCalledWith(fileRef);
  });

  it("renders upload progress and retry controls in the same tray", () => {
    const onRetryUpload = vi.fn();
    const onRemoveUpload = vi.fn();
    const failed = {
      key: "u1",
      path: "/api/v1/projects/p1/channels/c1",
      file: new File(["x"], "report.csv", { type: "text/csv" }),
      error: "网络中断",
    };

    render(
      <ComposerFileTray
        draft={emptyDraft}
        uploads={[failed]}
        fileReferences={[]}
        retryAnswer={false}
        onRemoveAttachment={vi.fn()}
        onRemoveReference={vi.fn()}
        onPreview={vi.fn()}
        onRetryUpload={onRetryUpload}
        onRemoveUpload={onRemoveUpload}
      />,
    );

    expect(screen.getByText("report.csv")).toBeVisible();
    expect(screen.getByRole("alert")).toHaveTextContent("网络中断 暂不能发新消息。");
    fireEvent.click(screen.getByRole("button", { name: "重试上传" }));
    expect(onRetryUpload).toHaveBeenCalledWith(failed);
    fireEvent.click(screen.getByRole("button", { name: "移除此项 report.csv" }));
    expect(onRemoveUpload).toHaveBeenCalledWith("u1");
  });
});
