import { LitElement, css, html, nothing } from "lit";
import { customElement, property, state } from "lit/decorators.js";

import { api, downloadChat } from "./api.ts";
import type { Annotation, Chat, ChatModel, ChatNode, ModelInfo } from "./api.ts";
import { displayPath } from "./tree.ts";
import { base, scrollbar } from "./styles.ts";
import { completionsFor, parseSlashCommand } from "./slash-commands.ts";
import type { SlashCommand } from "./slash-commands.ts";
import { readImageFiles } from "./image-preview.ts";
import { softKeyboardOpen } from "./soft-keyboard.ts";
import "./button.ts";
import "./chat-message.ts";
import "./chat-settings-modal.ts";
import "./modal.ts";
import "./popover.ts";
import "./slash-help-modal.ts";
import "@gyeonghokim/lucide-lit/icons/image-plus";
import "@gyeonghokim/lucide-lit/icons/send";
import "@gyeonghokim/lucide-lit/icons/settings";
import "@gyeonghokim/lucide-lit/icons/square";

type PromptAction = "send" | "resend" | "stop";

const promptActionLabels: Record<PromptAction, string> = {
  send: "Send",
  resend: "Resend",
  stop: "Stop",
};

/**
 * The main conversation view: the displayed messages — the visible path, less the
 * system messages the user is not shown — with their action bars, live streaming
 * for pending responses, and the prompt box, which also runs the slash commands of
 * slash-commands.ts.
 */
@customElement("cozychat-chat-view")
export class CozyChatChatView extends LitElement {
  static styles = [
    base,
    scrollbar,
    css`
      :host {
        display: flex;
        flex-direction: column;
        min-height: 0;
        flex: 1;
      }

      .messages {
        flex: 1;
        overflow-y: auto;
        display: grid;
        /* Constrain the column so wide content (e.g. code blocks) scrolls
           within the message instead of widening the grid track. */
        grid-template-columns: minmax(0, 1fr);
        align-content: start;
        gap: 1rem;
        padding: 1rem clamp(0.75rem, 4vw, 3rem);
        max-width: 52rem;
        margin-inline: auto;
        width: 100%;
      }

      .visually-hidden {
        position: absolute;
        width: 1px;
        height: 1px;
        margin: -1px;
        padding: 0;
        overflow: hidden;
        clip-path: inset(50%);
        white-space: nowrap;
      }

      textarea {
        color: var(--text);
        background: var(--bg);
        border: 1px solid var(--border);
        border-radius: 8px;
        padding: 0.4em 0.6em;
      }

      .illustrate-form {
        display: grid;
        gap: 0.5rem;
      }

      .illustrate-form label {
        font-weight: 600;
      }

      .illustrate-form textarea {
        inline-size: 100%;
        resize: vertical;
      }

      .prompt-box {
        display: flex;
        flex-direction: column;
        gap: 0.5rem;
        padding: 0.75rem clamp(0.75rem, 4vw, 3rem);
        border-block-start: 1px solid var(--border);
        background: var(--panel);
        max-width: 52rem;
        margin-inline: auto;
        width: 100%;
      }

      .prompt-main {
        display: flex;
        gap: 0.5rem;
      }

      .pending-images {
        display: flex;
        flex-wrap: wrap;
        gap: 0.75rem;
        list-style: none;
        margin: 0;
        padding: 0.25rem;
      }

      .viewed-image {
        display: block;
        max-inline-size: 100%;
        max-block-size: calc(100vh - 9rem);
        max-block-size: calc(100dvh - 9rem);
        object-fit: contain;
        margin-inline: auto;
      }

      .prompt-field {
        position: relative;
        flex: 1;
        /* Let the field shrink below the textarea's intrinsic width so the
           buttons beside it stay on screen on narrow viewports. */
        min-inline-size: 0;
        display: flex;
      }

      .prompt-popovers {
        position: absolute;
        inset-block-end: calc(100% + 0.35rem);
        inset-inline-start: 0;
        z-index: 5;
        display: grid;
        gap: 0.3rem;
        justify-items: start;
        max-inline-size: 100%;
      }

      .prompt-box textarea {
        flex: 1;
        resize: vertical;
      }

      .prompt-box textarea:disabled {
        background: var(--bg);
        color: var(--muted);
      }

      .loading {
        padding: 1rem;
        color: var(--muted);
      }
    `,
  ];

