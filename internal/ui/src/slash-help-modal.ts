import { LitElement, css, html } from "lit";
import { customElement } from "lit/decorators.js";

import { slashCommands } from "./slash-commands.ts";
import { base } from "./styles.ts";
import "./modal.ts";

/** The modal listing the available slash commands and what they do. */
@customElement("cozychat-slash-help-modal")
export class CozyChatSlashHelpModal extends LitElement {
  static styles = [
    base,
    css`
      dl {
        margin: 0;
        display: grid;
        gap: 0.6rem;
      }

      .command {
        display: grid;
        gap: 0.1rem;
      }

      dt {
        font-family: ui-monospace, "JetBrains Mono", "Cascadia Code", monospace;
        font-weight: 600;
      }

      dd {
        margin: 0;
        color: var(--muted);
      }
    `,
  ];

  override render() {
    return html`
      <cozychat-modal
        heading="Slash commands"
        cancel-label="Close"
        @close=${() => this.dispatchEvent(new CustomEvent("close"))}
      >
        <dl>
          ${slashCommands.map(
            (command) => html`
              <div class="command">
                <dt>${command.usage}</dt>
                <dd>${command.description}</dd>
              </div>
            `,
          )}
        </dl>
      </cozychat-modal>
    `;
  }
}
