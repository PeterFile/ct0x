type StyleRule = Pick<CSSStyleRule, "selectorText" | "style">;

export function styleRules(css: string) {
  const sheet = new CSSStyleSheet();
  sheet.replaceSync(css);
  const rules: StyleRule[] = [];
  function visit(list: CSSRuleList, parent = "") {
    for (const rule of list) {
      let selectorText = parent;
      if (rule instanceof CSSStyleRule) {
        selectorText = parent ? parent + " " + rule.selectorText : rule.selectorText;
        rules.push({ selectorText, style: rule.style });
      }
      if (rule instanceof CSSGroupingRule) visit(rule.cssRules, selectorText);
    }
  }
  visit(sheet.cssRules);
  return rules;
}
