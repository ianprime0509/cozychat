import { LitElement, css, html } from "lit";
import { customElement, state } from "lit/decorators.js";

import { api } from "./api.ts";
import type { Chat, ChatSummary, PersonaSummary } from "./api.ts";
import { base } from "./styles.ts";
import "./button.ts";
import "./sidebar.ts";
import "./home.ts";
import "./chat-view.ts";
import "./persona-modal.ts";
import "./popover.ts";
import "@gyeonghokim/lucide-lit/icons/menu";

/**
 * The application shell: routing between the home view and the chat view, the
 * sidebar, and the new-chat persona picker.
 */
@customElement("cozychat-app")
export class CozyChatApp extends LitElement {
  static styles = [
    base,
    css`
      :host {
        display: block;
        height: 100%;
      }

      .layout {
        display: grid;
        grid-template-columns: minmax(14rem, 18rem) minmax(0, 1fr);
        grid-template-rows: 100%;
        height: 100%;
      }

      .backdrop {
        position: fixed;
        inset: 0;
        background: var(--shadow);
        z-index: 10;
        display: none;
      }

      .content {
        display: flex;
        flex-direction: column;
        min-width: 0;
        min-height: 0;
        height: 100%;
      }

      .topbar {
        display: none;
        align-items: center;
        gap: 0.5rem;
        border-block-end: 1px solid var(--border);
        padding: 0.5rem 0.75rem;
        background: var(--panel);
      }

      .topbar .title {
        font-weight: 600;
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
      }

      .topbar .title.placeholder {
        font-style: italic;
      }

      .mobile-only {
        display: none;
      }

      .visually-hidden {
        position: absolute;
        width: 1px;
        height: 1px;
        overflow: hidden;
        clip-path: inset(50%);
        white-space: nowrap;
      }

      .import-error {
        position: fixed;
        inset-block-start: 1rem;
        inset-inline: 0;
        z-index: 30;
        display: flex;
        justify-content: center;
        padding-inline: 1rem;
        pointer-events: none;
      }

      .import-error cozychat-popover {
        pointer-events: auto;
        max-inline-size: 24rem;
      }

      @media (max-width: 640px) {
        .layout {
          grid-template-columns: minmax(0, 1fr);
        }

        .backdrop {
          display: block;
          visibility: hidden;
          opacity: 0;
        }

        .backdrop[open] {
          visibility: visible;
          opacity: 1;
        }

        .mobile-only {
          display: flex;
        }
      }

      @media (max-width: 640px) and (prefers-reduced-motion: no-preference) {
        .backdrop {
          transition:
            opacity var(--dur) var(--ease),
            visibility var(--dur) var(--ease) allow-discrete;
        }
      }
    `,
  ];

  @state()
  chats: ChatSummary[] = [];

  @state()
  chatId = "";

  @state()
  sidebarOpen = false;

  @state()
  pickPersona = false;

  @state()
  personas: PersonaSummary[] = [];

  /** The error from importing a chat, empty when the last import succeeded. */
  @state()
  importError = "";

  private _uuidPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

  override connectedCallback(): void {
    super.connectedCallback();
    window.addEventListener("popstate", () => this._syncRoute());
    void this.refreshChats();
    this._syncRoute();
  }

  async refreshChats(): Promise<void> {
    this.chats = (await api.listChats()).chats ?? [];
  }

  navigate(path: string): void {
    history.pushState({}, "", path);
    this._syncRoute();
  }

  private _syncRoute(): void {
    const match = /^\/chat\/([^/]+)$/.exec(location.pathname);
    if (match) {
      if (this._uuidPattern.test(match[1])) {
        this.chatId = match[1];
        return;
      }
      history.pushState({}, "", "/");
    }
    this.chatId = "";
  }

  private _selectChat(id: string): void {
    this.sidebarOpen = false;
    this.navigate(`/chat/${id}`);
  }

  private async _onNewChat(): Promise<void> {
    this.sidebarOpen = false;
    this.personas = (await api.listPersonas()).personas ?? [];
    this.pickPersona = true;
  }

