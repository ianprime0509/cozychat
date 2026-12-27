import { describe, expect, it } from "vite-plus/test";

import { renderMarkdown } from "./markdown.ts";

describe("renderMarkdown", () => {
  it("renders inline math", () => {
    expect(renderMarkdown("$x^2$")).toContain("katex");
    expect(renderMarkdown("$x^2$")).toContain("x");
  });

  it("renders display math on a single line", () => {
    expect(renderMarkdown("$$\\int_0^1 x\\,dx$$")).toContain("katex-display");
  });

  it("renders display math across lines", () => {
    expect(renderMarkdown("$$\na + b\n$$")).toContain("katex-display");
  });

  it("renders display math mid-paragraph", () => {
    expect(renderMarkdown("Claim:\n$$a+b$$")).toContain("katex-display");
    expect(renderMarkdown("Claim:\n$$a+b$$")).not.toContain("$");
  });

  it("leaves math delimiters inside code alone", () => {
    const out = renderMarkdown("```\n$x^2$\n```\n`$y$`");
    expect(out).not.toContain("katex");
  });

  it("does not treat escaped dollars as math", () => {
    expect(renderMarkdown("\\$x\\$")).not.toContain("katex");
  });

  it("still renders regular markdown", () => {
    expect(renderMarkdown("**bold**")).toContain("<strong>bold</strong>");
  });
});
