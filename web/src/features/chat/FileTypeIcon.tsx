export type FileIconKind = "sheet" | "image" | "pdf" | "code" | "data" | "doc" | "generic";

const sheetExtensions = new Set(["xlsx", "xls", "xlsm", "xlsb", "csv", "tsv", "ods", "numbers"]);
const imageExtensions = new Set(["webp", "png", "jpg", "jpeg", "gif", "avif", "svg", "bmp", "ico", "heic"]);
const pdfExtensions = new Set(["pdf"]);
const codeExtensions = new Set([
  "ts", "tsx", "js", "jsx", "mjs", "cjs", "go", "py", "rs", "rb", "java", "kt", "swift",
  "c", "cc", "cpp", "h", "hpp", "cs", "php", "sh", "bash", "zsh", "sql", "css", "scss", "html", "vue", "svelte",
]);
const dataExtensions = new Set(["json", "yaml", "yml", "toml", "xml", "ini", "env", "lock"]);
const docExtensions = new Set(["md", "markdown", "txt", "rtf", "doc", "docx", "pages"]);

export function fileExtension(name: string): string {
  const base = name.split(/[\\/]/).pop() ?? name;
  const dot = base.lastIndexOf(".");
  return dot > 0 && dot < base.length - 1 ? base.slice(dot + 1).toLowerCase() : "";
}

export function isImageFileName(name: string): boolean {
  return imageExtensions.has(fileExtension(name));
}

export function classifyFileIcon(name: string): FileIconKind {
  const ext = fileExtension(name);
  if (sheetExtensions.has(ext)) return "sheet";
  if (imageExtensions.has(ext)) return "image";
  if (pdfExtensions.has(ext)) return "pdf";
  if (codeExtensions.has(ext)) return "code";
  if (dataExtensions.has(ext)) return "data";
  if (docExtensions.has(ext)) return "doc";
  return "generic";
}

export function fileBaseName(path: string): string {
  const trimmed = path.replace(/[\\/]+$/, "");
  return trimmed.split(/[\\/]/).pop() || path;
}

export function FileTypeIcon({ name, size = 18 }: { name: string; size?: number }) {
  const kind = classifyFileIcon(name);
  if (kind === "sheet") {
    return (
      <svg className="file-type-icon" data-kind="sheet" width={size} height={size} viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <path d="M5 2.5h6.5L15.5 6.5V16a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 16V4A1.5 1.5 0 0 1 5 2.5Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
        <path d="M11.5 2.5V6.5h4" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
        <text x="9.5" y="14.4" textAnchor="middle" fill="currentColor" fontSize="5.4" fontWeight="700" fontFamily="var(--font-ui)">XLS</text>
      </svg>
    );
  }
  if (kind === "pdf") {
    return (
      <svg className="file-type-icon" data-kind="pdf" width={size} height={size} viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <path d="M5 2.5h6.5L15.5 6.5V16a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 16V4A1.5 1.5 0 0 1 5 2.5Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
        <path d="M11.5 2.5V6.5h4" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
        <text x="9.5" y="14.4" textAnchor="middle" fill="currentColor" fontSize="5.2" fontWeight="700" fontFamily="var(--font-ui)">PDF</text>
      </svg>
    );
  }
  if (kind === "image") {
    return (
      <svg className="file-type-icon" data-kind="image" width={size} height={size} viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <rect x="2.75" y="3.5" width="14.5" height="13" rx="2.25" stroke="currentColor" strokeWidth="1.4" />
        <circle cx="7" cy="7.75" r="1.25" fill="currentColor" />
        <path d="M3.5 14l3.8-3.6a1 1 0 0 1 1.4.05L11 12.8l1.7-1.65a1 1 0 0 1 1.4.03L16.5 13.7" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    );
  }
  if (kind === "code") {
    return (
      <svg className="file-type-icon" data-kind="code" width={size} height={size} viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <path d="M5 2.5h6.5L15.5 6.5V16a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 16V4A1.5 1.5 0 0 1 5 2.5Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
        <path d="M8.1 10.2 6.3 12l1.8 1.8M11.9 10.2l1.8 1.8-1.8 1.8" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    );
  }
  if (kind === "data") {
    return (
      <svg className="file-type-icon" data-kind="data" width={size} height={size} viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <path d="M5 2.5h6.5L15.5 6.5V16a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 16V4A1.5 1.5 0 0 1 5 2.5Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
        <path d="M7.8 9.8c-.7 0-1 .4-1 1v.5c0 .4-.2.7-.6.7.4 0 .6.3.6.7v.5c0 .6.3 1 1 1M12.2 9.8c.7 0 1 .4 1 1v.5c0 .4.2.7.6.7-.4 0-.6.3-.6.7v.5c0 .6-.3 1-1 1" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    );
  }
  return (
    <svg className="file-type-icon" data-kind={kind} width={size} height={size} viewBox="0 0 20 20" fill="none" aria-hidden="true">
      <path d="M5 2.5h6.5L15.5 6.5V16a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 16V4A1.5 1.5 0 0 1 5 2.5Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
      <path d="M11.5 2.5V6.5h4M6.8 10.5h6.4M6.8 13.5h4.4" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}
