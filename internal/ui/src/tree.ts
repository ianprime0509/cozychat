/**
 * Tree helpers for chat content trees, mirroring how the server resolves the
 * visible path.
 *
 * @module
 */

import type { Chat, ChatNode } from "./api.ts";

export function rootOf(chat: Chat): ChatNode {
  const root = chat.nodes.find((n) => n.parent === undefined);
  if (!root) throw new Error("chat has no root node");
  return root;
}

/**
 * Returns the tree children of `node`. Ephemeral nodes belong to the chat
 * without being part of its tree, and so never appear.
 */
export function childrenOf(chat: Chat, id: string): ChatNode[] {
  return chat.nodes.filter((n) => n.parent === id && !n.ephemeral);
}

/**
 * Returns the nodes along the visible path, starting at the persona root,
 * matching how the server resolves it.
 */
export function visiblePath(chat: Chat): ChatNode[] {
  const path: ChatNode[] = [];
  for (let node: ChatNode | undefined = rootOf(chat); node; node = visibleChild(chat, node)) {
    path.push(node);
  }
  return path;
}

/**
 * Returns the child of `node` on the visible path, or undefined if it has none.
 * A node with exactly one child is followed automatically; otherwise the
 * recorded selection decides, defaulting to the first child.
 */
function visibleChild(chat: Chat, node: ChatNode): ChatNode | undefined {
  const kids = childrenOf(chat, node.id);
  if (kids.length === 0) return undefined;
  if (kids.length > 1) {
    const selected = kids.find((n) => n.id === chat.metadata.selectedChildren[node.id]);
    if (selected) return selected;
  }
  return kids[0];
}

/**
 * Returns the visible path as the user sees it: system messages are sent to the
 * LLM without being shown, so neither they nor anything after them is displayed.
 */
export function displayPath(chat: Chat): ChatNode[] {
  const path = visiblePath(chat);
  const first = path.findIndex((n) => n.type === "system");
  return first < 0 ? path : path.slice(0, first);
}

/**
 * Returns the siblings of `node` as the user sees them, which excludes the
 * siblings that are system messages.
 */
export function displaySiblings(chat: Chat, node: ChatNode): ChatNode[] {
  if (!node.parent) return [];
  return childrenOf(chat, node.parent).filter((n) => n.type !== "system");
}
