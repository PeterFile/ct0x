async (page, owner, { mood, name = mood }) => {
  const avatar = owner.locator(mood ? `.avatar-art[data-mood="${mood}"]` : ".avatar-art[data-shape]");
  if (!mood && await avatar.getAttribute("data-mood") !== null) throw new Error("正式回复仍显示实时头像动作");

  async function pixels({ source, action }) {
    const image = new Image();
    image.src = "data:image/png;base64," + source;
    await image.decode();
    const canvas = document.createElement("canvas");
    canvas.width = image.width;
    canvas.height = image.height;
    const context = canvas.getContext("2d");
    context.drawImage(image, 0, 0);
    function region(left, top, right, bottom) {
      const x = Math.round(left * image.width), y = Math.round(top * image.height);
      const width = Math.round(right * image.width) - x, height = Math.round(bottom * image.height) - y;
      const { data } = context.getImageData(x, y, width, height);
      return data.some((value, index) => value !== data[index % 4]) ? data.join(",") : "";
    }
    if (action === "thinking") return [0, 1, 2].map(i => region(i / 3, 0, (i + 1) / 3, 1));
    if (action === "waiting") return [
      region(0, 0, .4, .5), region(.6, 0, 1, .5),
      region(0, .5, .4, 1), region(.6, .5, 1, 1),
    ];
    return [region(0, 0, 1, 1)];
  }

  async function sample(stage, moving) {
    const seen = [];
    const deadline = Date.now() + 4000;
    for (let frame = 1; ; frame++) {
      const path = `avatar-frames/${name}-${stage}-${String(frame).padStart(2, "0")}.png`;
      const png = await avatar.screenshot({ path });
      const regions = await page.evaluate(pixels, { source: png.toString("base64"), action: moving ? mood : null });
      for (const [index, part] of regions.entries()) {
        seen[index] ??= new Set();
        if (part) seen[index].add(part);
      }
      if (!moving && (!regions[0] || seen[0].size !== 1)) throw new Error(`${name} 头像空白或未静止：${path}`);
      if (frame < 12) continue;
      if (!moving || seen.every(part => part.size >= 4)) return;
      if (Date.now() >= deadline) {
        throw new Error(`${name} 头像未持续变化：${path}，各区域不同帧数 ${seen.map(part => part.size)}`);
      }
    }
  }

  await page.mouse.move(0, 0);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  if (mood) {
    await sample("playing", true);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await sample("reduced", false);
    await page.emulateMedia({ reducedMotion: "no-preference" });
    await sample("resumed", true);
  } else {
    await sample("static", false);
  }
  await page.emulateMedia({ reducedMotion: null });
}
