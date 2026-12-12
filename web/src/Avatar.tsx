const colors = ["#8b94ff", "#ff998a", "#72d5c2", "#e69ade", "#77baff", "#eec46c"];

export function identityColor(id: string) {
  let hash = 0;
  for (const char of id) hash = (hash * 31 + char.codePointAt(0)!) | 0;
  return colors[Math.abs(hash) % colors.length];
}

export function Avatar({ id, size = 40, kind = "member" }: { id: string; size?: number; kind?: "member" | "user" | "system" }) {
  const color = kind === "user" ? "#6571ef" : kind === "system" ? "#596379" : identityColor(id);
  const ears = id.charCodeAt(id.length - 1) % 2 === 1;
  return <svg width={size} height={size} viewBox="0 0 40 40" aria-hidden="true" className="avatar-art">
    <circle cx="20" cy="20" r="20" fill={color} />
    {kind === "member" ? <>
      <path d="M8 40Q9 28 20 28T32 40" fill="#24354d" />
      <path d={ears ? "M9 16 10 6l8 7m4 0 8-7 1 10" : "M20 16V7"} stroke="#f6fbff" strokeWidth="2" fill="#fff" />
      {!ears && <circle cx="20" cy="7" r="2.2" fill="#fff" />}
      <rect x="6" y="11" width="28" height="20" rx="9" fill="#fcfdff"/>
      <rect x="9" y="15" width="22" height="13" rx="6" fill="#1b2947"/>
      <path d="M15 20v3m10-3v3" stroke={color} strokeLinecap="round" strokeWidth="2.8"/>
      <path d="M17 33h6" stroke={color} strokeWidth="3"/>
    </> : kind === "user" ? <>
      <path d="M1 32Q6 22 5 15C4 5 13 1 20 8c12-6 17 1 16 10l2 11-6 7H8Z" fill="#434bab"/>
      <path d="M6 29C6 19 10 14 15 15q7 0 9-5 11 6 10 19-13 10-28 0" fill="#f8f8ff"/>
      <path d="M14 22v3m11-3v3" stroke="#303575" strokeLinecap="round" strokeWidth="3"/>
      <path d="M9 27h4m14 0h4" stroke="#ffaba7" strokeWidth="2"/>
    </> : <path fill="#fff" d="M20 6c2 10 4 12 14 14-10 2-12 4-14 14-2-10-4-12-14-14 10-2 12-4 14-14" />}
  </svg>;
}