  @property({ type: String, attribute: "chat-id" })
  chatId = "";

  @state()
  chat: Chat | null = null;

  @state()
  prompt = "";

  /** Data URLs of images attached to the next message, pending sending. */
  @state()
  pendingImages: string[] = [];

  /** The URL of the image shown in the viewer modal, null when closed. */
  @state()
  viewingImage: string | null = null;

  /** The models available from the configured API, for the model selector. */
  @state()
  models: ModelInfo[] = [];

  /** The model selected for the chat's generations, empty until one is selected. */
  @state()
  selectedModel = "";

  /** Whether the chat preserves reasoning across turns. */
  @state()
  preserveReasoning = false;

  /** The error from saving the preserve-reasoning setting. */
  @state()
  preserveReasoningError = "";

  /** The error from loading the models or saving the model selection. */
  @state()
  modelError = "";

  /** The image model selected for the chat's image generations, empty until one is selected. */
  @state()
  selectedImageModel = "";

  /** The error from saving the image model selection. */
  @state()
  imageModelError = "";

  /** The message in the error popover above the prompt box; only one at a time. */
  @state()
  promptError = "";

  @state()
  private promptFocused = false;

  /** Index into the completion menu of the highlighted entry, or -1 for none. */
  @state()
  activeCompletion = -1;

  @state()
  helpOpen = false;

  @state()
  chatSettingsOpen = false;

  @state()
  deleteTarget: ChatNode | null = null;

  @state()
  deleteAnnotationTarget: Annotation | null = null;

  @state()
  deleteChatOpen = false;

  /** The ID of the assistant message being illustrated, when the illustration modal is open. */
  @state()
  illustrateTarget: string | null = null;

  /** The custom instructions typed in the illustration modal, pending confirmation. */
  @state()
  illustrateGuidance = "";

  private sources = new Map<string, EventSource>();

  /**
   * Whether the messages view is following the bottom, i.e. was at (or near)
   * the bottom when content last changed. While true, streaming content keeps
   * the view scrolled down; scrolling away stops the following.
   */
  private stickBottom = true;

  private static readonly stickThreshold = 48;

  /**
   * Whether the prompt should regain focus once the response it triggered has
   * finished streaming: the textarea is disabled while streaming, which drops
   * focus.
   */
  private refocusPrompt = false;

  private _onMessagesScroll(e: Event): void {
    const el = e.target as HTMLElement;
    this.stickBottom =
      el.scrollHeight - el.scrollTop - el.clientHeight <= CozyChatChatView.stickThreshold;
  }

  /** Reloads when the chat changes, and follows new content while sticking to the bottom. */
  override updated(changed: Map<string, unknown>): void {
    if (changed.has("chatId")) {
      this.stickBottom = true;
      void this._load();
    }
    if (this.refocusPrompt && this._action === "send" && !this.promptFocused) {
      this.refocusPrompt = false;
      this.renderRoot.querySelector<HTMLTextAreaElement>("#prompt-input")?.focus();
    }
    if (changed.has("chat") && this.stickBottom) {
      // The message components render their content after this update, so wait
      // for the next frame before measuring the full content height.
      requestAnimationFrame(() => {
        const messages = this.renderRoot.querySelector<HTMLElement>(".messages");
        if (messages && this.stickBottom) messages.scrollTop = messages.scrollHeight;
      });
    }
  }

  override connectedCallback(): void {
    super.connectedCallback();
    void this._loadModels();
  }

  private async _loadModels(): Promise<void> {
    try {
      this.models = (await api.listModels()).models ?? [];
      this.modelError = "";
    } catch {
      this.modelError = "Could not load the available models.";
    }
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    for (const source of this.sources.values()) source.close();
    this.sources.clear();
  }

  private _emit(name: string): void {
    this.dispatchEvent(new CustomEvent(name));
  }

