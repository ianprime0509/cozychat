import { describe, expect, it } from "vite-plus/test";

import { completionsFor, parseSlashCommand, slashCommands } from "./slash-commands.ts";

const commandNames = (prompt: string) => completionsFor(prompt).map((command) => command.name);

describe("parseSlashCommand", () => {
  it("splits a command word from its arguments", () => {
    expect(parseSlashCommand("/title A Room of One's Own")).toMatchObject({
      command: slashCommands[1],
      word: "title",
      args: "A Room of One's Own",
    });
  });

  it("keeps arguments whole, including their spaces", () => {
    expect(parseSlashCommand("/title   the long   title  ")).toMatchObject({
      command: slashCommands[1],
      args: "the long   title",
    });
  });

  it("matches command words case insensitively", () => {
    expect(parseSlashCommand("/HELP")?.command).toBe(slashCommands[0]);
  });

  it("reports unknown commands as such", () => {
    expect(parseSlashCommand("/nope args")).toMatchObject({ command: null, word: "nope" });
  });

  it("is not a command without a command word", () => {
    expect(parseSlashCommand("/")).toBeNull();
    expect(parseSlashCommand("hello /title this")).toBeNull();
  });
});

describe("completionsFor", () => {
  it("lists every command once a slash is typed", () => {
    expect(commandNames("/")).toEqual(slashCommands.map((command) => command.name));
  });

  it("narrows to commands matching the word typed so far", () => {
    expect(commandNames("/t")).toEqual(["title"]);
    expect(commandNames("/ti")).toEqual(["title"]);
    expect(commandNames("/zzz")).toEqual([]);
  });

  it("closes once arguments begin", () => {
    expect(commandNames("/title the ")).toEqual([]);
  });

  it("is empty for a prompt that is not a command", () => {
    expect(commandNames("hello")).toEqual([]);
  });
});
