async (page, openMemberWork) => {
  const patches = [];
  const runReads = [];
  page.on("request", request => {
    const url = new URL(request.url());
    if (url.pathname.includes("/changes/") && url.pathname.endsWith("/file")) patches.push(url.searchParams.get("key"));
    if (url.pathname.endsWith("/changes") && url.searchParams.has("run_id")) runReads.push(url.searchParams.get("run_id"));
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("项目").click();
  await button("群").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  await timeline.getByRole("button", { name: /请修改文件并发布结果/ }).click();
  const changed = timeline.getByRole("region", { name: "变更文件，共 5 个", exact: true });
  const toggle = changed.getByRole("button", { name: "变更文件 5 +3 −2", exact: true });
  await toggle.click();
  await changed.getByRole("button", { name: /note\.txt.*\+2.*−1/ }).waitFor();
  await changed.evaluate(node => Promise.allSettled(node.getAnimations({ subtree: true }).map(animation => animation.finished)));
  const summary = timeline.getByRole("button", { name: /5 个文件有变更/ });
  await summary.waitFor();
  const overview = await summary.innerText();
  if (patches.length || await summary.count() !== 1 || !overview.includes("+3") ||
      !overview.includes("−2")) throw new Error("回复变更摘要或按需读取不符");
  const answer = timeline.getByRole("article").filter({ has: page.getByText("结束", { exact: true }) });
  if (await answer.getByRole("button", { name: /5 个文件有变更/ }).count() !== 1) throw new Error("变更未关联到本次回复");
  const traceButton = answer.getByRole("button", { name: /查看追踪.*1 个步骤/ });
  await traceButton.waitFor();
  if (await answer.count() !== 1 || await answer.getByLabel("回复步骤").count() !== 1) throw new Error("同一回复的步骤或变更重复");
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const traceVisible = () => answer.locator(".reply-trace").evaluate(async node => {
    const row = node.closest(".message-actions");
    await Promise.allSettled(row.getAnimations().map(animation => animation.finished));
    const visible = node.checkVisibility({ opacityProperty: true });
    const actions = getComputedStyle(node.closest(".message-actions"));
    if (visible !== (actions.pointerEvents !== "none") || actions.opacity !== (visible ? "1" : "0")) {
      throw Error("追踪入口的可见性与点击状态不同步");
    }
    return visible;
  });
  await input.click();
  const height = await answer.evaluate(node => node.offsetHeight);
  if (await traceVisible()) throw new Error("普通回复在未悬停时显示了步骤");
  await answer.hover();
  if (!await traceVisible() || await answer.evaluate(node => node.offsetHeight) !== height) {
    throw new Error("悬停回复时步骤未显示或消息高度改变");
  }
  await traceButton.click();
  const trace = page.getByRole("dialog", { name: "追踪" });
  await trace.getByRole("list", { name: "实际步骤" }).getByRole("listitem").filter({ hasText: "编辑文件" }).waitFor();
  if (await trace.getByLabel("步骤详情").count()) throw Error("普通步骤不应另开详情");
  const traceChanges = trace.getByRole("button", { name: /5 个文件有变更/ });
  if (await traceChanges.innerText() !== overview || runReads.length || patches.length) throw Error("消息追踪没有复用本轮变更");
  await trace.getByRole("button", { name: "关闭追踪" }).click();
  await trace.waitFor({ state: "detached" });
  await input.click();
  if (await traceVisible()) throw new Error("移出回复后步骤仍可见");
  const draft = "核对这次修改后再补充";
  await input.fill(draft);
  const names = ["列名.txt", "表头.txt"];
  await page.locator('input[type="file"]').setInputFiles(names.map(name => ({
    name, mimeType: "text/plain", buffer: Buffer.from("待核对"),
  })));
  const attachments = page.getByRole("list", { name: "聊天框文件与附件", exact: true });
  const checkDraft = async () => {
    for (const name of names) await attachments.getByRole("button", { name, exact: true }).waitFor();
    if (await input.inputValue() !== draft || await attachments.getByRole("button", { name: /^移除附件 .+/ }).count() !== 2) {
      throw new Error("中文草稿或待发附件丢失");
    }
  };
  await checkDraft();
  await traceButton.focus();
  if (!await traceVisible()) throw new Error("键盘聚焦时未显示步骤");
  await page.keyboard.press("Enter");
  await trace.waitFor();
  if ((await trace.innerText()).includes("private-edit")) throw new Error("追踪泄漏内部编号");
  await page.keyboard.press("Escape");
  await trace.waitFor({ state: "detached" });
  if (!await traceButton.evaluate(el => el === document.activeElement)) throw new Error("关闭追踪后焦点没有返回原消息");
  await checkDraft();
  await page.screenshot({ path: "changes-reply.png" });
  if (await toggle.getAttribute("aria-expanded") === "false") await toggle.click();
  await summary.press("Enter");
  const dialog = page.getByRole("dialog", { name: "本次变更" });
  const files = dialog.getByRole("navigation", { name: "变更文件" });
  const diff = dialog.getByRole("region", { name: "文件差异" });
  await diff.getByText("new", { exact: true }).waitFor();
  await files.getByRole("button", { name: /note.txt/ }).click();
  await diff.getByText("second", { exact: true }).waitFor();
  const text = await diff.innerText();
  if (!text.includes("before") || !text.includes("after") || !text.includes("原目录已有改动") ||
      text.includes("private user") || text.includes("unverified later")) throw new Error("与本轮 Git 补丁不符");
  if (!(await dialog.innerText()).includes("编码") || !(await dialog.innerText()).includes("工作树未合入")) {
    throw new Error("显示的成员或合入状态不符");
  }
  await page.screenshot({ path: "changes-desktop.png" });
  if (!overview.includes("运行期间观察到") || !text.includes("你或其他程序")) {
    throw new Error("工作树差异未提醒可能混入同期用户编辑");
  }
  await page.setViewportSize({ width: 390, height: 844 });
  const visible = await files.getByRole("button", { name: /note.txt/ }).evaluate(button => {
    const rect = button.getBoundingClientRect();
    const list = button.closest("nav").getBoundingClientRect();
    return rect.top >= list.top && rect.bottom <= list.bottom;
  });
  if (!visible) throw new Error("窄屏未显示选中文件");
  await page.screenshot({ path: "changes-mobile.png" });
  if (await dialog.evaluate(el => el.scrollWidth > el.clientWidth)) throw new Error("窄屏对话框横向溢出");
  await files.getByRole("button", { name: /old.txt.*新名字.txt.*重命名/ }).click();
  await diff.getByText("新名字.txt", { exact: true }).waitFor();
  const paths = diff.getByRole("heading", { name: "old.txt → 新名字.txt", exact: true });
  await paths.waitFor();
  const ordered = await paths.evaluate(el => {
    const [original, renamed] = [...el.querySelectorAll("span")].map(item => item.getBoundingClientRect());
    return el.textContent === "old.txt → 新名字.txt" && original.width > 0 && renamed.width > 0 && original.right < renamed.left;
  });
  if (!ordered) throw Error("重命名未在文件差异区保留旧路径和新路径");
  const when = dialog.locator("header time");
  if (!Number.isFinite(Date.parse(await when.getAttribute("datetime"))) ||
      !await files.getByRole("button", { name: /新名字.txt/, pressed: true }).count()) {
    throw Error("核对变更时缺少执行时间或选中文件错误");
  }
  await files.getByRole("button", { name: /drop.txt.*删除/ }).click();
  await diff.getByText("removed", { exact: true }).waitFor();
  await files.getByRole("button", { name: /bin.dat/ }).click();
  await diff.getByText(/二进制文件/).waitFor();
  if (patches.length !== 4) throw new Error("二进制不得额外加载补丁");
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  if (!await summary.evaluate(el => el === document.activeElement) || !await traceButton.isVisible()) {
    throw new Error("关闭变更后未保留焦点或追踪入口");
  }
  await checkDraft();
  await page.reload();
  await toggle.press("Enter");
  await traceButton.waitFor();
  if (await answer.getByLabel("回复步骤").getByLabel(/工具操作/).count()) throw new Error("重载后成功步骤仍在消息中展开");
  await checkDraft();
  await summary.click();
  await dialog.getByRole("button", { name: "定位触发消息" }).click();
  await timeline.locator('[data-located="true"]').waitFor();
  const touch = await page.context().browser().newPage({ hasTouch: true, viewport: { width: 1440, height: 900 } });
  try {
    await touch.goto(page.url());
    await touch.getByRole("button", { name: "项目", exact: true }).tap();
    await touch.getByRole("button", { name: "群", exact: true }).tap();
    await touch.getByRole("region", { name: "消息时间线" }).getByRole("button", { name: /请修改文件并发布结果/ }).tap();
    await touch.setViewportSize({ width: 390, height: 844 });
    const steps = touch.getByRole("button", { name: /查看追踪.*1 个步骤/ });
    await steps.waitFor();
    if (!await steps.evaluate(node => node.checkVisibility({ opacityProperty: true }))) throw new Error("触屏没有直接追踪入口");
    await touch.screenshot({ path: "changes-touch.png" });
    await steps.tap();
    await touch.getByRole("dialog", { name: "追踪" }).waitFor();
  } finally {
    await touch.close();
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  const { panel, records, result: detail } = await openMemberWork(page, "编码");
  const turn = records.find(row => row.kind === "turn" && row.title === "请修改文件并发布结果" && row.state === "succeeded");
  if (!turn) throw Error("未找到完成原任务的成员工作记录");
  await panel.getByRole("button", { name: /^请修改文件并发布结果 已完成$/ }).click();
  const filesSummary = detail.getByRole("button", { name: /5 个文件有变更/ });
  if (await filesSummary.innerText() !== overview || runReads.length !== 1 || runReads[0] !== turn.id) throw Error("工作结果没有读取原任务变更");
  await page.screenshot({ path: "changes-run.png" });
  await filesSummary.click();
  await files.getByRole("button", { name: /note.txt/ }).click();
  await diff.getByText("second", { exact: true }).waitFor();
  if (await diff.innerText() !== text) throw Error("工作结果的文件差异与原消息不符");
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  if (!await filesSummary.evaluate(el => el === document.activeElement)) throw Error("退出差异后没有回到工作结果");
  await page.keyboard.press("Escape");
  await detail.waitFor({ state: "detached" });
  await panel.getByRole("button", { name: "关闭详情" }).click();
  await checkDraft();
  await traceButton.press("Enter");
  await traceChanges.click();
  await files.getByRole("button", { name: /note.txt/ }).click();
  await diff.getByText("second", { exact: true }).waitFor();
  if (await diff.innerText() !== text || runReads.length !== 1) throw Error("追踪差异与消息不一致或重复读取变更摘要");
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  if (!await traceChanges.evaluate(el => el === document.activeElement)) throw Error("退出差异后没有回到本轮追踪");
  await page.screenshot({ path: "changes-trace.png" });
  await trace.getByRole("button", { name: "关闭追踪" }).click();
  return "changes-e2e passed";
}
