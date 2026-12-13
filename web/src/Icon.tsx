const filled = {
  tasks: "M9 2h6v3H9zM7 4H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2V6a2 2 0 0 0-2-2h-2v3H7zm-.5 9.4L8 12l2.6 2.6 5.4-5.4 1.5 1.5-6.9 6.9z",
  decisions: "M5 3h14a3 3 0 0 1 3 3v10a3 3 0 0 1-3 3h-9l-5 3v-3a3 3 0 0 1-3-3V6a3 3 0 0 1 3-3zm3.3 6h2.2c.1-1.8 3.1-1.9 3.1-.3 0 1.5-2.8 1.3-2.8 4.2H13c0-1.6 2.9-1.6 2.9-4.3 0-4.2-7.3-4.3-7.6.4zm4.9 6.4a1.3 1.3 0 1 1-2.6 0 1.3 1.3 0 1 1 2.6 0",
  members: "M13.5 7.5a4.5 4.5 0 1 1-9 0 4.5 4.5 0 0 1 9 0ZM1 19c0-7 16-7 16 0v2H1zm14-15a4.2 4.2 0 1 1 0 7 7 7 0 0 0 0-7Zm2 9c3 0 6 2 6 5v3h-4v-2q0-3.5-4-6z",
  invite: "M13.5 7.5a4.5 4.5 0 1 1-9 0 4.5 4.5 0 0 1 9 0ZM1 19c0-7 16-7 16 0v2H1zM18 6h2v3h3v2h-3v3h-2v-3h-3V9h3z",
  reply: "M10 3 1 11l9 8v-5c6 0 9 1.5 13 6-1-9-6-12-13-12Z",
  send: "M2 2 23 12 2 22l2-8.5L15 12 4 10.5Z",
  stop: "M6 4h12a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Z",
  inbox: "M6 3h12a2 2 0 0 1 2 1.5L23 14v5a2 2 0 0 1-2 2H3a2 2 0 0 1-2-2v-5l3-9.5A2 2 0 0 1 6 3zm.3 2.3L4 13h5l1.4 3h3.2l1.4-3h5l-2.3-7.7z",
};

const paths = {
  ...filled,
  hash: "M10 3 6 21M18 3l-4 18M4 9h17M3 15h17",
  settings: "M9 4 10 2h4l1 2 2 1 2-.2 2 3.4-1.5 2.3v3L21 16l-2 3.3-2-.3-2 1-1 2h-4l-1-2-2-1-2 .3L3 16l1.5-2.5v-3L3 8.2l2-3.4L7 5zM15.5 12a3.5 3.5 0 1 1-7 0 3.5 3.5 0 0 1 7 0",
  down: "m6 9 6 6 6-6",
  back: "m14 5-7 7 7 7",
  more: "M4 12h.1m7.9 0h.1m7.9 0h.1",
  menu: "M3 5h18M3 12h18M3 19h18",
  check: "m4 12 5 5L20 6",
  plus: "M4 12h16M12 4v16",
  close: "m5 5 14 14M19 5 5 19",
  folder: "M3 6a2 2 0 0 1 2-2h4l3 3h7a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2zM3 11h18",
  archive: "M3 4h18v4H3zM5 8v12h14V8m-9 4h4",
  search: "M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0Zm-2 5 6 6",
  journal: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Zm-9-5v6l3 2",
  skills: "M4 3v18M9 3v18m5-17 3-1 5 16-3 1z",
  artifacts: "M4 5v15h16V8l-5-5H6a2 2 0 0 0-2 2zm10-2v6h6m-12 3h8m-8 4h6",
  policy: "M12 2 3 6q0 12 9 16 9-4 9-16zM8 12l3 3 5-6",
  grants: "M14 14a6 6 0 1 0-4-4l-8 8v4h4v-3h3v-2l3-3ZM16 7h.1",
  sessions: "M5 4h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H9l-5 4v-4a2 2 0 0 1-2-2V6q0-2 3-2ZM7 9h9m-9 4h6",
  terminal: "m4 5 7 7-7 7m9 0h7",
  changes: "M14 2H5v20h14V7zM14 2v6h5m-10 3h5m-2.5-2.5v5M9 17h5",
  experiences: "M12 6Q7 3 2 5v14q5-2 10 1 5-3 10-1V5q-5-2-10 1v14",
  usage: "M4 3v17h17M9 15v-4m5 4V5m5 10V8",
  runs: "M2 12h5l3-9 4 18 3-9h5",
  reconcile: "M3 8h17l-5-5m6 13H4l5 5",
  providers: "M3 3h18v7H3zM3 14h18v7H3zM7 6.5h1M7 17.5h1",
  profiles: "M5 4h14v16H5zM14 10a2 2 0 1 1-4 0 2 2 0 0 1 4 0ZM9 16q3-4 6 0",
  copy: "M9 9h12v12H9zM5 15H3V3h12v2",
  at: "M16 12a4 4 0 1 1-8 0 4 4 0 0 1 8 0Zm0-4v6q0 3 3 2c4-2 2-13-7-13a9 9 0 1 0 4 17",
  edit: "m14 6 4 4m-15 11 1-5L17 3l4 4L8 20z",
  trash: "M3 6h18M9 6V3h6v3m-9 0 1 15h10l1-15m-8 5v5m4-5v5",
  expand: "M4 10V4h6m4 0h6v6M4 14v6h6m4 0h6v-6",
  file: "M14 2H5v20h14V7zM14 2v6h5M9 13h6m-6 4h4",
  keyboard: "M2 5h20v14H2zM6 9h.1M10 9h.1M14 9h.1M18 9h.1M6 12h.1M10 12h.1M14 12h.1M18 12h.1M9 15h6",
};
export type IconName = keyof typeof paths;

export function Icon({ name, size = 20 }: { name: IconName; size?: number }) {
  const solid = name in filled;
  return <svg width={size} height={size} viewBox="0 0 24 24" fill={solid ? "currentColor" : "none"}
    fillRule="evenodd" stroke={solid ? "none" : "currentColor"}
    strokeWidth={name === "more" ? 3.8 : 2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d={paths[name]} />
  </svg>;
}
