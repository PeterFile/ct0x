import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import { Select } from "../../ui/Select";
import type { PreviewProps, PreviewSource } from "./preview";
import { Regions, ScaleControls, spatial, usePan, useViewport, type Pane } from "./mediaRegions";
import "./media-preview.css";

const PdfPreview = lazy(() => import("./PdfPreview"));
const audio = /\.(mp3|m4a|aac|ogg|oga|opus|wav|flac)$/i;
const video = /\.(mp4|webm|mov|m4v|ogv)$/i;

function kind(path: string) {
  return /\.pdf$/i.test(path) ? "pdf" : audio.test(path) || video.test(path) ? "player" : "image";
}

export default function MediaPreview(props: PreviewProps) {
  return <MediaViews key={JSON.stringify([props.version.id, props.compare?.version.id])} {...props} />;
}

function MediaViews({ compare, version, url, resourceURL, focus, onLocation, ...events }: PreviewProps) {
  const [target, setTarget] = useState<{ id: string; at: number }>();
  const original = compare && focus?.version_id === compare.version.id;
  const paired = compare && kind(compare.version.path) === kind(version.path);
  function pane(source: PreviewSource, other?: PreviewSource) {
    const active = original ? source === compare : source !== compare;
    const options: Pane = {
      ...source, ...events, focus: active ? focus : undefined, onLocation: active ? onLocation : undefined,
      align: paired && other ? at => setTarget({ id: other.version.id, at }) : undefined,
      destination: target?.id === source.version.id ? target : undefined,
    };
    const format = kind(source.version.path);
    return <section className="media-pane" aria-label={`第 ${source.version.version} 版预览`}>
      {compare && <strong className="media-version">第 {source.version.version} 版</strong>}
      {format === "pdf" ? <Suspense fallback={<p role="status">正在准备 PDF…</p>}><PdfPreview {...options} /></Suspense>
        : format === "player" ? <Player {...options} /> : <ImageView {...options} />}
    </section>;
  }
  const current = { version, url, resourceURL };
  return <div className="media-preview">
    <div className="media-columns" data-compare={!!compare || undefined}>
      {compare && pane(compare, current)}
      {pane(current, compare)}
    </div>
  </div>;
}

function useMediaTarget({ focus, version, onLocation }: Pane) {
  const same = focus?.version_id === version.id;
  const matches = same || !!focus?.anchor.fingerprint && focus.anchor.fingerprint === version.digest;
  useEffect(() => {
    if (focus) onLocation?.(!matches ? "uncertain" : same ? "original" : "located");
  }, [focus, same, matches, onLocation]);
  return matches && focus ? focus.anchor : undefined;
}