  /**
   * Reloads the chat. Every action that changes state ends with a reload, so
   * this is also where the error popover is dismissed and where a generation
   * error reported by the API is shown.
   */
  async _load(): Promise<void> {
    this.promptError = "";
    const chat = await api.getChatOr404(this.chatId);
    if (!chat) {
      this._emit("not-found");
      return;
    }
    this.chat = chat;
    this.selectedModel = chat.metadata.model?.id ?? "";
    this.preserveReasoning = chat.metadata.model?.preserveReasoning ?? false;
    this.selectedImageModel = chat.metadata.imageModel ?? "";
    if (chat.error) this.promptError = chat.error;
    for (const node of chat.nodes) {
      if (node.pending && !this.sources.has(node.id)) this._subscribe(node.id);
    }
  }

  private _subscribe(messageId: string): void {
    if (this.sources.has(messageId) || !this.chat?.nodes.some((n) => n.id === messageId)) return;
    const source = new EventSource(`/api/chats/${this.chatId}/messages/${messageId}`);
    this.sources.set(messageId, source);

    source.onmessage = (event) => {
      if (!this.chat) return;
      const updated = JSON.parse(event.data) as ChatNode;
      this.chat = {
        ...this.chat,
        nodes: this.chat.nodes.map((n) => (n.id === updated.id ? updated : n)),
      };
    };
    source.addEventListener("done", async (event) => {
      source.close();
      this.sources.delete(messageId);
      const { error } = JSON.parse((event as MessageEvent).data) as { error?: string };
      // Reload whether or not it failed: a generation that failed before producing
      // anything dropped its message, and one that completed can have added
      // messages the user is not shown, such as the exchange that titled the chat.
      await this._load();
      if (error) this.promptError = error;
      this._emit("chats-changed");
    });
    // A node dropped once its generation ended, before the stream could report
    // it, leaves the request failing: the generation is over either way, so
    // reload and pick up whatever it produced.
    source.onerror = () => {
      source.close();
      this.sources.delete(messageId);
      void this._load();
    };
  }

  private get _last(): ChatNode | undefined {
    const chat = this.chat;
    return chat ? displayPath(chat).at(-1) : undefined;
  }

  /**
   * Reports whether a model is selected, setting the error popover when none is:
   * every action that generates a response needs one first.
   */
  private _requireModel(): boolean {
    if (this.selectedModel) return true;
    this.promptError = "Select a model before sending a message.";
    return false;
  }

  /** Records the model selected in the selector as the chat's model. */
  private async _setModel(model: string): Promise<void> {
    this.selectedModel = model;
    // Pending images belong to a message for an image model; a model that
    // takes none would silently drop them.
    if (!this._modelSupportsImages) this.pendingImages = [];
    if (!this.chat) return;
    try {
      this.chat = await api.setChatModel(this.chatId, {
        id: model,
        preserveReasoning: this.preserveReasoning,
      });
      this.modelError = "";
    } catch {
      this.modelError = "Could not save the model selection.";
    }
  }

  /** Records whether the chat preserves reasoning across turns. */
  private async _setPreserveReasoning(preserveReasoning: boolean): Promise<void> {
    this.preserveReasoning = preserveReasoning;
    if (!this.chat) return;
    try {
      this.chat = await api.setChatPreserveReasoning(this.chatId, preserveReasoning);
      this.preserveReasoningError = "";
    } catch {
      this.preserveReasoningError = "Could not save the preserve-reasoning setting.";
    }
  }

  private _model(): ChatModel | null {
    if (!this.selectedModel) return null;
    return { id: this.selectedModel, preserveReasoning: this.preserveReasoning };
  }

  /** Records the image model selected in the selector as the chat's image model. */
  private async _setImageModel(model: string): Promise<void> {
    this.selectedImageModel = model;
    if (!this.chat) return;
    try {
      this.chat = await api.setChatImageModel(this.chatId, model);
      this.imageModelError = "";
    } catch {
      this.imageModelError = "Could not save the image model selection.";
    }
  }

  /** Whether the selected model accepts image input. */
  private get _modelSupportsImages(): boolean {
    return this.models.find((model) => model.id === this.selectedModel)?.supportsImages ?? false;
  }

