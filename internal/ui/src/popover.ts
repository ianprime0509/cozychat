import { LitElement, css, html, nothing } from "lit";
import { customElement, property } from "lit/decorators.js";
import { classMap } from "lit/directives/class-map.js";

import { base } from "./styles.ts";
import "./button.ts";
import "@gyeonghokim/lucide-lit/icons/x";

/**
 * The shared popover panel: content goes in the default slot, which the popover
 * styles for itself. When `dismiss-label` is set a close button is rendered and
 * pressing it emits `close`; otherwise the popover stays as long as the parent
 * renders it. The parent positions it, stacking the popovers it shows.
 */
@customElement("cozychat-popover")
export class CozyChatPopover extends LitElement {
  static styles = [
    base,
    css`
      :host {
        display: block;
        color: var(--text);
      }

      .panel {
        display: grid;
        gap: 0.15rem;
        background: var(--panel);
        border: 1px solid var(--border);
        border-radius: 8px;
        padding: 0.4rem;
        box-shadow: 0 2px 12px var(--shadow);
      }

      .panel.dismissible {
        position: relative;
        padding-inline-end: 2.4rem;
      }

      .dismiss {
        position: absolute;
        inset-block-start: 0.3rem;
        inset-inline-end: 0.3rem;
      }

      ::slotted(*) {
        display: grid;
        padding: 0.3em 0.5em;
        margin: 0;
        border-radius: 6px;
      }

      ::slotted([aria-selected="true"]) {
        background: var(--bg);
      }

      /* Completion entries are command syntax, so they are set in mono like the
       * rest of the app's code, and they respond to clicks. */
      ::slotted([role="option"]) {
        font-family: ui-monospace, "JetBrains Mono", "Cascadia Code", monospace;
        cursor: pointer;
      }
    `,
  ];

  /** The label of the close button; the button is only rendered when it is set. */
  @property({ attribute: "dismiss-label" })
  dismissLabel = "";

  private _dismiss(): void {
    this.dispatchEvent(new CustomEvent("close", { bubbles: true, composed: true }));
  }

  override render() {
    return html`
      <div class=${classMap({ panel: true, dismissible: this.dismissLabel !== "" })}>
        <slot></slot>
        ${
          this.dismissLabel
            ? html`
                <cozychat-button
                  appearance="icon"
                  class="dismiss"
                  aria-label=${this.dismissLabel}
                  @click=${() => this._dismiss()}
                >
                  <lucide-x size="16" aria-hidden="true"></lucide-x>
                </cozychat-button>
              `
            : nothing
        }
      </div>
    `;
  }
}