function ImageView(pane: Pane) {
  const { version, url } = pane;
  const [failed, fail] = useState(false);
  const [selecting, select] = useState(false);
  const [hideMarks, setHideMarks] = useState(false);
  const [dimensions, setDimensions] = useState<{ width: number; height: number }>();
  const [zoom, setZoom] = useState<number | null>(null);
  const frame = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const size = useViewport(frame);
  const pan = usePan(!selecting);
  const target = useMediaTarget(pane);
  useEffect(() => setHideMarks(false), [pane.focus]);

  const svg = /\.svg$/i.test(version.path);
  const scale = zoom ?? (dimensions ? Math.min(size.width / dimensions.width, size.height / dimensions.height, 1) : 1);

  useEffect(() => {
    if (!svg) return;
    const controller = new AbortController();
    const paint = async () => {
      if (version.size > 8 << 20) throw Error();
      const response = await fetch(url, { signal: controller.signal, mode: "same-origin", redirect: "error" });
      if (!response.ok) throw Error();
      const image = new Image();
      image.src = URL.createObjectURL(new Blob([await response.arrayBuffer()], { type: "image/svg+xml" }));
      try {
        await image.decode();
        if (controller.signal.aborted) return;
        const area = canvas.current!;
        const width = image.naturalWidth, height = image.naturalHeight;
        if (!width || !height || width * height > 24_000_000 || Math.max(width, height) > 16384) throw Error();
        area.width = width;
        area.height = height;
        area.getContext("2d")!.drawImage(image, 0, 0, width, height);
        setDimensions({ width, height });
      } finally {
        URL.revokeObjectURL(image.src);
      }
    };
    void paint().catch(() => { if (!controller.signal.aborted) fail(true); });
    return () => controller.abort();
  }, [svg, url, version.size]);

  useEffect(() => {
    const node = frame.current;
    if (!node || !target || !spatial(target) || !dimensions) return;
    node.scrollLeft = (target.x! + (target.width ?? 0) / 2) * dimensions.width * scale - node.clientWidth / 2;
    node.scrollTop = (target.y! + (target.height ?? 0) / 2) * dimensions.height * scale - node.clientHeight / 2;
  }, [target, dimensions, scale]);

  if (failed) return <p role="alert">图片无法读取，可能已损坏、尺寸过大或格式不受支持。</p>;
  return <>
    <div className="media-controls">
      <ScaleControls value={scale} change={setZoom} />
      <Button variant="ghost" size="xs" disabled={!dimensions} aria-pressed={selecting} onClick={() => { setHideMarks(false); select(!selecting); }}>
        {selecting ? "取消标注" : "点选或框选"}
      </Button>
      {pane.marks?.some(mark => mark.version_id === version.id && spatial(mark.anchor)) &&
        <Button variant="ghost" size="xs" onClick={() => setHideMarks(!hideMarks)}>{hideMarks ? "显示标记" : "隐藏标记"}</Button>}
      {dimensions && <span>{dimensions.width} × {dimensions.height}</span>}
    </div>
    <div className="media-viewport" ref={frame} tabIndex={0} {...pan}>
      {!dimensions && <p role="status">正在读取图片…</p>}
      <div className="media-surface" style={dimensions ? { width: dimensions.width * scale, height: dimensions.height * scale } : { visibility: "hidden" }}>
        {svg ? <canvas ref={canvas} aria-label={version.path} /> :
          <img src={url} alt={version.path} draggable={false} decoding="async" onError={() => fail(true)} onLoad={({ currentTarget: img }) => {
            if (img.naturalWidth * img.naturalHeight > 80_000_000) fail(true);
            else setDimensions({ width: img.naturalWidth, height: img.naturalHeight });
          }} />}
        {dimensions && (!hideMarks || selecting) && <Regions pane={pane} active={selecting} finish={() => select(false)} prefix={`图片 ${dimensions.width} × ${dimensions.height}`} />}
      </div>
    </div>
  </>;
}

const seconds = (t: number) => Math.round(t * 1000) / 1000;

