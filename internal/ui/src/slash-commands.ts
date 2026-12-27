/** A slash command the prompt box understands. */
export interface SlashCommand {
  /** The word after the `/`, which is what completions match on. */
  name: string;
  /** The line shown for the command in the completion menu, doubling as its usage hint. */
  usage: string;
  /** Brief description, as listed by the help modal. */
  description: string;
}

/** The available slash commands, in the order they are listed. */
export const slashCommands: SlashCommand[] = [
  { name: "help", usage: "/help", description: "Show the available slash commands." },
  {
    name: "title",
    usage: "/title [title]",
    description: "Set the title of this conversation, or generate one from it.",
  },
  {
    name: "delete",
    usage: "/delete",
    description: "Delete this conversation, along with all its messages.",
  },
  {
    name: "illustrate",
    usage: "/illustrate [guidance]",
    description: "Generate an illustration of this conversation.",
  },
];

/** A prompt parsed as a slash command invocation. */
export interface SlashInvocation {
  /** The command named by the word, or null when no command has that name. */
  command: SlashCommand | null;
  /** The word after the `/`, as typed. */
  word: string;
  /** Everything after the word. */
  args: string;
}

/**
 * Parse a prompt as a slash command, or return null when it isn't one: either it
 * has no leading `/` or it has no command word yet.
 */
export function parseSlashCommand(prompt: string): SlashInvocation | null {
  const text = prompt.trimStart();
  if (!text.startsWith("/") || text.length === 1) return null;

  const body = text.slice(1);
  const cut = body.search(/\s/);
  const word = cut < 0 ? body : body.slice(0, cut);
  const args = cut < 0 ? "" : body.slice(cut).trim();
  return { command: commandByName(word), word, args };
}

/**
 * The commands to offer as completions for a prompt: those whose name starts with
 * the word being typed, an empty word listing them all. Only a prompt that is
 * still typing its word has anything to complete, so arguments close the menu.
 */
export function completionsFor(prompt: string): SlashCommand[] {
  const text = prompt.trimStart();
  if (!text.startsWith("/") || /\s/.test(text)) return [];
  return slashCommands.filter((command) => command.name.startsWith(text.slice(1).toLowerCase()));
}

function commandByName(word: string): SlashCommand | null {
  return slashCommands.find((command) => command.name === word.toLowerCase()) ?? null;
}
