import { LitElement, css, html } from "lit";
import { customElement, property } from "lit/decorators.js";

import { base } from "./styles.ts";

/**
 * The shared button, used for every button in the app: labels and icons go in the
 * default slot.
 *
 * The shadow root renders a native `button` so that focus, keyboard activation, and
 * form submission stay native. ARIA attributes placed on this element are forwarded
 * to that inner button, since assistive technology reads names and state from the
 * control itself.
 */
@customElement("cozychat-button")
export class CozyChatButton extends LitElement {
  static styles = [
    base,
    css`
      :host {
        display: inline-flex;
      }

      button {
        display: inline-flex;
        align-items: center;
        justify-content: center;
        gap: 0.5em;
        color: var(--text);
        background: var(--panel);
        border: 1px solid var(--border);
        border-radius: 8px;
        padding: 0.4em 0.9em;
        cursor: pointer;
      }

      /* Slotted icons size themselves with their own size attribute, and have to be
       * laid out as flex containers so their box hugs the glyph instead of a
       * baseline-aligned line box. */
      ::slotted(*) {
        display: inline-flex;
        align-items: center;
      }

      :host([appearance="primary"]) button {
        background: var(--accent);
        color: var(--accent-ink);
        border-color: var(--accent);
      }

      :host([appearance="icon"]) button {
        border: none;
        background: none;
        border-radius: 6px;
        padding: 0.35em;
        color: var(--muted);
      }

      :host([appearance="icon"]) button:hover,
      :host([appearance="icon"]) button:focus-visible {
        background: var(--bg);
        color: var(--text);
      }

      button:disabled {
        opacity: 0.4;
        cursor: default;
      }
    `,
  ];

  /** The visual style of the button. */
  @property({ reflect: true })
  appearance: "default" | "primary" | "icon" = "default";

  /** The type of the inner button; `submit` and `reset` work when inside a form. */
  @property()
  type: "button" | "submit" | "reset" = "button";

  @property({ type: Boolean, reflect: true })
  disabled = false;

  /** Forwarded to the inner button as `aria-label`. */
  @property({ attribute: "aria-label" })
  ariaLabel: string | null = null;

  /** Forwarded to the inner button as `aria-controls`. */
  @property({ attribute: "aria-controls" })
  ariaControls: string | null = null;

  /** Forwarded to the inner button as `aria-expanded`. */
  @property({ attribute: "aria-expanded" })
  ariaExpanded: string | null = null;

  static formAssociated = true;

  private _form: HTMLFormElement | null = null;

  formAssociatedCallback(form: HTMLFormElement | null): void {
    this._form = form;
  }

  private _activate(): void {
    if (!this._form) return;
    if (this.type === "submit") this._form.requestSubmit();
    else if (this.type === "reset") this._form.reset();
  }

  override render() {
    return html`
      <button
        type=${this.type}
        ?disabled=${this.disabled}
        aria-label=${this.ariaLabel}
        aria-controls=${this.ariaControls}
        aria-expanded=${this.ariaExpanded}
        @click=${() => this._activate()}
      >
        <slot></slot>
      </button>
    `;
  }
}