  private async _attachImages(e: Event): Promise<void> {
    const input = e.target as HTMLInputElement;
    if (!input.files?.length) return;
    this.pendingImages = [...this.pendingImages, ...(await readImageFiles(input.files))];
    input.value = "";
  }

  private _removePendingImage(index: number): void {
    this.pendingImages = this.pendingImages.filter((_, i) => i !== index);
  }

  /**
   * The action the prompt box currently offers: a new user message needs a
   * completed message to respond to, and a streaming response needs stopping
   * first.
   */
  private get _action(): PromptAction {
    const last = this._last;
    if (last?.pending) return "stop";
    if (last?.type === "user") return "resend";
    return "send";
  }

  private async _submit(): Promise<void> {
    const invocation = this.chat ? parseSlashCommand(this.prompt) : null;
    if (invocation) {
      this.activeCompletion = -1;
      if (!invocation.command) {
        this.promptError = `Unknown command "/${invocation.word}".`;
        return;
      }
      await this._runCommand(invocation.command, invocation.args);
      return;
    }

    switch (this._action) {
      case "stop":
        await this._stop();
        return;
      case "resend":
        await this._resend();
        return;
      default:
        await this._send();
    }
  }

  private async _runCommand(command: SlashCommand, args: string): Promise<void> {
    switch (command.name) {
      case "help":
        this.prompt = "";
        this.promptError = "";
        this.helpOpen = true;
        return;
      case "title":
        this.prompt = "";
        if (!args) {
          await this._generateTitle();
          return;
        }
        await this._setTitle(args);
        return;
      case "delete":
        this.prompt = "";
        this.promptError = "";
        this.deleteChatOpen = true;
        return;
      case "illustrate":
        this.prompt = "";
        await this._illustrate(args);
        return;
    }
  }

  /** The completion menu belongs to the focused prompt, and goes away with its focus. */
  private get _completions(): SlashCommand[] {
    return this.promptFocused ? completionsFor(this.prompt) : [];
  }

  private _setPrompt(value: string): void {
    this.prompt = value;
    this._highlightFirstCompletion();
  }

  private _setPromptFocused(focused: boolean): void {
    this.promptFocused = focused;
    this._highlightFirstCompletion();
  }

  /** With the menu open, its first entry is highlighted, so Tab and Enter can accept it right away. */
  private _highlightFirstCompletion(): void {
    this.activeCompletion = this._completions.length ? 0 : -1;
  }

  /** Move the highlight to the next or previous completion, wrapping around. */
  private _moveActiveCompletion(delta: 1 | -1): void {
    const count = this._completions.length;
    if (!count) return;
    if (this.activeCompletion < 0) {
      this.activeCompletion = delta > 0 ? 0 : count - 1;
      return;
    }
    this.activeCompletion = (this.activeCompletion + delta + count) % count;
  }

  /** Clicking a completion must not move focus out of the prompt, which would close the menu first. */
  private _keepPromptFocused(e: Event): void {
    e.preventDefault();
  }

  /** Fill in the whole of a completion, leaving a space for any arguments. */
  private _completeCommand(command: SlashCommand): void {
    this.prompt = `/${command.name} `;
    this.activeCompletion = -1;
  }

  private _onPromptKeydown(e: KeyboardEvent): void {
    const highlighted = this._completions[this.activeCompletion];

    switch (e.key) {
      case "ArrowDown":
        if (this._completions.length) {
          e.preventDefault();
          this._moveActiveCompletion(1);
        }
        return;
      case "ArrowUp":
        if (this._completions.length) {
          e.preventDefault();
          this._moveActiveCompletion(-1);
        }
        return;
      case "Escape":
        if (this.promptError) {
          e.preventDefault();
          this.promptError = "";
        }
        return;
      case "Tab":
        if (highlighted) {
          e.preventDefault();
          this._completeCommand(highlighted);
        }
        return;
      case "Enter":
        if (e.shiftKey) return;
        // With the soft keyboard up, Enter types a newline; the send button submits.
        if (softKeyboardOpen()) return;
        e.preventDefault();
        if (highlighted) this._completeCommand(highlighted);
        else void this._submit();
        return;
    }
  }

