async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole("button", { name: "测试", exact: true }).click();
  await page.getByRole("button", { name: "群", exact: true }).click();
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const tree = page.getByRole("navigation", { name: "项目与频道" });
  async function fixture(action) {
    const status = await page.evaluate(async action => (await fetch("/__fixture/" + action, { method: "POST" })).status, action);
    if (status !== 204) throw new Error(`夹具操作 ${action} 返回 ${status}`);
  }
  async function defaultMember(label) {
    await tree.getByRole("button", { name: "管理频道 群", exact: true }).click();
    const selection = page.getByLabel("默认接话人");
    await selection.getByRole("option", { name: "导出开发", exact: true }).waitFor({ state: "attached" });
    await selection.selectOption({ label });
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await selection.waitFor({ state: "detached" });
  }
  await defaultMember("导出开发");
  if (await page.getByLabel("仅公开", { exact: true }).count()) throw new Error("旧发送模式仍存在");
  const timeline = page.getByRole("region", { name: "消息时间线" });
  await input.fill("请回复一条导出进度样本");
  await input.press("Enter");

  const running = page.getByRole("region", { name: "当前运行" });
  await running.getByText("先核对导出路径").waitFor();
  await timeline.getByText("请回复一条导出进度样本", { exact: true }).waitFor();
  if (await timeline.getByText(/消息处理中|已交给|等待启动|本轮运行结束/).count()) throw new Error("安排过程占据消息行");
  const progress = page.getByRole("region", { name: "回复进度" });
  const developer = progress.getByRole("group", { name: "导出开发", exact: true });
  await developer.getByRole("button", { name: "停止运行" }).waitFor();
  await page.screenshot({ path: "chat-first-text.png" });
  await fixture("start-tool");
  await running.getByText("进行中", { exact: true }).waitFor();
  await running.getByText("bash", { exact: true }).waitFor();
  await running.getByText("go test", { exact: true }).waitFor();
  if (await running.getByText("fixture-tool-key").count()) throw new Error("native tool ID was rendered");
  await page.screenshot({ path: "live-desktop.png" });

  await page.getByRole("button", { name: "提及成员" }).click();
  await page.getByRole("button", { name: "导出复核 · 协作", exact: true }).click();
  await input.fill("请并行复核");
  await input.press("Enter");
  await timeline.getByText("正在比对两份样本", { exact: true }).waitFor();
  const secondQuestion = timeline.getByRole("article").filter({ hasText: "请并行复核" });
  await secondQuestion.getByText("你", { exact: true }).waitFor();
  if ((await secondQuestion.getAttribute("data-grouped")) !== "false") throw new Error("发言人切换后误合并用户消息");
  const reviewer = progress.getByRole("group", { name: "导出复核", exact: true });
  await page.screenshot({ path: "chat-two-members.png" });
  await reviewer.getByRole("button", { name: "停止运行" }).click();
  await timeline.getByText("已停止，未完成的回复未发送", { exact: true }).waitFor();
  if (!await developer.getByRole("button", { name: "停止运行" }).isEnabled()) throw new Error("停止影响了另一位成员");
  await page.screenshot({ path: "chat-target-stopped.png" });

  const queuedText = "请接着确认旧版 CSV 的列名";
  const queued = timeline.getByRole("article").filter({ hasText: queuedText });
  await input.fill(queuedText);
  await input.press("Enter");
  await queued.getByText("导出开发 · 排队中", { exact: true }).waitFor();
  if (await timeline.getByText(/消息处理中|已交给|等待启动|本轮运行结束/).count()) throw new Error("安排过程占据消息行");
  const queuedOrder = await timeline.innerText();
  if (!/请回复一条导出进度样本[\s\S]*先核对导出路径[\s\S]*go test[\s\S]*请接着确认旧版 CSV 的列名/.test(queuedOrder)) {
    throw new Error("后发的排队消息改变了先前工具活动的顺序");
  }
  await page.screenshot({ path: "chat-queued.png" });

  await page.evaluate(() => {
    window.addEventListener("resize", () => {
      window.firstResize = [window.innerWidth, document.documentElement.scrollWidth];
    }, { once: true });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.waitForFunction(() => window.firstResize);
  const [viewport, documentWidth] = await page.evaluate(() => window.firstResize);
  if (documentWidth > viewport) throw new Error(`切到 ${viewport} 像素时页面宽度为 ${documentWidth} 像素`);
  await page.getByRole("button", { name: "项目", exact: true }).waitFor();
  if (await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) throw new Error("窄屏聊天页面溢出");
  await page.screenshot({ path: "live-mobile.png" });
  await input.fill("稍后补充的草稿");
  await page.getByRole("button", { name: "项目", exact: true }).click();
  await page.getByRole("button", { name: "Agent 运行日志" }).click();
  await page.getByRole("heading", { name: "Agent 运行日志" }).waitFor();
  await page.screenshot({ path: "journal-mobile.png" });
  await page.getByRole("button", { name: "聊天", exact: true }).click();
  if (await input.inputValue() !== "稍后补充的草稿") throw new Error("navigation lost the draft");

  await fixture("disconnect-events");
  const offline = page.getByText("连接中断，正在重连", { exact: true });
  await offline.waitFor();
  await queued.getByText("导出开发 · 排队中", { exact: true }).waitFor();
  await page.screenshot({ path: "chat-sse-offline.png" });
  await fixture("advance");
  const reconnected = page.waitForResponse(response => {
    const url = new URL(response.url());
    return url.pathname === "/api/v1/events" && url.searchParams.get("after") && response.status() === 200;
  });
  await fixture("reconnect-events");
  await reconnected;
  await offline.waitFor({ state: "hidden" });
  await queued.getByLabel("消息路由状态").waitFor({ state: "detached" });
  const queuedReply = timeline.getByText("旧版 CSV 的列名已经确认", { exact: true });
  await queuedReply.waitFor();
  if (await queued.count() !== 1 || await queuedReply.count() !== 1) throw new Error("重连后排队消息或回复重复");
  await timeline.getByText("go test", { exact: true }).waitFor();
  if (await timeline.getByText("go test", { exact: true }).count() !== 1) throw new Error("final reply appeared more than once");
  if (await timeline.getByText("先核对导出路径").count()) throw new Error("正式回复未替换临时文字");
  await page.screenshot({ path: "chat-sse-reconnected.png" });
  if (await timeline.getByText(/消息处理中|已交给|本轮运行结束/).count()) throw new Error("重连后出现冗余状态行");
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await timeline.getByRole("button", { name: "复制代码", exact: true }).press("Enter");
  await timeline.getByRole("button", { name: "已复制", exact: true }).waitFor();
  if (await page.evaluate(() => navigator.clipboard.readText()) !== "go test ./...\n") {
    throw new Error("copied code did not match the message");
  }
  await timeline.getByRole("button", { name: /导出说明\.txt/ }).click();
  await page.getByRole("dialog").getByText("空导出应保留表头。").waitFor();
  await page.keyboard.press("Escape");

  await input.fill("请检查失败后的答复");
  await input.press("Enter");
  const answer = "检查命令未成功，请查看日志后再试。";
  await timeline.getByText(answer, { exact: true }).waitFor();
  await timeline.getByText("失败", { exact: true }).waitFor();
  await fixture("finish-failure");
  const published = timeline.locator("[data-message]").filter({ hasText: answer });
  await published.getByText("失败", { exact: true }).click();
  await published.getByText(/此操作未成功/).waitFor();
  if (await timeline.getByText(answer, { exact: true }).count() !== 1 || await timeline.getByText("失败", { exact: true }).count() !== 1) {
    throw new Error("工具失败与回复未归入同一消息");
  }
  await page.screenshot({ path: "chat-failure-reply.png" });
  await page.reload();
  await published.waitFor();
  if (await timeline.getByText(answer, { exact: true }).count() !== 1) throw new Error("刷新后答复重复");
  await page.screenshot({ path: "chat-recovered.png" });
  await page.setViewportSize({ width: 1440, height: 490 });
  const original = timeline.getByText("请回复一条导出进度样本", { exact: true });
  await original.evaluate(node => node.scrollIntoView({ block: "start" }));
  const latest = page.getByRole("button", { name: "回到最新消息", exact: true });
  await latest.waitFor();
  const offset = await original.evaluate(node => node.getBoundingClientRect().top);
  await input.fill("切换频道时保留的草稿");
  await tree.getByRole("button", { name: "新建频道", exact: true }).click();
  await page.getByLabel("名称", { exact: true }).fill("复核进度");
  await page.getByRole("button", { name: "创建", exact: true }).click();
  await page.getByRole("heading", { name: "复核进度", exact: true }).waitFor();
  if (await input.inputValue()) throw new Error("草稿跨频道显示");
  await tree.getByRole("button", { name: "群", exact: true }).click();
  await original.waitFor();
  await latest.waitFor();
  if (Math.abs(await original.evaluate(node => node.getBoundingClientRect().top) - offset) > 1 ||
    await input.inputValue() !== "切换频道时保留的草稿") throw new Error("切回后阅读位置或草稿丢失");
  await page.screenshot({ path: "chat-anchor.png" });
  await latest.click();
  await latest.waitFor({ state: "hidden" });
  await input.fill("");
  await page.setViewportSize({ width: 390, height: 844 });

  const channelTools = page.getByRole("navigation", { name: "频道工具" });
  const more = channelTools.getByText("更多", { exact: true });
  async function showTasks() {
    await channelTools.getByRole("button", { name: "任务", exact: true }).click();
    await page.getByRole("region", { name: "任务", exact: true }).waitFor();
  }
  await more.click();
  await channelTools.getByRole("button", { name: "成果", exact: true }).click();
  const library = page.getByRole("region", { name: "成果" });
  await library.getByRole("button", { name: "导出截图.png", exact: true }).click();
  if (await library.getByText("版本正文（Base64）").count()) throw new Error("the image was shown as Base64");
  await library.getByRole("button", { name: "预览或下载" }).click();
  const imagePreview = page.getByRole("dialog", { name: "导出截图.png" });
  const image = imagePreview.getByRole("img", { name: "导出截图.png" });
  await image.waitFor();
  if (await image.evaluate(async element => { await element.decode(); return element.naturalWidth; }) !== 3) {
    throw new Error("the file preview did not recover the PNG");
  }
  const downloadEvent = page.waitForEvent("download");
  await imagePreview.getByRole("link", { name: "下载附件" }).click();
  if ((await downloadEvent).suggestedFilename() !== "导出截图.png") throw new Error("wrong downloaded filename");
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "关闭详情", exact: true }).click();

  await page.setViewportSize({ width: 1440, height: 900 });
  const csvRequest = "请开始修复导出列顺序，必须兼容旧版 CSV";
  const csvSummary = "旧版 CSV 列顺序已经修复";
  await input.fill(csvRequest);
  await input.press("Enter");
  await timeline.getByText(`已提交供你验收：${csvSummary}`, { exact: true }).waitFor();
  const taskList = page.getByRole("region", { name: "任务列表", exact: true });
  await showTasks();
  await taskList.getByRole("button", { name: `${csvRequest} · 已提交`, exact: true }).waitFor();
  await timeline.getByText("任务已提交，等待验收", { exact: true }).waitFor();
  await timeline.getByText("独立验证结果未知", { exact: true }).waitFor();
  await progress.waitFor({ state: "detached" });
  if (await timeline.getByText("本轮运行结束", { exact: true }).count()) throw new Error("任务提交产生了独立的结束消息");
  if (await timeline.getByText("用户已接纳", { exact: true }).count()) throw new Error("任务提交时已显示用户接纳");
  await page.screenshot({ path: "task-submitted.png" });
  await taskList.getByRole("button", { name: `${csvRequest} · 已提交`, exact: true }).click();
  const taskDetail = page.getByRole("region", { name: "任务详情", exact: true });
  const source = taskDetail.getByRole("button", { name: "查看开工原话", exact: true });
  const results = taskDetail.getByText("提交、验证与验收", { exact: true });
  await source.waitFor();
  const draft = "回到原话后继续编辑";
  await input.fill(draft);
  await results.press("Enter");
  await taskDetail.getByRole("region", { name: "提交记录" }).getByText(csvSummary, { exact: true }).waitFor();
  await taskDetail.getByRole("region", { name: "独立验证" }).getByText("尚无验证记录。", { exact: true }).waitFor();
  await taskDetail.getByRole("region", { name: "人工验收" }).getByText("尚无人工验收。", { exact: true }).waitFor();
  await taskDetail.getByLabel("人工决定").selectOption("rejected");
  if (await taskDetail.getByRole("checkbox", { name: /修复/ }).count() || await taskDetail.getByText("修复来源").count()) {
    throw new Error("任务详情仍提供返修任务入口");
  }
  await page.screenshot({ path: "task-records.png" });
  const verification = taskDetail.getByRole("region", { name: "独立验证" });
  const evidence = "已核对提交记录中的固定成果版本数";
  const count = taskDetail.getByRole("region", { name: "提交记录" }).getByText("固定成果版本数");
  await count.waitFor();
  if (await count.evaluate(label => label.nextElementSibling?.textContent) !== "1") throw new Error("本次提交应当固定一个成果版本");
  await verification.getByLabel("验证方式").fill("检查固定成果版本");
  await verification.getByLabel("验证结论").selectOption("passed");
  await verification.getByLabel("验证证据").fill(evidence);
  await verification.getByRole("button", { name: "记录独立验证" }).click();
  await verification.getByText(evidence, { exact: true }).waitFor();
  await taskDetail.getByText("尚无人工验收。", { exact: true }).waitFor();
  await timeline.getByText("独立验证通过", { exact: true }).waitFor();
  await timeline.getByText("任务已提交，等待验收", { exact: true }).waitFor();
  await verification.scrollIntoViewIfNeeded();
  await page.screenshot({ path: "task-verification.png" });
  await taskDetail.getByText("任务内协作", { exact: true }).click();
  const handback = taskDetail.getByRole("region", { name: "报告与回交" });
  await handback.scrollIntoViewIfNeeded();
  await page.screenshot({ path: "task-handover.png" });
  await source.click();
  await taskDetail.waitFor({ state: "hidden" });
  await timeline.locator('[data-located="true"]').getByText(csvRequest, { exact: true }).waitFor();
  if (await input.inputValue() !== draft) throw new Error("查看开工原话后草稿丢失");
  await page.screenshot({ path: "task-origin.png" });
  await input.fill("");

  await page.getByRole("button", { name: "收件箱", exact: true }).click();
  const inbox = page.getByRole("dialog", { name: "收件箱", exact: true });
  const review = inbox.getByRole("article").filter({ hasText: csvSummary });
  await review.getByRole("heading", { name: "请验收此项交付", exact: true }).waitFor();
  const reviewNote = "已核对旧版 CSV 列名和顺序";
  await review.getByRole("button", { name: "拒收", exact: true }).waitFor();
  if (await review.getByRole("button", { name: /修复/ }).count()) throw new Error("收件箱仍允许派生返修任务");
  await review.getByLabel("验收意见").fill(reviewNote);
  await page.screenshot({ path: "task-review-pending.png" });
  await review.getByRole("button", { name: "接纳提交", exact: true }).click();
  await inbox.getByText("暂无待决事项", { exact: true }).waitFor();
  await inbox.getByRole("button", { name: "已答回执", exact: true }).click();
  await review.getByText(`答复已保存 · 接纳提交 · ${reviewNote}`, { exact: true }).waitFor();
  await page.screenshot({ path: "task-review-receipt.png" });
  await inbox.getByRole("button", { name: "关闭收件箱", exact: true }).click();
  await showTasks();
  await taskList.getByRole("button", { name: `${csvRequest} · 已接纳`, exact: true }).waitFor();
  await timeline.getByText("用户已接纳", { exact: true }).waitFor();
  await page.screenshot({ path: "task-accepted.png" });
  await taskList.getByRole("button", { name: `${csvRequest} · 已接纳`, exact: true }).press("Enter");
  await results.press("Enter");
  const accepted = taskDetail.getByRole("region", { name: "人工验收" });
  await verification.getByText(evidence, { exact: true }).waitFor();
  await accepted.getByText(reviewNote, { exact: true }).waitFor();
  await accepted.scrollIntoViewIfNeeded();
  await page.screenshot({ path: "task-accepted-receipt.png" });
  await page.getByRole("button", { name: "关闭详情", exact: true }).click();
  await page.reload();
  await timeline.getByText("用户已接纳", { exact: true }).waitFor();
  await timeline.getByText("独立验证通过", { exact: true }).waitFor();
  if (await timeline.getByRole("button", { name: "查看关联任务", exact: true }).count() !== 1 ||
    await timeline.getByText("任务已提交，等待验收", { exact: true }).count()) throw new Error("刷新后验收状态或任务入口错误");
  await page.screenshot({ path: "task-reloaded.png" });
  await page.setViewportSize({ width: 390, height: 844 });

  await input.fill("手机查看任务的草稿");
  await showTasks();
  await input.waitFor({ state: "hidden" });
  await taskList.getByRole("button", { name: `${csvRequest} · 已接纳`, exact: true }).click();
  await source.waitFor();
  await page.screenshot({ path: "task-detail-mobile.png" });
  await source.press("Enter");
  await taskDetail.waitFor({ state: "hidden" });
  const located = timeline.locator('[data-located="true"]').getByText(csvRequest, { exact: true });
  await located.waitFor();
  await input.waitFor();
  const [textBox, inputBox] = await Promise.all([located.boundingBox(), input.boundingBox()]);
  if (!textBox || !inputBox || textBox.y < 0 || textBox.y + textBox.height > inputBox.y ||
    await input.inputValue() !== "手机查看任务的草稿") throw new Error("手机未返回任务原话或草稿丢失");
  await page.screenshot({ path: "task-origin-mobile.png" });
  await input.fill("请回复，本轮模拟故障");
  await input.press("Enter");
  await page.getByText("运行失败", { exact: true }).waitFor();
  await timeline.getByText("合成验证工具失败", { exact: true }).waitFor();
  await page.screenshot({ path: "failure-mobile.png" });

  await input.fill("请回复，本轮模拟故障，隐藏技术诊断");
  await input.press("Enter");
  await timeline.getByText("提供方报告执行失败，请查看运行日志。", { exact: true }).waitFor();
  if (await timeline.getByText("synthetic-secret", { exact: false }).count()) throw new Error("private diagnostic was rendered");

  await page.setViewportSize({ width: 1440, height: 900 });
  await tree.getByRole("button", { name: "历史频道", exact: true }).click();
  await page.getByRole("heading", { name: "历史频道", exact: true }).waitFor();
  await fixture("route-unavailable");
  await input.fill("离线保存原消息");
  await input.press("Enter");
  await timeline.getByText("离线保存原消息", { exact: true }).waitFor();
  await timeline.getByLabel("消息路由状态").last().waitFor();
  await page.screenshot({ path: "routing-offline.png" });

  await page.getByRole("button", { name: "提及成员" }).click();
  await page.getByRole("button", { name: "导出开发 · 协作", exact: true }).click();
  await input.fill("离线直接投递");
  await input.press("Enter");
  await timeline.getByText("已收到明确发给我的消息", { exact: true }).waitFor();

  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("button", { name: "项目", exact: true }).click();
  await page.getByRole("button", { name: "新建项目", exact: true }).click();
  await page.getByLabel("名称", { exact: true }).fill("浏览器新项目");
  await page.getByRole("button", { name: "创建", exact: true }).click();
  await page.getByRole("heading", { name: "日常", exact: true }).waitFor();
  await input.waitFor();
  await page.setViewportSize({ width: 1440, height: 900 });
  await input.fill("归档后仍可查看的消息");
  await input.press("Enter");
  await timeline.getByText("归档后仍可查看的消息").waitFor();
  await timeline.getByRole("button", { name: "重新安排", exact: true }).waitFor();
  await page.screenshot({ path: "no-available-recipient.png" });
  await tree.getByRole("button", { name: "管理频道 日常", exact: true }).click();
  await page.getByLabel("名称", { exact: true }).fill("归档验证频道");
  await page.getByLabel("简介", { exact: true }).fill("保留全部聊天记录");
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await page.getByRole("heading", { name: "归档验证频道", exact: true }).waitFor();
  await tree.getByRole("button", { name: "管理频道 归档验证频道", exact: true }).click();
  await page.getByRole("button", { name: "归档", exact: true }).click();
  await tree.getByText("已归档频道", { exact: true }).waitFor();
  await page.getByText("已归档，历史只读。恢复后可继续协作。", { exact: true }).waitFor();
  if (await input.count()) throw new Error("archived channel still shows the composer");
  await timeline.getByText("归档后仍可查看的消息").waitFor();
  await page.screenshot({ path: "archived-channel.png" });
  await tree.getByRole("button", { name: "管理频道 归档验证频道", exact: true }).click();
  await page.getByRole("button", { name: "恢复", exact: true }).click();
  await input.waitFor();
  await tree.getByRole("button", { name: "管理项目 浏览器新项目", exact: true }).click();
  await page.getByLabel("名称", { exact: true }).fill("归档验证项目");
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await tree.getByRole("button", { name: "管理项目 归档验证项目", exact: true }).click();
  await page.getByRole("button", { name: "归档", exact: true }).click();
  await tree.getByText("已归档项目", { exact: true }).waitFor();
  await page.getByText("已归档，历史只读。恢复后可继续协作。", { exact: true }).waitFor();
  await tree.getByRole("button", { name: "管理项目 归档验证项目", exact: true }).click();
  await page.getByRole("button", { name: "恢复", exact: true }).click();
  await input.waitFor();

  await tree.getByRole("button", { name: "管理频道 归档验证频道", exact: true }).click();
  await page.getByRole("button", { name: "永久删除", exact: true }).click();
  const confirm = page.getByRole("textbox", { name: "输入名称 归档验证频道 确认" });
  const purge = page.getByRole("button", { name: "确认永久删除", exact: true });
  await confirm.fill("归档验证频道 ");
  if (await purge.isEnabled()) throw new Error("a different confirmation matched");
  await page.screenshot({ path: "delete-channel-confirmation.png" });
  await confirm.fill("归档验证频道");
  await purge.click();
  await page.getByText("归档验证频道已永久删除。", { exact: true }).waitFor();
  await tree.getByRole("button", { name: "归档验证频道", exact: true }).waitFor({ state: "detached" });
  await tree.getByRole("button", { name: "管理项目 归档验证项目", exact: true }).click();
  await page.getByRole("button", { name: "永久删除", exact: true }).click();
  await page.getByRole("textbox", { name: "输入名称 归档验证项目 确认" }).fill("归档验证项目");
  await purge.click();
  await page.getByText("归档验证项目已永久删除。", { exact: true }).waitFor();
  await tree.getByRole("button", { name: "归档验证项目", exact: true }).waitFor({ state: "detached" });
  await tree.getByRole("button", { name: "测试", exact: true }).waitFor();
  await tree.getByRole("button", { name: "测试", exact: true }).click();
  await tree.getByRole("button", { name: "群", exact: true }).click();
  await input.waitFor();
  const terminal = channelTools.getByRole("button", { name: "终端", exact: true });
  if (await terminal.isVisible()) throw new Error("secondary tool was visible in the header");
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await more.press("Enter");
    await terminal.waitFor();
    const toolsBox = await channelTools.getByRole("region", { name: "频道运维" }).boundingBox();
    if (!toolsBox || toolsBox.x < 0 || toolsBox.x + toolsBox.width > width) throw new Error("channel tools overflow the viewport");
    await page.screenshot({ path: `channel-tools-${width}.png` });
    await terminal.press("Escape");
    await terminal.waitFor({ state: "hidden" });
    if (!(await more.evaluate(element => document.activeElement === element))) throw new Error("closing channel tools lost keyboard focus");
  }
  const shortcut = page.getByRole("combobox", { name: "发送快捷键", exact: true });
  const initialShortcut = await shortcut.inputValue();
  for (const [width, height] of [[1440, 490], [390, 844]]) {
    await page.setViewportSize({ width, height });
    for (const value of ["enter", "modifier"]) {
      await shortcut.selectOption(value);
      const documentHeight = await page.evaluate(() => document.documentElement.scrollHeight);
      if (documentHeight > height) throw new Error(`发送快捷键 ${value} 使 ${width}×${height} 的页面增高到 ${documentHeight}`);
    }
  }
  await shortcut.selectOption(initialShortcut);
  await showTasks();
  await page.getByRole("button", { name: "关闭详情", exact: true }).click();
  await input.waitFor();
  if (await terminal.isVisible()) throw new Error("channel tools stayed open after navigation");

  await page.getByRole("button", { name: "项目", exact: true }).click();
  await page.getByRole("button", { name: "Agent 运行日志" }).click();
  const runs = page.getByRole("region", { name: "运行列表" });
  await runs.getByRole("button", { name: /^已完成/ }).first().click();
  const runDetails = page.getByRole("region", { name: "运行详情" });
  const technical = runDetails.getByText("查看技术标识", { exact: true }).first();
  const runId = runDetails.getByText("运行 ID", { exact: true });
  await technical.waitFor();
  if (await runId.isVisible()) throw new Error("run ID was visible before expanding technical details");
  await technical.press("Enter");
  await runId.waitFor();
  await page.screenshot({ path: "run-technical-evidence.png" });
  return "live-chat-e2e passed";
}
