import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { resolveAppearance, type Appearance } from "./appearance";
import { blob, front } from "./outlines.json";
import { usePlayback } from "./playback";
import "./motion.css";

const symbols = {
  thinking: { boost: .5, center: .47635, scale: .20408 },
  waiting: { boost: .14, center: .5, scale: .16627 },
  question: { boost: .28, center: .65222, scale: .11377 },
};
type SymbolMood = keyof typeof symbols;
type Turn = "working" | "responding";
export type AvatarMood = SymbolMood | Turn | "idle" | "blocked" | "completed" | "unknown";
type Shape = Appearance["shape"]["id"];
type Engine = typeof import("./motion");
const states: Record<AvatarMood, string> = {
  idle: "idle",
  thinking: "thinking",
  working: "working",
  responding: "streaming",
  waiting: "waiting",
  question: "alerting",
  blocked: "blocked",
  completed: "finished",
  unknown: "sleeping",
};

type Outline = { body: string; left: string; right: string; stem?: string; facet?: string } | { body: string };
type Angles = {
  frames: Record<number, { core: string; pose: number }>;
  turns: Record<Turn, Outline>[];
};

const poses = import.meta.glob<Angles>("./poses/*.json", { import: "default" });
const spheres: Record<number, string> = blob;
const orbit = [
  [84.69, 132.23, 6, .18], [64.46, 108, 7.72, 1], [113.07, 92.44, 12, 1],
  [163.34, 107.04, 7.99, 1], [145.8, 131.64, 6, .18],
];

function SymbolPose({ mood, size, core }: { mood: SymbolMood; size: number; core?: string }) {
  const { boost, center, scale } = symbols[mood];
  const t = Math.min(1, Math.max(0, (size - 44) / 90));
  const zoom = (1 + boost * (1 - t * t * (3 - 2 * t))).toFixed(5);
  const pivot = (size * .50057).toFixed(2);
  const half = size / 2;
  return <g transform={`translate(${pivot} ${pivot}) scale(${zoom}) translate(-${pivot} -${pivot})`}>
    <g className="avatar-symbol" transform={`translate(${half} ${half}) scale(${(size * .6 / 228.541).toFixed(5)}) translate(-114.2705 -114.2705)`}>
      {mood === "thinking" && <>
        <circle cx="52.27" cy="113.51" r="19.27" opacity=".542" />
        <circle cx="176.27" cy="113.51" r="19.27" opacity=".542" />
      </>}
      {mood === "waiting" && orbit.map(([x, y, radius, opacity]) =>
        <circle key={x} cx={x} cy={y} r={radius} opacity={opacity} />)}
      {mood === "question" && <path transform="translate(0 -26)"
        d="M99.2705 81.2705A15 15 0 0 1 129.2705 81.2705L122.7705 153.7705A8.5 8.5 0 0 1 105.7705 153.7705Z" />}
    </g>
    <g className="avatar-core" transform={`translate(${half} ${(size * center).toFixed(2)}) scale(${scale}) translate(-${half} -${half})`}>
      {core ? <path d={core} /> : <circle cx={half} cy={half} r={size * .3} />}
    </g>
  </g>;
}

function Face({ outline, size }: { outline: Outline; size: number }) {
  const id = useId();
  if (!("left" in outline)) return <path d={outline.body} fillRule="evenodd" />;
  const extent = Math.round(size * 5 / 6);
  const offset = (size - extent) / 2;
  const scale = (extent / 144).toFixed(6);
  return <>
    <defs>
      <g id={id}><path d={outline.body} /></g>
      <mask id={id + "-eyes"} maskUnits="userSpaceOnUse" x="0" y="0" width="144" height="144">
        <rect width="144" height="144" fill="white" />
        <g className="avatar-eyes" fill="black">
          <path d={outline.left} />
          <path d={outline.right} />
        </g>
      </mask>
    </defs>
    <g transform={`matrix(${scale} 0 0 ${scale} ${offset} ${offset})`}>
      <use href={"#" + id} mask={`url(#${id}-eyes)`} />
      {"stem" in outline && <path d={outline.stem} fill="#3d3d3d" />}
      {"facet" in outline && <path d={outline.facet} fill="#525252" />}
    </g>
  </>;
}