  /** Resending the last user message needs no new message: the response is generated under it. */
  private async _resend(): Promise<void> {
    const last = this._last;
    if (!last) return;
    await this._regenerate(last.id);
  }

  /** Finalizes the streaming response, keeping the content streamed so far. */
  private async _stop(): Promise<void> {
    const chat = this.chat;
    const last = this._last;
    if (!chat || !last) return;

    await api.stopMessage(chat.id, last.id);
    await this._load();
    this._emit("chats-changed");
  }

  /** Whether the chat can be titled by the LLM: one has to be asked for on top of a completed reply. */
  private get _canGenerateTitle(): boolean {
    const chat = this.chat;
    if (!chat) return false;
    const last = displayPath(chat).at(-1);
    return last?.type === "assistant" && !last.pending;
  }

  /** Whether the chat can be illustrated: an illustration is asked for on top of the last displayed message. */
  private get _canIllustrate(): boolean {
    const chat = this.chat;
    if (!chat) return false;
    const last = displayPath(chat).at(-1);
    return last?.type === "assistant" && !last.pending;
  }

  private async _illustrate(guidance: string): Promise<void> {
    const chat = this.chat;
    if (!chat) return;
    if (!this._canIllustrate) {
      this.promptError = "The chat must end with an assistant message to generate an illustration.";
      return;
    }

    const node = await api.illustrate(chat.id, guidance);
    await this._load();
    this._subscribe(node.id);
    this._emit("chats-changed");
  }

  private async _illustrateNode(nodeId: string, guidance: string): Promise<void> {
    const chat = this.chat;
    if (!chat) return;

    const node = await api.illustrateNode(chat.id, nodeId, guidance);
    await this._load();
    this._subscribe(node.id);
    this._emit("chats-changed");
  }

  private async _confirmIllustrate(): Promise<void> {
    const nodeId = this.illustrateTarget;
    const guidance = this.illustrateGuidance.trim();
    this.illustrateTarget = null;
    this.illustrateGuidance = "";
    if (!nodeId) return;
    await this._illustrateNode(nodeId, guidance);
  }

  private async _setTitle(title: string): Promise<void> {
    await api.setChatTitle(this.chatId, title);
    await this._load();
    this._emit("chats-changed");
  }

  private async _generateTitle(): Promise<void> {
    const chat = this.chat;
    if (!chat) return;
    if (!this._canGenerateTitle) {
      this.promptError = "The chat must end with an assistant message to generate a title.";
      return;
    }

    const node = await api.generateChatTitle(chat.id);
    await this._load();
    this._subscribe(node.id);
    this._emit("chats-changed");
  }

  private async _send(): Promise<void> {
    const content = this.prompt.trim();
    const images = this.pendingImages;
    // A message with no text is still worth sending if it carries images.
    if ((!content && !images.length) || !this.chat || !this._requireModel()) return;
    const path = displayPath(this.chat);
    this.prompt = "";
    this.pendingImages = [];
    // A sent message always brings the view back to the bottom, even if the
    // user had scrolled up.
    this.stickBottom = true;

    const model = this._model();
    if (!model) return;
    const { responseId } = await api.respond(
      this.chatId,
      path[path.length - 1].id,
      content,
      images,
      model,
    );
    await this._load();
    this._subscribe(responseId);
    this.refocusPrompt = true;
    this._emit("chats-changed");
  }

  private async _editMessage(
    e: CustomEvent<{ id: string; content: string; images: string[] }>,
  ): Promise<void> {
    const node = this.chat?.nodes.find((n) => n.id === e.detail.id);
    if (!node?.parent || !this._requireModel()) return;

    const model = this._model();
    if (!model) return;
    let streamedId: string;
    if (node.type === "assistant") {
      streamedId = (
        await api.appendNode(this.chatId, node.parent, node.type, e.detail.content, model)
      ).id;
    } else {
      streamedId = (
        await api.respond(this.chatId, node.parent, e.detail.content, e.detail.images, model)
      ).responseId;
    }

    await this._load();
    this._subscribe(streamedId);
    this._emit("chats-changed");
  }

