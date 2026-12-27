import { LitElement, css, html } from "lit";
import { customElement, property, state } from "lit/decorators.js";

import type { PersonaSummary } from "./api.ts";
import type { ListItem } from "./list.ts";
import { base } from "./styles.ts";
import "./button.ts";
import "./list.ts";
import "./modal.ts";

const CUSTOM_VALUE = "__custom__";

/** The modal for choosing which persona to start a new chat with. */
@customElement("cozychat-persona-modal")
export class CozyChatPersonaModal extends LitElement {
  static styles = [
    base,
    css`
      textarea {
        inline-size: 100%;
        color: var(--text);
        background: var(--bg);
        border: 1px solid var(--border);
        border-radius: 8px;
        padding: 0.4em 0.6em;
        resize: vertical;
      }

      label {
        display: block;
        font-weight: 600;
        margin-block-end: 0.35rem;
      }
    `,
  ];

  @property({ type: Array })
  personas: PersonaSummary[] = [];

  @state()
  private _customOpen = false;

  @state()
  private _definition = "";

  private _presentName(persona: PersonaSummary): string {
    return persona.name || persona.id;
  }

  private async _onSelect(value: string): Promise<void> {
    if (value !== CUSTOM_VALUE) {
      this.dispatchEvent(new CustomEvent("pick", { detail: value }));
      return;
    }
    this._customOpen = true;
    await this.updateComplete;
    this.renderRoot.querySelector<HTMLTextAreaElement>("#custom-definition")?.focus();
  }

  private _submitCustom(): void {
    const definition = this._definition.trim();
    if (!definition) return;
    this._customOpen = false;
    this.dispatchEvent(new CustomEvent("pick-custom", { detail: definition }));
  }

  override render() {
    const items: ListItem[] = [
      ...this.personas.map((persona) => ({
        value: persona.id,
        label: this._presentName(persona),
        description: persona.description,
      })),
      {
        value: CUSTOM_VALUE,
        label: "Custom persona",
        description: "Enter a persona definition for this chat.",
      },
    ];

    return html`
      <cozychat-modal
        heading="Choose a persona"
        @close=${() => {
          this._customOpen = false;
          this.dispatchEvent(new CustomEvent("close"));
        }}
      >
        <cozychat-list
          .items=${items}
          @select=${(e: CustomEvent<string>) => void this._onSelect(e.detail)}
        ></cozychat-list>
      </cozychat-modal>
      ${
        this._customOpen
          ? html`
              <cozychat-modal heading="Custom persona" @close=${() => (this._customOpen = false)}>
                <label for="custom-definition">Persona definition</label>
                <textarea
                  id="custom-definition"
                  rows="6"
                  .value=${this._definition}
                  @input=${(e: Event) =>
                    (this._definition = (e.target as HTMLTextAreaElement).value)}
                ></textarea>
                <cozychat-button
                  appearance="primary"
                  slot="actions"
                  ?disabled=${!this._definition.trim()}
                  @click=${() => this._submitCustom()}
                >
                  Start chat
                </cozychat-button>
              </cozychat-modal>
            `
          : ""
      }
    `;
  }
}
