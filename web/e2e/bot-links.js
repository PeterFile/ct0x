async page => {
  page.setDefaultTimeout(15000);
  const button = (host, name) => host.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  const notice = page.locator(".member-notice").filter({ hasText: "已加入频道" });
  const admin = button(notice, "查看成员 频道管理员");
  await admin.locator("svg").waitFor();
  await admin.click();
  const menu = page.getByRole("menu", { name: /^频道管理员/ });
  await menu.waitFor();
  await page.screenshot({ path: "joined.png", animations: "disabled" });
  await page.keyboard.press("Escape");
  if (!await admin.evaluate(node => document.activeElement === node)) throw Error("关闭资料卡后未返回通知入口");
  const directed = page.locator(".message[data-outgoing=true] .chat-markdown").filter({ hasText: "请双人校对分别核对" });
  for (const role of ["文字", "表格"]) {
    const reviewer = button(directed, "查看成员 双人校对 " + role);
    await reviewer.click();
    const popup = page.getByRole("menu", { name: "双人校对 " + role, exact: true });
    await popup.waitFor();
    await page.screenshot({ path: "member-" + role + ".png", animations: "disabled" });
    await page.keyboard.press("Escape");
    await popup.waitFor({ state: "hidden" });
    if (!await reviewer.evaluate(node => document.activeElement === node)) {
      const focus = await page.evaluate(() => [document.activeElement?.tagName, document.activeElement?.getAttribute("aria-label")]);
      throw Error("资料卡关闭后没有回到原收件人 " + role + "，当前焦点 " + focus.join(" "));
    }
  }
  if (await directed.locator("p button").count()) throw Error("同名正文不应猜测收件人");
  await button(page, "添加附件或引用文件、任务").click();
  await page.getByRole("menuitem", { name: "频道产物", exact: true }).click();
  const artifacts = page.getByRole("dialog", { name: "项目产物" });
  const index = artifacts.getByRole("navigation", { name: "产物列表" });
  await index.getByText("频道产物", { exact: true }).waitFor();
  await index.getByText("没有匹配的产物", { exact: true }).waitFor();
  await page.screenshot({ path: "artifacts.png", animations: "disabled" });
  await button(index, "查看全部").click();
  await index.getByText("暂无产物", { exact: true }).waitFor();
  await button(artifacts, "关闭产物").click();
  await artifacts.waitFor({ state: "hidden" });
  await admin.waitFor();
  await button(page.getByRole("group", { name: "会话导航" }), "Bot").click();
  await button(page.locator("#project-list"), "小云").click();
  const user = page.locator(".message[data-outgoing=true] .chat-markdown");
  const answer = page.locator(".message[data-outgoing=false] .chat-markdown");
  await answer.filter({ hasText: "稍后交给" }).waitFor();
  if (await user.getByRole("button", { name: /频道管理员/ }).count()) throw Error("私聊沿用了频道资料入口");
  const original = await user.textContent();
  await button(page, "工作区设置").click();
  await button(page, "通用设置").click();
  await button(page, "English").click();
  await button(page, "Back to workspace").click();
  await button(user, "View Bot 记忆管理员").waitFor();
  if (await user.textContent() !== original) throw Error("切换语言改变了聊天内容");
  await page.screenshot({ path: "direct-en.png", animations: "disabled" });
  await button(page, "Workspace settings").click();
  await button(page, "General").click();
  await button(page, "简体中文").click();
  await button(page, "返回工作区").click();
  await button(user, "查看 Bot 记忆管理员").waitFor();
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await answer.scrollIntoViewIfNeeded();
    const aligned = await page.getByRole("region", { name: "消息时间线" }).evaluate(node => {
      const list = node.getBoundingClientRect();
      const heading = document.querySelector(".direct-heading")?.getBoundingClientRect();
      const stamp = node.querySelector('[role="separator"] time')?.getBoundingClientRect();
      const centered = box => box && Math.abs(box.left + box.width / 2 - list.left - list.width / 2) < 1;
      return centered(heading) && centered(stamp) && list.top < heading.bottom && !node.querySelector("article time");
    });
    if (!aligned) throw Error("私聊悬浮标题、时间分段或消息位置有误");
    await page.screenshot({ path: "references-" + width + ".png", animations: "disabled" });
    if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("消息横向溢出");
  }
  for (const [message, names] of [[user, ["小云", "记忆管理员"]], [answer, ["记忆管理员", "小圆"]]]) {
    for (const name of names) {
      const link = button(message, "查看 Bot " + name);
      if (await link.count() !== 1 || !await link.locator("svg").isVisible()) throw Error("缺少 Bot 头像或入口 " + name);
    }
  }
  if (await answer.locator("code button, a button").count()) throw Error("代码或链接中嵌套了 Bot 入口");
  const reply = page.locator(".message[data-outgoing=false]").filter({ hasText: "稍后交给" });
  const sentAt = await reply.getAttribute("aria-description");
  if (!sentAt?.startsWith("发送于 ")) throw Error("回复缺少发送时间");
  await reply.click({ button: "right" });
  const actions = page.getByRole("menu", { name: "消息操作" });
  await actions.getByText(sentAt, { exact: true }).waitFor();
  await page.keyboard.press("Escape");
  await actions.waitFor({ state: "hidden" });
  const open = button(answer, "查看 Bot 记忆管理员");
  await page.setViewportSize({ width: 1440, height: 900 });
  await open.scrollIntoViewIfNeeded();
  const restingBox = await open.boundingBox();
  if (!restingBox) throw Error("无法定位 Bot 触发器");
  const restingMargin = await open.evaluate(el => {
    const style = getComputedStyle(el);
    return {
      ml: parseFloat(style.marginLeft),
      mr: parseFloat(style.marginRight),
      pl: parseFloat(style.paddingLeft),
      pr: parseFloat(style.paddingRight),
    };
  });
  if (!(restingMargin.ml > 0 && restingMargin.mr > 0 && restingMargin.pl > 0 && restingMargin.pr > 0)) {
    throw Error("默认态缺少安全外边距或内边距: " + JSON.stringify(restingMargin));
  }
  const triggerX = restingBox.x + restingBox.width / 2;
  const triggerY = restingBox.y + restingBox.height / 2;
  await page.mouse.move(triggerX, triggerY);
  await page.waitForTimeout(120);
  await page.mouse.move(triggerX + 260, triggerY);
  await page.waitForTimeout(350);
  if (await page.getByRole("dialog", { name: "成员预览 记忆管理员" }).count()) {
    throw Error("鼠标快速滑过时不应立即触发 Hover Card");
  }
  await page.mouse.move(triggerX, triggerY);
  const hoverCard = page.getByRole("dialog", { name: "成员预览 记忆管理员" });
  await hoverCard.waitFor();
  await page.waitForTimeout(160);
  const hoveredBox = await open.boundingBox();
  if (!hoveredBox ||
    Math.abs(hoveredBox.x - restingBox.x) > 0.5 ||
    Math.abs(hoveredBox.y - restingBox.y) > 0.5 ||
    Math.abs(hoveredBox.width - restingBox.width) > 0.5 ||
    Math.abs(hoveredBox.height - restingBox.height) > 0.5) {
    throw Error("悬停态引发了正文位移");
  }
  const triggerStyle = await open.evaluate(el => {
    const style = getComputedStyle(el);
    const strong = el.querySelector("strong");
    const msgActions = el.closest(".message")?.querySelector(".message-actions");
    const actionsStyle = msgActions ? getComputedStyle(msgActions) : null;
    return {
      bg: style.backgroundColor,
      radius: parseFloat(style.borderTopLeftRadius),
      underline: strong ? getComputedStyle(strong).textDecorationLine : "",
      hoverOpen: el.getAttribute("data-hover-open"),
      tint: el.getAttribute("data-member-tint"),
      actionsOpacity: actionsStyle?.opacity ?? "",
      actionsPointer: actionsStyle?.pointerEvents ?? "",
    };
  });
  if (triggerStyle.underline.includes("underline")) throw Error("悬停 Bot 名称不应出现下划线");
  if (!triggerStyle.bg || triggerStyle.bg === "rgba(0, 0, 0, 0)" || triggerStyle.bg === "transparent") {
    throw Error("悬停 Bot 触发器缺少圆角背景高亮");
  }
  if (!(triggerStyle.radius > 0)) throw Error("悬停 Bot 触发器缺少圆角");
  if (triggerStyle.hoverOpen !== "true" || triggerStyle.tint !== "blue") throw Error("打开浮层时未同步主题色或打开状态");
  if (triggerStyle.actionsOpacity !== "0" || triggerStyle.actionsPointer !== "none") {
    throw Error("Hover Card 打开时未隐藏消息操作栏: " + JSON.stringify(triggerStyle));
  }
  const cardMeta = await hoverCard.evaluate(el => {
    const style = getComputedStyle(el);
    const avatar = el.querySelector("svg.avatar-art");
    return {
      text: el.textContent ?? "",
      bgImage: style.backgroundImage,
      tint: el.getAttribute("data-member-tint"),
      avatarWidth: avatar ? avatar.getBoundingClientRect().width : 0,
    };
  });
  if (!cardMeta.text.includes("管理记忆") || !cardMeta.text.includes("test") || !cardMeta.text.includes("私聊")) {
    throw Error("Bot Hover Card 内容或私聊按钮不完整: " + cardMeta.text);
  }
  if (!cardMeta.bgImage.includes("linear-gradient") || cardMeta.tint !== "blue" || cardMeta.avatarWidth < 40) {
    throw Error("Hover Card 顶部身份色渐变或放大头像未生效: " + JSON.stringify(cardMeta));
  }
  await page.screenshot({ path: "bot-hover-card.png", animations: "disabled" });
  const cardBox = await hoverCard.boundingBox();
  if (!cardBox) throw Error("无法定位 Hover Card");
  const targetX = Math.min(Math.max(triggerX, cardBox.x + 12), cardBox.x + cardBox.width - 12);
  const gapMidY = cardBox.y >= restingBox.y + restingBox.height
    ? (restingBox.y + restingBox.height + cardBox.y) / 2
    : (cardBox.y + cardBox.height + restingBox.y) / 2;
  await page.mouse.move(targetX, gapMidY, { steps: 6 });
  await page.waitForTimeout(260);
  if (!await hoverCard.isVisible()) throw Error("经过透明桥接区时 Hover Card 断触关闭");
  await page.mouse.move(cardBox.x + cardBox.width / 2, cardBox.y + cardBox.height / 2, { steps: 6 });
  await page.waitForTimeout(260);
  if (!await hoverCard.isVisible()) throw Error("移入 Hover Card 后意外关闭");
  if (await open.getAttribute("data-hover-open") !== "true") throw Error("移入 Hover Card 后触发器高亮丢失");
  await page.mouse.move(cardBox.x + cardBox.width + 60, cardBox.y + cardBox.height / 2);
  await page.waitForTimeout(100);
  if (!await hoverCard.isVisible()) throw Error("移出浮层后未保留离场缓冲");
  await page.mouse.move(cardBox.x + cardBox.width / 2, cardBox.y + cardBox.height / 2);
  await page.waitForTimeout(280);
  if (!await hoverCard.isVisible()) throw Error("缓冲期内移回浮层未取消关闭");
  await hoverCard.getByRole("button", { name: "与记忆管理员私聊", exact: true }).click();
  await hoverCard.waitFor({ state: "hidden" });
  await page.locator(".direct-heading").filter({ hasText: "记忆管理员" }).waitFor();
  await button(page.locator("#project-list"), "小云").click();
  await open.waitFor();
  const outgoingBot = button(user, "查看 Bot 记忆管理员");
  const outgoingBox = await outgoingBot.boundingBox();
  if (!outgoingBox) throw Error("无法定位发出气泡内的 Bot");
  await page.mouse.move(outgoingBox.x + outgoingBox.width / 2, outgoingBox.y + outgoingBox.height / 2);
  const outgoingCard = page.getByRole("dialog", { name: "成员预览 记忆管理员" });
  await outgoingCard.waitFor();
  const outgoingFallback = await outgoingBot.evaluate(el => ({
    fallback: el.getAttribute("data-outgoing-fallback"),
    bg: getComputedStyle(el).backgroundColor,
  }));
  if (outgoingFallback.fallback !== "true" || !outgoingFallback.bg.startsWith("rgba(255, 255, 255")) {
    throw Error("蓝色发出气泡内同色系 Bot 未回退为半透明白色高亮: " + JSON.stringify(outgoingFallback));
  }
  await page.screenshot({ path: "bot-hover-outgoing.png", animations: "disabled" });
  await page.mouse.move(10, 10);
  await outgoingCard.waitFor({ state: "hidden" });
  await open.press("Enter");
  const profile = page.getByRole("region", { name: "Bot 工作区" });
  const field = name => profile.getByRole("textbox", { name, exact: true }).inputValue();
  if (await field("名称") !== "记忆管理员" || await field("角色") !== "管理记忆") throw Error("打开了其他 Bot 的资料");
  await page.goBack();
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  await composer.fill("核对流式入口");
  await composer.press("Enter");
  const active = page.getByRole("region", { name: "当前运行", exact: true });
  await active.getByRole("status").filter({ hasText: "正在回复" }).waitFor();
  const target = button(active.locator(".chat-markdown"), "查看 Bot 小圆");
  const actor = button(active.locator(".direct-step"), "查看 Bot 小云");
  await target.locator("svg.avatar-art").waitFor();
  await actor.locator('svg.avatar-art[data-mood="responding"]').waitFor();
  if (await target.count() !== 1 || await actor.count() !== 1 || await target.textContent() !== "小圆") {
    throw Error("执行头像和流式姓名未分别定位到唯一的 Bot");
  }
  if (await active.locator("code button, a button").count() || await active.locator(".chat-markdown button").count() !== 1) {
    throw Error("流式消息误链接了代码或 URL");
  }
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await actor.scrollIntoViewIfNeeded();
    if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("流式消息横向溢出");
    await page.screenshot({ path: "stream-" + width + ".png", animations: "disabled" });
  }
  await actor.click();
  if (await field("名称") !== "小云") throw Error("执行头像打开了其他 Bot");
  await page.goBack();
  await target.click();
  if (await field("名称") !== "小圆") throw Error("流式引用打开了其他 Bot");
  return "bot-links-e2e passed";
}
