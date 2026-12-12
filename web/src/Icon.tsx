const paths = {
  hash: "M10 3 6 21M18 3l-4 18M4 9h17M3 15h17",
  inbox: "M3 13 6 4h12l3 9v6a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1zM3 13h5l2 3h4l2-3h5",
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
  members: "M14 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0ZM2 20a8 6 0 0 1 16 0ZM17 5a4 4 0 0 1 0 7m2 3q3 1 3 5",
  invite: "M13 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0ZM2 20a7 6 0 0 1 14 0Zm14-10h6m-3-3v6",
  tasks: "M8 4H5a1 1 0 0 0-1 1v15a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1V5a1 1 0 0 0-1-1h-3M9 3h6v4H9zM8 14l3 3 5-6",
  decisions: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Zm-13 0 3 3 5-6",
  journal: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Zm-9-5v6l3 2",
  skills: "M4 3v18M9 3v18m5-17 3-1 5 16-3 1z",
  artifacts: "M4 5v15h16V8l-5-5H6a2 2 0 0 0-2 2zm10-2v6h6m-12 3h8m-8 4h6",
  policy: "M12 2 3 6q0 12 9 16 9-4 9-16zM8 12l3 3 5-6",
  grants: "M14 14a6 6 0 1 0-4-4l-8 8v4h4v-3h3v-2l3-3ZM16 7h.1",
  sessions: "M5 4h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H9l-5 4v-4a2 2 0 0 1-2-2V6q0-2 3-2ZM7 9h9m-9 4h6",
  terminal: "m4 5 7 7-7 7m9 0h7",
  experiences: "M12 6Q7 3 2 5v14q5-2 10 1 5-3 10-1V5q-5-2-10 1v14",
  runs: "M2 12h5l3-9 4 18 3-9h5",
  reconcile: "M3 8h17l-5-5m6 13H4l5 5",
  providers: "M3 3h18v7H3zM3 14h18v7H3zM7 6.5h1M7 17.5h1",
  profiles: "M5 4h14v16H5zM14 10a2 2 0 1 1-4 0 2 2 0 0 1 4 0ZM9 16q3-4 6 0",
  reply: "m10 5-7 6 7 6v-4q7 0 11 6-1-10-11-10z",
  send: "M3 3 22 12 3 21l2-9zm2 9h12",
  copy: "M9 9h12v12H9zM5 15H3V3h12v2",
  at: "M16 12a4 4 0 1 1-8 0 4 4 0 0 1 8 0Zm0-4v6q0 3 3 2c4-2 2-13-7-13a9 9 0 1 0 4 17",
  stop: "M6 6h12v12H6z",
  edit: "m14 6 4 4m-15 11 1-5L17 3l4 4L8 20z",
  trash: "M3 6h18M9 6V3h6v3m-9 0 1 15h10l1-15m-8 5v5m4-5v5",
  expand: "M4 10V4h6m4 0h6v6M4 14v6h6m4 0h6v-6",
  file: "M14 2H5v20h14V7zM14 2v6h5M9 13h6m-6 4h4",
  keyboard: "M2 5h20v14H2zM6 9h.1M10 9h.1M14 9h.1M18 9h.1M6 12h.1M10 12h.1M14 12h.1M18 12h.1M9 15h6",
};
export type IconName = keyof typeof paths;

export function Icon({ name, size = 20 }: { name: IconName; size?: number }) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor"
    strokeWidth={name === "more" ? 3.8 : 2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d={paths[name]} />
  </svg>;
}