  private async _regenerate(nodeId: string): Promise<void> {
    if (!this._requireModel()) return;
    const model = this._model();
    if (!model) return;
    const node = await api.regenerate(this.chatId, nodeId, model);
    await this._load();
    this._subscribe(node.id);
    this._emit("chats-changed");
  }

  private async _selectSibling(e: CustomEvent<string>): Promise<void> {
    const node = this.chat?.nodes.find((n) => n.id === e.detail);
    if (!node?.parent) return;
    await api.selectChild(this.chatId, node.parent, node.id);
    await this._load();
    this._emit("chats-changed");
  }

  private async _confirmDeleteAnnotation(): Promise<void> {
    const target = this.deleteAnnotationTarget;
    this.deleteAnnotationTarget = null;
    if (!target) return;
    await api.deleteAnnotation(this.chatId, target.id);
    await this._load();
    this._emit("chats-changed");
  }

  private async _confirmDelete(): Promise<void> {
    const target = this.deleteTarget;
    this.deleteTarget = null;
    if (!target) return;
    await api.deleteNode(this.chatId, target.id);
    await this._load();
    this._emit("chats-changed");
  }

  /** With the whole chat gone, the app navigates away from this view. */
  private async _confirmDeleteChat(): Promise<void> {
    this.deleteChatOpen = false;
    await api.deleteChat(this.chatId);
    this._emit("chats-changed");
    this._emit("not-found");
  }

  /** Deleting is offered from the settings modal, which the confirmation replaces. */
  private _deleteChat(): void {
    this.chatSettingsOpen = false;
    this.deleteChatOpen = true;
  }

  /**
   * Downloads the chat as a JSON file in the exchange format. The settings
   * modal closes around the download, so its failure reports through the
   * prompt's error popover.
   */
  private async _exportChat(): Promise<void> {
    const chat = this.chat;
    this.chatSettingsOpen = false;
    if (!chat) return;
    const title = chat.metadata.title.replace(/[^\p{L}\p{N}\-. ]+/gu, "_").trim();
    try {
      await downloadChat(chat.id, `${title || "chat"}.json`);
    } catch {
      this.promptError = "Could not export the chat.";
    }
  }