  private async _startChat(personaId: string): Promise<void> {
    this.pickPersona = false;
    const chat = await api.createChat(personaId);
    await this._openChat(chat);
  }

  private async _startCustomChat(definition: string): Promise<void> {
    this.pickPersona = false;
    const chat = await api.createChatWithDefinition(definition);
    await this._openChat(chat);
  }

  private async _openChat(chat: Chat): Promise<void> {
    await this.refreshChats();
    this._selectChat(chat.id);
  }

  /** Importing is offered from the sidebar and the home view; both open the file picker. */
  private _onImportChat(): void {
    this.sidebarOpen = false;
    this.renderRoot.querySelector<HTMLInputElement>("#import-input")?.click();
  }

  /** Imports the picked chat file, keeping its ID, and opens the imported chat. */
  private async _importFile(e: Event): Promise<void> {
    const input = e.target as HTMLInputElement;
    const file = input.files?.[0];
    input.value = "";
    if (!file) return;
    this.importError = "";
    try {
      const chat = await api.importChat(await file.text());
      await this.refreshChats();
      this._selectChat(chat.id);
    } catch {
      this.importError =
        "Could not import the chat: the file is not a CozyChat chat, or a chat with that ID already exists.";
    }
  }

  override render() {
    const chat = this.chats.find((c) => c.id === this.chatId);
    const placeholder = chat !== undefined && !chat.title;
    const title = chat ? chat.title || "Untitled" : "CozyChat";

    return html`
      <div class="layout">
        <cozychat-sidebar
          id="sidebar"
          ?open=${this.sidebarOpen}
          .chats=${this.chats}
          .activeChatId=${this.chatId}
          @select-chat=${(e: CustomEvent<string>) => this._selectChat(e.detail)}
          @new-chat=${() => void this._onNewChat()}
          @import-chat=${() => this._onImportChat()}
          @toggle-sidebar=${() => (this.sidebarOpen = !this.sidebarOpen)}
        ></cozychat-sidebar>
        <div
          class="backdrop"
          ?open=${this.sidebarOpen}
          @click=${() => (this.sidebarOpen = false)}
        ></div>
        <main class="content">
          <header class="mobile-only topbar">
            <cozychat-button
              appearance="icon"
              aria-label="Toggle sidebar"
              aria-controls="sidebar"
              aria-expanded=${this.sidebarOpen ? "true" : "false"}
              @click=${() => (this.sidebarOpen = !this.sidebarOpen)}
            >
              <lucide-menu size="18" aria-hidden="true"></lucide-menu>
            </cozychat-button>
            <span class=${placeholder ? "title placeholder" : "title"}>${title}</span>
          </header>
          ${
            this.chatId
              ? html`<cozychat-chat-view
                  .chatId=${this.chatId}
                  @chats-changed=${() => void this.refreshChats()}
                  @not-found=${() => this.navigate("/")}
                ></cozychat-chat-view>`
              : html`<cozychat-home
                  .chats=${this.chats}
                  @select-chat=${(e: CustomEvent<string>) => this._selectChat(e.detail)}
                  @new-chat=${() => void this._onNewChat()}
                  @import-chat=${() => this._onImportChat()}
                ></cozychat-home>`
          }
        </main>
      </div>
      <input
        id="import-input"
        class="visually-hidden"
        type="file"
        accept=".json,application/json"
        tabindex="-1"
        @change=${(e: Event) => void this._importFile(e)}
      />
      ${
        this.importError
          ? html`
              <div class="import-error">
                <cozychat-popover
                  role="alert"
                  dismiss-label="Dismiss"
                  @close=${() => (this.importError = "")}
                >
                  <p>${this.importError}</p>
                </cozychat-popover>
              </div>
            `
          : ""
      }
      ${
        this.pickPersona
          ? html`<cozychat-persona-modal
              .personas=${this.personas}
              @pick=${(e: CustomEvent<string>) => void this._startChat(e.detail)}
              @pick-custom=${(e: CustomEvent<string>) => void this._startCustomChat(e.detail)}
              @close=${() => (this.pickPersona = false)}
            ></cozychat-persona-modal>`
          : ""
      }
    `;
  }
}