function usePose(shape?: Shape) {
  const [pose, setPose] = useState<{ shape: Shape; angles: Angles }>();
  useEffect(() => {
    if (!shape) return;
    let active = true;
    poses[`./poses/${shape}.json`]().then(data => {
      if (active) setPose({ shape, angles: data });
    }, () => {});
    return () => { active = false; };
  }, [shape]);
  return pose && pose.shape === shape ? pose.angles : undefined;
}

function Action({ angles, size, mood }: { angles: Angles; size: number; mood: Turn | SymbolMood }) {
  const frame = angles.frames[size] ?? angles.frames[40];
  const view = angles.frames[size] ? size : 40;
  return <g transform={view === size ? undefined : `scale(${size / view})`}>
    {mood === "working" || mood === "responding"
      ? <Face outline={angles.turns[frame.pose][mood]} size={view} />
      : <SymbolPose mood={mood} size={view} core={frame.core} />}
  </g>;
}

function resting(shape: Shape, size: number): Outline {
  return shape === "blob" ? { body: spheres[size] ?? blob[40] } : front[shape];
}

function useEngine(enabled: boolean) {
  const [engine, setEngine] = useState<Engine | null>();
  useEffect(() => {
    if (!enabled) {
      setEngine(undefined);
      return;
    }
    const motion = window.matchMedia?.("(prefers-reduced-motion: reduce)");
    let active = true;
    function sync() {
      if (motion?.matches || typeof requestAnimationFrame !== "function") {
        setEngine(null);
        return;
      }
      import("./motion").then(module => {
        if (active && !motion?.matches) setEngine(module);
      }, () => {
        if (active) setEngine(null);
      });
    }
    sync();
    motion?.addEventListener("change", sync);
    return () => {
      active = false;
      motion?.removeEventListener("change", sync);
    };
  }, [enabled]);
  return engine;
}

type PortraitProps = {
  appearance: Appearance;
  size: number;
  mood?: AvatarMood;
  seed?: string;
  pointer?: { x: number; y: number } | null;
  once?: boolean | string;
};

export function Portrait({ appearance, size, mood, seed, pointer, once }: PortraitProps) {
  const { shape, tint } = resolveAppearance(appearance);
  const id = useId();
  const host = useRef<SVGSVGElement>(null);
  const controller = useRef<ReturnType<Engine["animate"]>>(null);
  const motionSeed = seed || shape.id;
  const playKey = once && mood ? `${motionSeed}:${mood}:${typeof once === "string" ? once : ""}` : undefined;
  const [settledKey, setSettledKey] = useState<string>();
  const settled = Boolean(playKey && settledKey === playKey);
  const activeMood = settled ? undefined : mood;
  const symbol = activeMood === "thinking" || activeMood === "waiting" || activeMood === "question" ? activeMood : undefined;
  const action = activeMood === "working" || activeMood === "responding" ? activeMood : symbol;
  const angles = usePose(action && shape.id);
  const playing = usePlayback(host, !once && activeMood ? seed : undefined, !!pointer);
  const engine = useEngine(!!activeMood && playing);
  const live = !!engine && !!activeMood && playing;

  useLayoutEffect(() => () => {
    controller.current?.destroy();
    controller.current = null;
  }, [live, motionSeed, playKey]);

  useLayoutEffect(() => {
    if (!live || !host.current || !activeMood) return;
    const options = {
      shape: shape.id,
      color: tint.color,
      size,
      state: states[activeMood],
      once: Boolean(once),
      onSettled: playKey ? () => setSettledKey(playKey) : undefined,
    };
    if (controller.current) controller.current.update(options);
    else controller.current = engine.animate(host.current, id, motionSeed, options, pointer);
  }, [live, engine, id, motionSeed, size, shape.id, tint.color, activeMood, once, playKey]);

  const view = !live && shape.id === "blob" && !spheres[size] ? 40 : size;
  return <svg ref={host} width={size} height={size}
    viewBox={`0 0 ${view} ${view}`} aria-hidden="true"
    className="avatar-art" data-shape={shape.id} data-mood={activeMood} fill={tint.color}>
    {!live && <g className="avatar-figure">
      {angles && action
        ? <Action angles={angles} mood={action} size={view} />
        : symbol ? <SymbolPose mood={symbol} size={view} />
        : <Face outline={resting(shape.id, view)} size={view} />}
    </g>}
  </svg>;
}
