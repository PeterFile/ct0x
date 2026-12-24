async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1280, height: 800 });
  await button(page, "测试").click();
  await button(page, "群").click();
  await button(page, "收件箱").click();
  const inbox = page.getByRole("dialog", { name: "收件箱" });
  await inbox.getByRole("tab", { name: "待我处理", exact: true }).click();
  const card = inbox.getByRole("region", { name: "CLI 请求确认本次操作" });
  await card.getByText("执行 cp source.txt result.txt", { exact: true }).waitFor();
  await button(card, "拒绝本次").waitFor();
  if (await card.getByRole("textbox").count()) throw Error("CLI 操作允许直接输入业务答复");
  const [deny, allow] = await Promise.all(["拒绝本次", "仅允许本次"].map(label => button(card, label).boundingBox()));
  if (!deny || !allow || deny.width !== allow.width || deny.height !== allow.height) throw Error("单次确认的两个操作范围不一致");
  if (await button(card, "仅允许本次").evaluate(node => document.activeElement === node)) throw Error("打开收件箱时默认聚焦了授权");
  await page.screenshot({ path: "native-confirm.png" });
  const [answer] = await Promise.all([
    page.waitForResponse("**/me/decisions/*/answer"),
    button(card, "仅允许本次").click(),
  ]);
  const saved = await answer.json();
  const original = answer.request().postDataJSON();
  if (original.permission !== "allow_once" || original.version !== saved.version || original.text) throw Error("未按当前版本明确授权");
  if (!saved.answer_id || saved.answer_progress !== "saved" || saved.question.facts) throw Error("未正确保存原生确认");
  await inbox.getByRole("tab", { name: "已答回执", exact: true }).click();
  await inbox.getByText("答复已保存 · 仅允许本次", { exact: true }).waitFor();
  return "native-confirm-e2e passed";
}