  override render() {
    const chat = this.chat;
    if (!chat) return html`<p class="loading">Loading…</p>`;
    const path = displayPath(chat);
    const last = path[path.length - 1];
    const action = this._action;
    const actionLabel = promptActionLabels[action];
    const completions = this._completions;
    const highlighted = this.activeCompletion >= 0 && this.activeCompletion < completions.length;
    const needsModel = action !== "stop" && !this.selectedModel;
    const supportsImages = this._modelSupportsImages;

    return html`
      <div
        class="messages"
        @scroll=${(e: Event) => this._onMessagesScroll(e)}
        @view-image=${(e: CustomEvent<string>) => (this.viewingImage = e.detail)}
        @edit-message=${(e: CustomEvent<{ id: string; content: string; images: string[] }>) => void this._editMessage(e)}
        @delete-message=${(e: CustomEvent<string>) => (this.deleteTarget = chat.nodes.find((n) => n.id === e.detail) ?? null)}
        @regenerate-message=${(e: CustomEvent<string>) => void this._regenerate(e.detail)}
        @illustrate-message=${(e: CustomEvent<string>) => {
          this.illustrateTarget = e.detail;
          this.illustrateGuidance = "";
        }}
        @delete-annotation=${(e: CustomEvent<string>) => (this.deleteAnnotationTarget = chat.annotations.find((a) => a.id === e.detail) ?? null)}
        @select-sibling=${(e: CustomEvent<string>) => void this._selectSibling(e)}
      >
        ${path.map(
          (node) =>
            html`<cozychat-message
              .node=${node}
              .chat=${chat}
              .annotations=${chat.annotations.filter((a) => a.nodeId === node.id)}
              .supportsImages=${supportsImages}
            ></cozychat-message>`,
        )}
      </div>
      <form class="prompt-box" @submit=${(e: Event) => (e.preventDefault(), void this._submit())}>
        ${
          this.pendingImages.length
            ? html`
                <ul class="pending-images" role="list" aria-label="Attached images">
                  ${this.pendingImages.map(
                    (src, index) => html`
                      <li>
                        <cozychat-image-preview
                          .src=${src}
                          removable
                          @remove-image=${() => this._removePendingImage(index)}
                          @view-image=${(e: CustomEvent<string>) => (this.viewingImage = e.detail)}
                        ></cozychat-image-preview>
                      </li>
                    `,
                  )}
                </ul>
              `
            : nothing
        }
        <div class="prompt-main">
          <label class="visually-hidden" for="prompt-input">Write a message</label>
          <div class="prompt-field">
            <div class="prompt-popovers">
              ${
                this.promptError
                  ? html`
                      <cozychat-popover
                        id="prompt-error"
                        role="alert"
                        dismiss-label="Dismiss"
                        @close=${() => (this.promptError = "")}
                      >
                        <p>${this.promptError}</p>
                      </cozychat-popover>
                    `
                  : nothing
              }
              ${
                completions.length
                  ? html`
                      <cozychat-popover
                        id="prompt-completions"
                        role="listbox"
                        aria-label="Slash commands"
                      >
                        ${completions.map(
                          (command, index) => html`
                            <div
                              id=${`prompt-completion-${index}`}
                              role="option"
                              aria-selected=${index === this.activeCompletion ? "true" : "false"}
                              @mousedown=${(e: Event) => this._keepPromptFocused(e)}
                              @click=${() => this._completeCommand(command)}
                            >
                              ${command.usage}
                            </div>
                          `,
                        )}
                      </cozychat-popover>
                    `
                  : nothing
              }
            </div>
            <textarea
              id="prompt-input"
              rows="2"
              ?disabled=${action !== "send"}
              role="combobox"
              aria-autocomplete="list"
              aria-expanded=${completions.length ? "true" : "false"}
              aria-controls=${completions.length ? "prompt-completions" : nothing}
              aria-describedby=${this.promptError ? "prompt-error" : nothing}
              aria-activedescendant=${
                highlighted ? `prompt-completion-${this.activeCompletion}` : nothing
              }
              .value=${this.prompt}
              @input=${(e: Event) => this._setPrompt((e.target as HTMLTextAreaElement).value)}
              @focus=${() => this._setPromptFocused(true)}
              @blur=${() => this._setPromptFocused(false)}
              @keydown=${(e: KeyboardEvent) => this._onPromptKeydown(e)}
            ></textarea>
          </div>
          <cozychat-button
            appearance="icon"
            aria-label="Chat settings"
            title="Chat settings"
            @click=${() => (this.chatSettingsOpen = true)}
          >
            <lucide-settings size="18" aria-hidden="true"></lucide-settings>
          </cozychat-button>
          ${
            supportsImages
              ? html`
                  <cozychat-button
                    appearance="icon"
                    aria-label="Attach image"
                    title="Attach image"
                    @click=${() => this.renderRoot.querySelector<HTMLInputElement>("#prompt-images")?.click()}
                  >
                    <lucide-image-plus size="18" aria-hidden="true"></lucide-image-plus>
                  </cozychat-button>
                  <input
                    id="prompt-images"
                    class="visually-hidden"
                    type="file"
                    accept="image/*"
                    multiple
                    tabindex="-1"
                    @change=${(e: Event) => void this._attachImages(e)}
                  />
                `
              : nothing
          }
          <cozychat-button
            type="submit"
            appearance="primary"
            aria-label=${actionLabel}
            title=${needsModel ? "Select a model in the chat settings" : nothing}
            ?disabled=${needsModel}
          >
            ${
              action === "stop"
                ? html`<lucide-square size="18" aria-hidden="true"></lucide-square>`
                : html`<lucide-send size="18" aria-hidden="true"></lucide-send>`
            }
            ${actionLabel}
          </cozychat-button>
        </div>
      </form>
      ${
        this.chatSettingsOpen
          ? html`
              <cozychat-chat-settings-modal
                .title=${chat.metadata.title}
                .canGenerateTitle=${this._canGenerateTitle}
                .models=${this.models}
                .model=${this.selectedModel}
                .modelError=${this.modelError}
                .imageModel=${this.selectedImageModel}
                .imageModelError=${this.imageModelError}
                .preserveReasoning=${this.preserveReasoning}
                .preserveReasoningError=${this.preserveReasoningError}
                @close=${() => (this.chatSettingsOpen = false)}
                @set-title=${(e: CustomEvent<string>) => void this._setTitle(e.detail)}
                @generate-title=${() => void this._generateTitle()}
                @set-model=${(e: CustomEvent<string>) => void this._setModel(e.detail)}
                @set-image-model=${(e: CustomEvent<string>) => void this._setImageModel(e.detail)}
                @set-preserve-reasoning=${(e: CustomEvent<boolean>) =>
                  void this._setPreserveReasoning(e.detail)}
                @export-chat=${() => void this._exportChat()}
                @delete-chat=${() => this._deleteChat()}
              ></cozychat-chat-settings-modal>
            `
          : ""
      }
      ${
        this.deleteTarget
          ? html`
              <cozychat-modal
                heading="Delete message?"
                initial-focus="cancel"
                @close=${() => (this.deleteTarget = null)}
              >
                <p>This message and all its replies will be deleted.</p>
                <cozychat-button
                  appearance="primary"
                  slot="actions"
                  @click=${() => void this._confirmDelete()}
                >
                  Delete
                </cozychat-button>
              </cozychat-modal>
            `
          : ""
      }
      ${
        this.deleteAnnotationTarget
          ? html`
              <cozychat-modal
                heading="Delete illustration?"
                initial-focus="cancel"
                @close=${() => (this.deleteAnnotationTarget = null)}
              >
                <p>This illustration will be deleted.</p>
                <cozychat-button
                  appearance="primary"
                  slot="actions"
                  @click=${() => void this._confirmDeleteAnnotation()}
                >
                  Delete
                </cozychat-button>
              </cozychat-modal>
            `
          : ""
      }
      ${
        this.deleteChatOpen
          ? html`
              <cozychat-modal
                heading="Delete chat?"
                initial-focus="cancel"
                @close=${() => (this.deleteChatOpen = false)}
              >
                <p>This chat and all its messages will be deleted.</p>
                <cozychat-button
                  appearance="primary"
                  slot="actions"
                  @click=${() => void this._confirmDeleteChat()}
                >
                  Delete
                </cozychat-button>
              </cozychat-modal>
            `
          : ""
      }
      ${
        this.illustrateTarget
          ? html`
              <cozychat-modal
                heading="Generate illustration"
                @close=${() => {
                  this.illustrateTarget = null;
                  this.illustrateGuidance = "";
                }}
              >
                <p>Generate an illustration of the conversation up to this message.</p>
                <div class="illustrate-form">
                  <label for="illustrate-guidance">Custom instructions (optional)</label>
                  <textarea
                    id="illustrate-guidance"
                    rows="3"
                    .value=${this.illustrateGuidance}
                    @input=${(e: Event) =>
                      (this.illustrateGuidance = (e.target as HTMLTextAreaElement).value)}
                    @keydown=${(e: KeyboardEvent) => {
                      if (e.key === "Enter" && !e.shiftKey && !softKeyboardOpen()) {
                        e.preventDefault();
                        void this._confirmIllustrate();
                      }
                    }}
                  ></textarea>
                </div>
                <cozychat-button
                  appearance="primary"
                  slot="actions"
                  @click=${() => void this._confirmIllustrate()}
                >
                  Generate
                </cozychat-button>
              </cozychat-modal>
            `
          : ""
      }
      ${
        this.helpOpen
          ? html`<cozychat-slash-help-modal
              @close=${() => (this.helpOpen = false)}
            ></cozychat-slash-help-modal>`
          : ""
      }
      ${
        this.viewingImage
          ? html`
              <cozychat-modal
                heading="Image"
                cancel-label="Close"
                initial-focus="cancel"
                wide
                @close=${() => (this.viewingImage = null)}
              >
                <img class="viewed-image" src=${this.viewingImage} alt="Attached image" />
              </cozychat-modal>
            `
          : ""
      }
      ${last.pending ? html`<p class="visually-hidden" role="status">Assistant is responding</p>` : ""}
    `;
  }
}
