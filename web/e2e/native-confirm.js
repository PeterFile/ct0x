async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1280, height: 800 });
  await button(page, "测试").click();
  await button(page, "群").click();
  await button(page, "收件箱").click();
  const inbox = page.getByRole("dialog", { name: "收件箱" });
  await button(inbox, "待我处理").click();
  const card = inbox.getByRole("region", { name: "CLI 请求确认本次操作" });
  await card.getByText("执行 cp source.txt result.txt", { exact: true }).waitFor();
  await button(card, "拒绝本次").waitFor();
  if (await card.getByRole("textbox").count()) throw Error("CLI 操作允许直接输入业务答复");
  await page.screenshot({ path: "native-confirm.png" });
  const [answer] = await Promise.all([
    page.waitForResponse("**/me/decisions/*/answer"),
    button(card, "仅允许本次").click(),
  ]);
  const saved = await answer.json();
  if (!saved.answer_id || saved.answer_progress !== "saved" || saved.question.facts) throw Error("未正确保存原生确认");
  await button(inbox, "已答回执").click();
  await inbox.getByText("答复已保存 · 仅允许本次", { exact: true }).waitFor();
  return "native-confirm-e2e passed";
}
