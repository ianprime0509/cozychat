import MarkdownIt from "markdown-it";
import type { StateBlock, StateInline, Token } from "markdown-it";
import katex from "katex";

/**
 * Matches a display math block: `$$...$$`, on one line or across several.
 */
const mathBlock = (state: StateBlock, startLine: number, endLine: number, silent: boolean) => {
  const start = state.bMarks[startLine] + state.tShift[startLine];
  if (state.src.charCodeAt(start) !== 0x24 || state.src.charCodeAt(start + 1) !== 0x24)
    return false;
  if (silent) return true;

  let line = startLine;
  let pos = start + 2;
  const lines: string[] = [];
  for (;;) {
    const text = state.src.slice(pos, state.eMarks[line]);
    const close = text.lastIndexOf("$$");
    if (close >= 0) {
      lines.push(text.slice(0, close));
      break;
    }
    lines.push(text);
    line++;
    if (line >= endLine) return false;
    pos = state.bMarks[line] + state.tShift[line];
  }

  const token = state.push("math_block", "math", 0);
  token.meta = { math: lines.join("\n"), display: true };
  token.map = [startLine, line + 1];
  state.line = line + 1;
  return true;
};

/**
 * Matches inline math: `$...$`, and `$$...$$` when it appears mid-paragraph
 * where the block rule cannot run.
 */
const mathInline = (state: StateInline, silent: boolean) => {
  const start = state.pos;
  if (state.src.charCodeAt(start) !== 0x24) return false;
  const display = state.src.charCodeAt(start + 1) === 0x24;
  const open = display ? start + 2 : start + 1;
  const close = display ? state.src.indexOf("$$", open) : state.src.indexOf("$", open);
  if (close < 0) return false;
  const content = state.src.slice(open, close);
  if (!content.trim()) return false;
  if (!silent) {
    const token = state.push("math_inline", "math", 0);
    token.meta = { math: content, display };
  }
  state.pos = close + (display ? 2 : 1);
  return true;
};

function renderMath(tokens: Token[], idx: number): string {
  const { math, display } = tokens[idx].meta as { math: string; display?: boolean };
  const rendered = katex.renderToString(String(math), {
    displayMode: !!display,
    throwOnError: false,
  });
  // The wrapper absorbs the glyph overflow of .katex-display (scripts and
  // limits poke past its box) so overflow-x: auto never scrolls vertically.
  return display ? `<div class="math-display">${rendered}</div>` : rendered;
}

const md = new MarkdownIt({ html: false, linkify: true, breaks: true });
md.block.ruler.before("fence", "math_block", mathBlock);
md.inline.ruler.before("escape", "math_inline", mathInline);
md.renderer.rules.math_block = (tokens, idx) => renderMath(tokens, idx);
md.renderer.rules.math_inline = (tokens, idx) => renderMath(tokens, idx);

/**
 * Renders message content as Markdown for display in the UI: raw HTML is kept
 * escaped, bare URLs are linkified for user convenience, and `$...$` /
 * `$$...$$` are rendered as math via KaTeX.
 */
export function renderMarkdown(content: string): string {
  return md.render(content);
}
