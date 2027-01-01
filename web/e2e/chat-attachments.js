async entryPage => {
  const page = await entryPage.context().newPage();
  const consoleErrors = [];
  page.on("console", message => {
    if (message.type() === "error") consoleErrors.push(message.text());
  });
  page.on("pageerror", error => {
    consoleErrors.push(error instanceof Error ? error.message : String(error));
  });
  try {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(entryPage.url());
    await page.getByRole("button", { name: "项目", exact: true }).click();
    await page.getByRole("button", { name: "群", exact: true }).click();
    const input = page.getByRole("textbox", { name: "消息", exact: true });
    const menuTrigger = page.getByRole("button", { name: "添加附件或引用文件、任务", exact: true });
    const chosenName = "原稿 [一].txt";
    let releaseUpload;
    const uploadGate = new Promise(resolve => { releaseUpload = resolve; });
    const chosenUpload = url => url.pathname.endsWith("/attachments") && url.searchParams.get("name") === chosenName;
    let chooserCount = 0;
    let uploadRequestCount = 0;
    let chosenUploadCount = 0;
    page.on("filechooser", () => { chooserCount += 1; });
    page.on("request", request => {
      const url = new URL(request.url());
      if (request.method() === "POST" && url.pathname.endsWith("/attachments")) {
        uploadRequestCount += 1;
        if (chosenUpload(url)) chosenUploadCount += 1;
      }
    });
    await page.route(chosenUpload, async route => {
      await uploadGate;
      await route.continue();
    });
    async function openAttachmentChooser(expectedCount) {
      await menuTrigger.click();
      const menuItem = page.getByRole("menuitem", { name: "添加附件", exact: true });
      await menuItem.waitFor();
      const [chooser] = await Promise.all([
        page.waitForEvent("filechooser"),
        menuItem.click(),
      ]);
      if (chooserCount !== expectedCount) {
        throw new Error(`预期触发 ${expectedCount} 次文件选择，实际 ${chooserCount} 次`);
      }
      return chooser;
    }
    await input.fill("保留草稿");
    const menu = page.getByRole("menu", { name: "文件操作" });
    const attach = menu.getByRole("menuitem", { name: "添加附件" });
    const reference = menu.getByRole("menuitem", { name: "引用文件或任务" });
    const artifacts = menu.getByRole("menuitem", { name: "频道产物" });
    const focused = locator => locator.evaluate(node => node === document.activeElement);
    const activeItem = locator => locator.evaluate(item => {
      const menu = item.closest('[role="menu"]');
      return menu === document.activeElement && item.id !== "" && menu.getAttribute("aria-activedescendant") === item.id;
    });
    await menuTrigger.press("Space");
    if (!await activeItem(attach)) throw new Error("空格打开文件菜单后没有定位到添加附件");
    await page.keyboard.press("End");
    if (!await activeItem(artifacts)) throw new Error("End 没有定位到频道产物");
    await page.keyboard.press("ArrowUp");
    if (!await activeItem(reference)) throw new Error("从频道产物向上没有定位到引用入口");
    await page.keyboard.press("Home");
    if (!await activeItem(attach)) throw new Error("Home 没有回到添加附件");
    await page.keyboard.press("Escape");
    if (!await focused(menuTrigger)) throw new Error("退出文件菜单后没有回到附件按钮");
    await menuTrigger.press("Enter");
    if (!await activeItem(attach)) throw new Error("回车打开文件菜单后没有定位到添加附件");
    await page.keyboard.press("Tab");
    if (await menu.count() || !await focused(page.getByRole("button", { name: "发送", exact: true }))) {
      throw new Error("Tab 没有退出菜单并移到发送按钮");
    }
    await menuTrigger.press("ArrowDown");
    if (!await activeItem(attach)) throw new Error("向下键打开文件菜单后没有定位到添加附件");
    await page.keyboard.press("Shift+Tab");
    if (await menu.count() || !await focused(input)) throw new Error("Shift+Tab 没有退出菜单并移到消息输入框");
    await input.focus();
    await input.evaluate(node => node.setSelectionRange(1, 3));
    await menuTrigger.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");
    const search = page.getByRole("searchbox", { name: "搜索项目文件" });
    if (!await focused(search)) throw new Error("打开引用后没有聚焦搜索框");
    await page.keyboard.press("Escape");
    await page.locator("dialog.reference-picker").waitFor({ state: "detached" });
    if (!await focused(input) || !await input.evaluate(node => node.selectionStart === 1 && node.selectionEnd === 3)) {
      throw new Error("关闭引用后没有恢复消息输入框和原先的选区");
    }
    const canceledChooser = await openAttachmentChooser(1);
    await canceledChooser.setFiles([]);
    if (chooserCount !== 1 || uploadRequestCount !== 0 || await page.getByRole("list", { name: "附件上传" }).getByRole("listitem").count() !== 0) {
      throw new Error("取消选择附件后不应触发上传或显示上传项");
    }
    const firstChooser = await openAttachmentChooser(2);
    await firstChooser.setFiles({ name: chosenName, mimeType: "text/plain", buffer: Buffer.from("真实文件内容") });
    await page.getByRole("list", { name: "附件上传" }).getByText(chosenName).waitFor();
    await page.getByRole("button", { name: "另一个频道", exact: true }).click();
    const accepted = page.waitForResponse(response => chosenUpload(new URL(response.url())) && response.status() === 201);
    releaseUpload();
    await accepted;
    if (chooserCount !== 2 || chosenUploadCount !== 1) {
      throw new Error(`预期首次仅上传 1 次 ${chosenName}，实际选择 ${chooserCount} 次、上传 ${chosenUploadCount} 次`);
    }
    if (await input.inputValue() !== "" || await page.getByRole("button", { name: chosenName, exact: true }).count()) {
      throw new Error("the upload crossed channels");
    }
    await page.getByRole("button", { name: "群", exact: true }).click();
    const attachments = page.getByRole("list", { name: "聊天框文件与附件", exact: true });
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
    const reselectChooser = await openAttachmentChooser(3);
    const reselected = page.waitForResponse(response => chosenUpload(new URL(response.url())) && response.status() === 201);
    await reselectChooser.setFiles({ name: chosenName, mimeType: "text/plain", buffer: Buffer.from("真实文件内容") });
    await reselected;
    if (chooserCount !== 3 || chosenUploadCount !== 2) {
      throw new Error(`预期重复选择同名文件累计上传 2 次，实际选择 ${chooserCount} 次、上传 ${chosenUploadCount} 次`);
    }
    await attachments.getByRole("button", { name: chosenName, exact: true }).waitFor();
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
    if (consoleErrors.length) throw new Error(`页面控制台出现错误：${consoleErrors.join(" | ")}`);
    return "chat-attachments-e2e passed";
  } finally {
    await page.close();
  }
}
