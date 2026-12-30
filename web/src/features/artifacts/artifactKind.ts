export const kindLabel = {
  text: "代码与文本",
  markdown: "Markdown",
  html: "网页",
  image: "图片",
  pdf: "PDF",
  table: "表格",
  word: "Word",
  slides: "PowerPoint",
  mermaid: "Mermaid",
  audio: "音频",
  video: "视频",
  notebook: "Notebook",
  other: "其他文件",
};

type Kind = keyof typeof kindLabel;

const extensions: Record<Exclude<Kind, "other">, string> = {
  text: "txt text log conf config sh bash zsh fish ps1 cmd bat sql json jsonl jsonc json5 yaml yml toml ini xml css less scss ts tsx js jsx mjs cjs mts cts vue svelte go mod sum py ipy c cpp cc h hpp java kt kts scala swift m mm rb rs cs hs fs php lua dart asm diff patch graphql gql r jl pl ex exs erl tf proto env gitignore lock rst tex properties gradle groovy dockerfile makefile procfile gitmodules editorconfig gitattributes nginx license readme",
  markdown: "md markdown mdown mkd mdx",
  html: "htm html",
  image: "png jpg jpeg gif webp bmp svg avif ico",
  pdf: "pdf",
  table: "csv tsv xlsx xlsm",
  word: "docx",
  slides: "pptx",
  mermaid: "mmd mermaid",
  audio: "mp3 wav ogg oga m4a flac opus aac",
  video: "mp4 webm mov m4v ogv",
  notebook: "ipynb",
};

const byExtension = new Map<string, Kind>();
for (const key of Object.keys(extensions) as Array<keyof typeof extensions>) {
  for (const value of extensions[key].split(" ")) byExtension.set(value, key);
}

export function artifactKind(path: string): Kind {
  return byExtension.get(path.split(/[./]/).at(-1)?.toLowerCase() ?? "") ?? "other";
}
