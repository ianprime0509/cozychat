# CozyChat

A cozy interface for chatting with LLMs. Focused on chat, roleplay, and creative writing.

## Project layout

- Root directory: backend server process, written in Go
- `internal/ui` directory: frontend browser UI, written in TypeScript using Lit

When working in the `internal/ui` subdirectory, always read `internal/ui/AGENTS.md` first for additional context.

## Development

Build the backend with the `dev` build tag to exclude the embedded UI and serve only
the API:

    go build -tags dev -o build/cozychat ./cmd/cozychat

Run the UI separately with hot reloading, serving it from the Vite dev server while it
proxies `/api` to the backend on port 5090:

    cd internal/ui && vp dev

A production build embeds the UI, so run `vp build` in `internal/ui` first.

## Terminology

- chat: a single chat session, modeled as a tree of messages and other content, containing all state associated with it
- fork: a branch split in the chat tree, produced by explicit creation, editing a message, or regenerating a message
- persona: a definition of the LLM's core behavior and personality, makes up the core of the system prompt

## Documentation

For technical documentation: prefer documenting APIs first and foremost, using standard godoc or TSDoc comments as appropriate for the language.
Markdown documentation files are reserved for user-facing documentation (e.g. README.md) or general agent context information (AGENTS.md).

Inline code comments (anything that isn't a recognized form of API documentation by the language in use) should be used very sparingly: always prefer API-level (e.g. package, type, function, etc.) documentation wherever possible.
If many inline code comments are needed, it may be a sign that a function needs to be split up.
This also includes top-level file comments, as those are not API documentation comments: for Go code, prefer splitting up large packages so that package-level godoc can document architecture specific to that package.
