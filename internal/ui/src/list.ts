import { LitElement, css, html, nothing } from "lit";
import { customElement, property } from "lit/decorators.js";

import { base } from "./styles.ts";

/** One selectable row of a {@link CozyChatList}. */
export interface ListItem {
  value: string;
  label: string;
  description?: string;
  active?: boolean;
  /** The label stands in for a value the item does not have yet, so it is italicised. */
  placeholder?: boolean;
}

/** A vertical list of selectable items; `select` carries the value of the row clicked. */
@customElement("cozychat-list")
export class CozyChatList extends LitElement {
  static styles = [
    base,
    css`
      ul {
        list-style: none;
        margin: 0;
        padding: 0;
        display: grid;
        gap: 0.25rem;
      }

      button {
        display: grid;
        gap: 0.15rem;
        width: 100%;
        text-align: start;
        border: 1px solid transparent;
        background: none;
        border-radius: 8px;
        padding: 0.45em 0.7em;
        color: var(--text);
        cursor: pointer;
      }

      button:hover {
        background: var(--bg);
      }

      button.active {
        background: var(--bg);
        border-color: var(--border);
      }

      .label {
        font-weight: 600;
      }

      .label.placeholder {
        font-style: italic;
      }

      .description {
        font-size: 0.9rem;
        color: var(--muted);
      }
    `,
  ];

  @property({ type: Array })
  items: ListItem[] = [];

  private _select(value: string): void {
    this.dispatchEvent(new CustomEvent("select", { detail: value, bubbles: true, composed: true }));
  }

  override render() {
    return html`
      <ul role="list">
        ${this.items.map(
          (item) => html`
            <li>
              <button
                type="button"
                class=${item.active ? "active" : ""}
                aria-current=${item.active ? "true" : "false"}
                @click=${() => this._select(item.value)}
              >
                <span class=${item.placeholder ? "label placeholder" : "label"}>${item.label}</span>
                ${item.description ? html`<span class="description">${item.description}</span>` : nothing}
              </button>
            </li>
          `,
        )}
      </ul>
    `;
  }
}
