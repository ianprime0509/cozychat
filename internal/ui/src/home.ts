import { LitElement, css, html } from "lit";
import { customElement, property } from "lit/decorators.js";

import type { ChatSummary } from "./api.ts";
import { base } from "./styles.ts";
import type { ListItem } from "./list.ts";
import "./button.ts";
import "./list.ts";
import "@gyeonghokim/lucide-lit/icons/message-square-plus";
import "@gyeonghokim/lucide-lit/icons/upload";

/** The home view: greeting, start-a-new-chat and import buttons, and recent chats. */
@customElement("cozychat-home")
export class CozyChatHome extends LitElement {
  static styles = [
    base,
    css`
      .home {
        padding: 2rem clamp(1rem, 5vw, 4rem);
        max-width: 42rem;
        margin-inline: auto;
      }

      .home h1 {
        font-size: 1.8rem;
        margin-block-start: 0;
      }

      .home section {
        margin-block-start: 2rem;
      }

      .home h2 {
        font-size: 1.1rem;
      }
    `,
  ];

  @property({ type: Array })
  chats: ChatSummary[] = [];

  override render() {
    const recent: ListItem[] = this.chats.slice(0, 10).map((chat) => ({
      value: chat.id,
      label: chat.title || "Untitled",
      placeholder: !chat.title,
    }));

    return html`
      <div class="home">
        <h1>Hello</h1>
        <p>Welcome to CozyChat. What would you like to create today?</p>
        <p>
          <cozychat-button
            appearance="primary"
            @click=${() => this.dispatchEvent(new CustomEvent("new-chat"))}
          >
            <lucide-message-square-plus size="18" aria-hidden="true"></lucide-message-square-plus>
            Start a new chat
          </cozychat-button>
          <cozychat-button @click=${() => this.dispatchEvent(new CustomEvent("import-chat"))}>
            <lucide-upload size="18" aria-hidden="true"></lucide-upload>
            Import chat
          </cozychat-button>
        </p>
        ${
          recent.length > 0
            ? html`
                <section aria-labelledby="recent-heading">
                  <h2 id="recent-heading">Recent chats</h2>
                  <nav aria-label="Recent chats">
                    <cozychat-list
                      .items=${recent}
                      @select=${(e: CustomEvent<string>) =>
                        this.dispatchEvent(new CustomEvent("select-chat", { detail: e.detail }))}
                    ></cozychat-list>
                  </nav>
                </section>
              `
            : ""
        }
      </div>
    `;
  }
}
