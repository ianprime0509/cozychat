import { describe, expect, it } from "vite-plus/test";

import type { Chat, ChatNode } from "./api.ts";
import { displayPath, displaySiblings, visiblePath } from "./tree.ts";

function node(id: string, type: ChatNode["type"], parent?: string, ephemeral?: boolean): ChatNode {
  return {
    id,
    type,
    content: id,
    ...(parent ? { parent } : {}),
    ...(ephemeral ? { ephemeral } : {}),
  };
}

function chat(selectedChildren: Record<string, string>, ...nodes: ChatNode[]): Chat {
  return {
    id: "c",
    metadata: { title: "", selectedChildren, updated: "" },
    nodes,
    annotations: [],
  };
}

const ids = (chat: Chat) => visiblePath(chat).map((n) => n.id);
const displayIds = (chat: Chat) => displayPath(chat).map((n) => n.id);

// root has children a1 and a2; a1 has children b1 and b2; b2 has child c1.
const nodes = [
  node("root", "persona"),
  node("a1", "user", "root"),
  node("a2", "user", "root"),
  node("b1", "assistant", "a1"),
  node("b2", "assistant", "a1"),
  node("c1", "user", "b2"),
];

// root → u → a, where a has the system message s (which has the response t) and
// the user message u2 as children.
const titled = [
  node("root", "persona"),
  node("u", "user", "root"),
  node("a", "assistant", "u"),
  node("s", "system", "a"),
  node("t", "assistant", "s"),
  node("u2", "user", "a"),
];

// root → u → a, where a carries the ephemeral system message s (which has the
// response t) and the user message u2.
const withEphemeral = [
  node("root", "persona"),
  node("u", "user", "root"),
  node("a", "assistant", "u"),
  node("s", "system", "a", true),
  node("t", "assistant", "s", true),
  node("u2", "user", "a"),
];

describe("visiblePath", () => {
  it("follows recorded selections", () => {
    const c = chat({ root: "a1", a1: "b2" }, ...nodes);

    expect(ids(c)).toEqual(["root", "a1", "b2", "c1"]);
  });

  it("defaults to the first child where nothing is recorded", () => {
    expect(ids(chat({}, ...nodes))).toEqual(["root", "a1", "b1"]);
  });

  it("honours selections kept for nodes off the path", () => {
    const c = chat({ a1: "b2" }, ...nodes);

    expect(ids(c)).toEqual(["root", "a1", "b2", "c1"]);
  });
});

describe("displayPath", () => {
  it("is the visible path where no system message is on it", () => {
    expect(displayIds(chat({ root: "a1", a1: "b2" }, ...nodes))).toEqual([
      "root",
      "a1",
      "b2",
      "c1",
    ]);
  });

  it("ends before a system message and whatever was sent after it", () => {
    expect(displayIds(chat({ a: "s" }, ...titled))).toEqual(["root", "u", "a"]);
  });

  it("follows a path that the system message is off", () => {
    expect(displayIds(chat({ a: "u2" }, ...titled))).toEqual(["root", "u", "a", "u2"]);
  });
});

describe("displaySiblings", () => {
  it("excludes siblings that are system messages", () => {
    const c = chat({ a: "u2" }, ...titled);
    const u2 = c.nodes.find((n) => n.id === "u2")!;

    expect(displaySiblings(c, u2).map((n) => n.id)).toEqual(["u2"]);
  });

  it("excludes ephemeral siblings", () => {
    const c = chat({}, ...withEphemeral);
    const u2 = c.nodes.find((n) => n.id === "u2")!;

    expect(displaySiblings(c, u2).map((n) => n.id)).toEqual(["u2"]);
  });
});

describe("ephemeral nodes", () => {
  it("are not followed onto the visible path", () => {
    expect(ids(chat({}, ...withEphemeral))).toEqual(["root", "u", "a", "u2"]);
  });

  it("are not shown", () => {
    expect(displayIds(chat({}, ...withEphemeral))).toEqual(["root", "u", "a", "u2"]);
  });
});
