const { chromium } = require("playwright");
const { PNG } = require("pngjs");
const { mkdirSync, readFileSync, writeFileSync } = require("node:fs");
const { join } = require("node:path");
const { createHash } = require("node:crypto");
const assert = require("node:assert/strict");

const [mode, origin, out, source] = process.argv.slice(2);
const recording = mode === "record";
const shapes = [
  "cloud", "pebble", "bean", "egg", "squircle", "tablet", "capsule", "cylinder", "hex", "gem",
  "crystal", "wedge", "shield", "dome", "arch", "blob", "teardrop", "leaf", "square", "sparkle",
  "clover", "flower", "heart", "house", "star", "pumpkin",
];
const colors = ["orange", "violet", "blue", "green", "red", "cyan", "yellow", "magenta", "brown", "gray"];
const sizes = [72, 40, 36, 28, 22];
const events = {
  180: "working", 270: "responding", 360: "thinking", 420: "waiting", 480: "question",
  540: "blocked", 600: "completed", 690: "unknown", 750: "idle",
};
const frames = 810;
const digest = data => createHash("sha256").update(data).digest("hex");
const file = index => String(index).padStart(4, "0") + ".png";

function difference(actual, expected) {
  if (actual.equals(expected)) return 0;
  const a = PNG.sync.read(actual), b = PNG.sync.read(expected);
  assert.equal(a.width, b.width);
  assert.equal(a.height, b.height);
  const left = new Uint32Array(a.data.buffer, a.data.byteOffset, a.width * a.height);
  const right = new Uint32Array(b.data.buffer, b.data.byteOffset, b.width * b.height);
  let changed = 0;
  for (let i = 0; i < left.length; i++) if (left[i] !== right[i]) changed++;
  return changed;
}

async function run() {
  assert.ok((recording || mode === "check") && out && origin && source,
    "用法：node check.cjs record|check 本机页面地址 新输出目录 参考模块根目录或基准目录");
  const url = new URL("/e2e/portrait-frames/index.html", origin);
  assert.ok(["127.0.0.1", "localhost"].includes(url.hostname));
  mkdirSync(out);
  const args = ["--disable-gpu", "--disable-partial-raster"];
  const browser = await chromium.launch({ channel: "chrome", args });
  try {
    const page = await browser.newPage({
      viewport: { width: shapes.length * sizes[0], height: sizes.reduce((a, b) => a + b) },
      deviceScaleFactor: 1, reducedMotion: "no-preference",
    });
    const errors = [];
    page.on("pageerror", e => errors.push(e.message));
    page.on("response", response => { if (response.status() >= 400) errors.push(response.url()); });
    const engineURL = recording ? new URL("/reference/src/index.mjs", url).href : null;
    if (recording) await page.route("**/reference/**", route => {
      const path = new URL(route.request().url()).pathname.slice("/reference/".length);
      assert.match(path, /^(src\/(index|engine|render|mount)\.mjs|data\/extracted\/src\/avatar-engine\.js)$/);
      return route.fulfill({ path: join(source, path), contentType: "text/javascript" });
    });
    const config = { browser: browser.version(), args, shapes, colors, sizes, events, frames, fps: 60 };
    const baseline = recording ? null : JSON.parse(readFileSync(join(source, "manifest.json"), "utf8"));
    if (baseline) assert.deepEqual(baseline.config, config);
    await page.goto(url.href);
    await page.evaluate(async ({ engineURL, ...items }) => {
      const engine = engineURL ? await import(engineURL) : null;
      await window.start({ ...items, engine });
    }, { shapes, colors, sizes, engineURL });
    await page.waitForLoadState("networkidle");
    assert.equal(await page.locator("main > *").count(), shapes.length * sizes.length);
    if (!recording) {
      await page.waitForFunction(count =>
        document.querySelectorAll("main > .avatar-art > svg").length === count ||
        document.getAnimations().length >= count, shapes.length * sizes.length, { polling: 50 });
    }
    const hashes = [], differences = [];
    let mood = "idle", total = 0, changedFrames = 0;
    for (let i = 0; i < frames; i++) {
      if (i >= 36 && i < 132) {
        const angle = (i - 36) * Math.PI / 48;
        await page.mouse.move(36 + 29 * Math.cos(angle), 36 + 26 * Math.sin(angle));
      }
      if (i === 132) await page.mouse.move(0, sizes[0] + 2);
      if (events[i]) mood = events[i];
      await page.evaluate(input => window.advance(input), { time: (i + 1) * 1000 / config.fps, mood: events[i] });
      if (events[i]) await page.waitForLoadState("networkidle");
      const image = await page.screenshot();
      assert.deepEqual(errors, []);
      hashes.push(digest(image));
      writeFileSync(join(out, file(i)), image);
      if (!recording) {
        const expected = readFileSync(join(source, file(i)));
        assert.equal(digest(expected), baseline.hashes[i]);
        const pixels = difference(image, expected);
        differences.push([i, mood, pixels].join("\t"));
        total += pixels;
        if (pixels) changedFrames++;
      }
      if ((i + 1) % 90 === 0) console.log(i + 1, mood, changedFrames, total);
    }
    assert.ok(new Set(hashes).size > frames / 2, "画面没有持续变化");
    writeFileSync(join(out, "manifest.json"), JSON.stringify({ config, hashes }, null, 2));
    if (!recording) {
      writeFileSync(join(out, "diff.tsv"), "frame\tmood\tpixels\n" + differences.join("\n") + "\n");
      assert.equal(changedFrames, 0, `${changedFrames} 帧出现差异，共 ${total} 个像素`);
    }
  } finally { await browser.close(); }
}

run().catch(error => { console.error(error); process.exitCode = 1; });
