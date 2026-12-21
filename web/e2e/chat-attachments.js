async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole("button", { name: "测试", exact: true }).click();
  await page.getByRole("button", { name: "群", exact: true }).click();
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const chosenName = "原稿 [一].txt";
  let releaseUpload;
  const uploadGate = new Promise(resolve => { releaseUpload = resolve; });
  const chosenUpload = url => url.pathname.endsWith("/attachments") && url.searchParams.get("name") === chosenName;
  await page.route(chosenUpload, async route => {
    await uploadGate;
    await route.continue();
  });
  await input.fill("保留草稿");
  await page.getByRole("button", { name: "添加附件或引用文件、任务", exact: true }).click();
  await page.getByRole("menuitem", { name: "添加附件", exact: true }).waitFor();
  await page.keyboard.press("Escape");
  await page.locator('input[type="file"]').setInputFiles({ name: chosenName, mimeType: "text/plain", buffer: Buffer.from("真实文件内容") });
  await page.getByRole("list", { name: "附件上传" }).getByText(chosenName).waitFor();
  await page.getByRole("button", { name: "另一个频道", exact: true }).click();
  const accepted = page.waitForResponse(response => chosenUpload(new URL(response.url())) && response.status() === 201);
  releaseUpload();
  await accepted;
  if (await input.inputValue() !== "" || await page.getByRole("button", { name: chosenName, exact: true }).count()) {
    throw new Error("the upload crossed channels");
  }
  await page.getByRole("button", { name: "群", exact: true }).click();
  const attachments = page.getByRole("list", { name: "随消息发送的附件" });
  await attachments.getByRole("button", { name: chosenName, exact: true }).waitFor();
  if (await input.inputValue() !== "保留草稿") throw new Error("the upload overwrote the draft");

  const dropped = await page.evaluateHandle(async () => {
    const canvas = document.createElement("canvas");
    canvas.width = 180;
    canvas.height = 96;
    const drawing = canvas.getContext("2d");
    drawing.fillStyle = "#134e4a";
    drawing.fillRect(0, 0, 180, 96);
    drawing.fillStyle = "#5eead4";
    drawing.fillRect(24, 23, 132, 50);
    const blob = await new Promise(resolve => canvas.toBlob(resolve, "image/png"));
    const data = new DataTransfer();
    data.items.add(new File([blob], "拖放图片.png", { type: "image/png" }));
    return data;
  });
  await input.dispatchEvent("dragover", { dataTransfer: dropped });
  await input.dispatchEvent("drop", { dataTransfer: dropped });
  await attachments.getByRole("button", { name: "拖放图片.png", exact: true }).waitFor();

  const pasted = await page.evaluateHandle(() => {
    const data = new DataTransfer();
    data.setData("text/plain", "继续编辑");
    data.items.add(new File(["从剪贴板来的文件"], "粘贴文件.txt", { type: "text/plain" }));
    return data;
  });
  const allowedText = await input.evaluate((element, clipboardData) => element.dispatchEvent(
    new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }),
  ), pasted);
  if (!allowedText || await input.inputValue() !== "保留草稿") throw new Error("the file paste interrupted text editing");
  await attachments.getByRole("button", { name: "粘贴文件.txt", exact: true }).waitFor();

  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.evaluate(async () => {
    const canvas = document.createElement("canvas");
    canvas.width = 3;
    canvas.height = 3;
    canvas.getContext("2d").fillRect(0, 0, 3, 3);
    const blob = await new Promise(resolve => canvas.toBlob(resolve, "image/png"));
    await navigator.clipboard.write([new ClipboardItem({ "image/png": blob })]);
  });
  const clipboardUpload = page.waitForResponse(response =>
    new URL(response.url()).pathname.endsWith("/attachments") && response.status() === 201);
  await input.press("ControlOrMeta+V");
  const clipboardName = new URL((await clipboardUpload).url()).searchParams.get("name");
  if (!clipboardName?.endsWith(".png")) throw new Error("keyboard paste did not upload a clipboard image");
  await attachments.getByRole("button", { name: clipboardName, exact: true }).waitFor();

  const sent = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/messages") && response.request().method() === "POST");
  await page.getByRole("button", { name: "发送", exact: true }).click();
  const response = await sent;
  const body = response.request().postDataJSON();
  if (!response.ok() || new Set(body.attachment_ids).size !== 4 ||
    !body.attachment_ids.every(id => body.content.includes("/attachments/" + id + "/content"))) throw new Error("消息缺少附件来源");
  const timeline = page.getByRole("region", { name: "消息时间线" });
  await timeline.getByText("保留草稿", { exact: true }).waitFor();
  await timeline.getByRole("button", { name: chosenName, exact: true }).click();
  await page.getByRole("dialog").getByText("真实文件内容", { exact: true }).waitFor();
  await page.keyboard.press("Escape");
  await timeline.getByRole("button", { name: "拖放图片.png", exact: true }).click();
  const preview = page.getByRole("dialog", { name: "拖放图片.png" });
  const image = preview.getByRole("img", { name: "拖放图片.png", exact: true });
  await image.waitFor();
  if (await image.evaluate(async element => { await element.decode(); return element.naturalWidth; }) !== 180) {
    throw new Error("the uploaded image did not decode");
  }
  const downloaded = page.waitForEvent("download");
  await preview.getByRole("link", { name: "下载附件", exact: true }).click();
  if ((await downloaded).suggestedFilename() !== "拖放图片.png") throw new Error("wrong downloaded filename");
  await page.setViewportSize({ width: 390, height: 844 });
  if (await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) throw new Error("mobile attachment preview overflows");
  await page.screenshot({ path: "chat-attachment-preview.png" });
  return "chat-attachments-e2e passed";
}