function Player(pane: Pane) {
  const { version, url, onAnnotate, destination, align, focus } = pane;
  const target = useMediaTarget(pane);
  const isVideo = video.test(version.path);
  const frame = useRef<HTMLDivElement>(null);
  const element = useRef<HTMLMediaElement | null>(null);
  const size = useViewport(frame);
  const [failed, fail] = useState(false);
  const [duration, setDuration] = useState(0);
  const [aspect, setAspect] = useState(0);
  const [time, setTime] = useState(0);
  const [rate, setRate] = useState(1);
  const [start, setStart] = useState<number>();
  const [input, setInput] = useState<string>();
  const [message, setMessage] = useState("");
  const [selecting, select] = useState(false);

  function seek(value: number) {
    const player = element.current;
    if (!player || !Number.isFinite(value) || value < 0 || value > player.duration) {
      setMessage("此版本没有对应时间，请核对时长。");
      return;
    }
    player.pause();
    player.currentTime = value;
    setTime(value);
    setInput(undefined);
    setMessage("");
  }

  useEffect(() => {
    if (duration && target?.start != null) seek(target.start);
  }, [duration, focus, target?.start]);

  useEffect(() => {
    if (duration && destination) seek(destination.at);
  }, [duration, destination]);

  function mark(interval: boolean) {
    const at = seconds(element.current!.currentTime);
    const from = interval && start != null ? Math.min(start, at) : at;
    const end = interval && start != null ? Math.max(start, at) : undefined;
    if (end === from) {
      setMessage("请先移动播放位置，选出时间区间。");
      return;
    }
    element.current!.pause();
    onAnnotate({ kind: "time", start: from, end, label: end == null ? `${from} 秒` : `${from} 至 ${end} 秒`, fingerprint: version.digest }, version.id);
    if (interval) setStart(undefined);
    setMessage("");
  }

  const player = {
    controls: !selecting, src: url, preload: "metadata", "aria-label": version.path,
    onLoadedMetadata: () => {
      const media = element.current!;
      if (!Number.isFinite(media.duration) || media.duration <= 0) return fail(true);
      setDuration(media.duration);
      if (media instanceof HTMLVideoElement && media.videoHeight) setAspect(media.videoWidth / media.videoHeight);
    },
    onTimeUpdate: () => setTime(seconds(element.current!.currentTime)),
    onRateChange: () => setRate(element.current!.playbackRate),
    onPlay: () => select(false),
    onError: () => fail(true),
  };
  const width = aspect ? Math.min(size.width, size.height * aspect) : size.width;
  if (failed) return <p role="alert">无法播放此文件，可能内容已损坏或浏览器不支持该编码。</p>;
  return <>
    <div ref={frame} className="media-viewport">
      {isVideo ? <div className="media-surface" style={{ width, height: aspect ? width / aspect : size.height }}>
        <video ref={node => { element.current = node; }} {...player} playsInline />
        {aspect > 0 && <Regions pane={pane} active={selecting} finish={() => select(false)} time={time} prefix={`画面 ${time} 秒`} />}
      </div> : <audio ref={node => { element.current = node; }} {...player} />}
    </div>
    <div className="media-controls">
      <form onSubmit={event => { event.preventDefault(); if (input?.trim()) seek(Number(input)); }}>
        <Input className="media-seconds" aria-label="定位到秒" size="sm" type="number" min={0} step="any" suffix="秒"
          disabled={!duration} value={input ?? time} onValueChange={setInput} />
        <Button variant="ghost" size="xs" type="submit" disabled={!duration}>定位</Button>
      </form>
      <Select aria-label="播放速度" value={rate} onChange={event => {
        const value = Number(event.currentTarget.value);
        element.current!.playbackRate = value;
        setRate(value);
      }}>
        {[.25, .5, .75, 1, 1.25, 1.5, 2].map(speed => <option key={speed} value={speed}>{speed}×</option>)}
      </Select>
      {align && <Button size="xs" variant="ghost" disabled={!duration} onClick={() => {
        element.current!.pause();
        align(element.current!.currentTime);
      }}>对齐另一版</Button>}
      <Button size="xs" variant="ghost" disabled={!duration} onClick={() => mark(false)}>批注时间点</Button>
      {start == null ? <Button size="xs" variant="ghost" disabled={!duration}
        onClick={() => setStart(seconds(element.current!.currentTime))}>设为起点</Button> : <>
        <Button size="xs" variant="ghost" onClick={() => mark(true)}>批注区间（从 {start} 秒）</Button>
        <Button size="xs" variant="ghost" onClick={() => { setStart(undefined); setMessage(""); }}>取消区间</Button>
      </>}
      {isVideo && <Button variant="ghost" size="xs" disabled={!aspect} aria-pressed={selecting} onClick={() => {
        element.current!.pause();
        setTime(seconds(element.current!.currentTime));
        select(!selecting);
      }}>{selecting ? "取消标注" : "框选画面"}</Button>}
      {message && <span role="status">{message}</span>}
    </div>
  </>;
}
