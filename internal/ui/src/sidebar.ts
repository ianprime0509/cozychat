import { LitElement, css, html } from "lit";
import { customElement, property } from "lit/decorators.js";

import type { ChatSummary } from "./api.ts";
import { base, scrollbar } from "./styles.ts";
import type { ListItem } from "./list.ts";
import "./button.ts";
import "./list.ts";
import "@gyeonghokim/lucide-lit/icons/message-square-plus";
import "@gyeonghokim/lucide-lit/icons/upload";

/** The sidebar: recent chats, a new-chat button, and a chat import. */
@customElement("cozychat-sidebar")
export class CozyChatSidebar extends LitElement {
  static styles = [
    base,
    scrollbar,
    css`
      :host {
        display: block;
        height: 100%;
        border-inline-end: 1px solid var(--border);
        background: var(--panel);
        padding: 0.75rem;
        overflow-y: auto;
      }

      .sidebar-top {
        display: grid;
        gap: 0.5rem;
        margin: 0 0 0.75rem;
      }

      cozychat-button {
        width: 100%;
      }

      @media (max-width: 640px) {
        :host {
          position: fixed;
          inset-block: 0;
          inset-inline-start: 0;
          width: min(18rem, 85vw);
          z-index: 20;
          box-shadow: 4px 0 24px var(--shadow);
          transform: translateX(-100%);
          visibility: hidden;
        }

        :host([open]) {
          transform: none;
          visibility: visible;
        }
      }

      @media (max-width: 640px) and (prefers-reduced-motion: no-preference) {
        :host {
          transition:
            transform var(--dur) var(--ease),
            visibility var(--dur) var(--ease) allow-discrete;
        }
      }
    `,
  ];

  @property({ type: Array })
  chats: ChatSummary[] = [];

  @property({ type: String, attribute: "active-chat-id" })
  activeChatId = "";

  @property({ type: Boolean, reflect: true })
  open = false;

  private get _items(): ListItem[] {
    return this.chats.map((chat) => ({
      value: chat.id,
      label: chat.title || "Untitled",
      placeholder: !chat.title,
      active: chat.id === this.activeChatId,
    }));
  }

  private _select(id: string): void {
    this.dispatchEvent(new CustomEvent("select-chat", { detail: id }));
  }

  override render() {
    return html`
      <nav aria-label="Chats">
        <div class="sidebar-top">
          <cozychat-button
            appearance="primary"
            @click=${() => this.dispatchEvent(new CustomEvent("new-chat"))}
          >
            <lucide-message-square-plus size="18" aria-hidden="true"></lucide-message-square-plus>
            New chat
          </cozychat-button>
          <cozychat-button @click=${() => this.dispatchEvent(new CustomEvent("import-chat"))}>
            <lucide-upload size="18" aria-hidden="true"></lucide-upload>
            Import chat
          </cozychat-button>
        </div>
        <cozychat-list
          .items=${this._items}
          @select=${(e: CustomEvent<string>) => this._select(e.detail)}
        ></cozychat-list>
      </nav>
    `;
  }
}
