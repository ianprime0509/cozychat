import { LitElement, css, html } from "lit";
import { customElement, property } from "lit/decorators.js";
import { ref } from "lit/directives/ref.js";

import { base, scrollbar } from "./styles.ts";
import "./button.ts";

const FOCUSABLE_SELECTOR =
  'a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])';

/** Every focusable element under `root`, in flat-tree order, descending through slots and shadow roots. */
function* focusables(root: Node): Generator<HTMLElement> {
  if (root instanceof HTMLElement) {
    if (root.matches(FOCUSABLE_SELECTOR) && !root.matches(":disabled, [inert]")) yield root;
    if (root.shadowRoot) yield* focusables(root.shadowRoot);
  }
  const children = root instanceof HTMLSlotElement ? root.assignedNodes() : root.childNodes;
  for (const child of children) yield* focusables(child);
}

const firstFocusable = (root: Node): HTMLElement | null => focusables(root).next().value ?? null;

/**
 * The shared modal dialog: it opens itself when it is first rendered, closes on
 * Escape and on clicks in the backdrop, and offers a cancel action. The body goes in
 * the default slot, and any affirmative actions in the `actions` slot.
 */
@customElement("cozychat-modal")
export class CozyChatModal extends LitElement {
  static styles = [
    base,
    scrollbar,
    css`
      dialog {
        background: var(--panel);
        color: var(--text);
        border: 1px solid var(--border);
        border-radius: 12px;
        padding: 1.25rem;
        inline-size: min(26rem, calc(100vw - 2rem));
        max-block-size: calc(100vh - 2rem);
        max-block-size: calc(100dvh - 2rem);
        box-shadow: 0 4px 24px var(--shadow);
      }

      dialog::backdrop {
        background: var(--shadow);
      }

      :host([wide]) dialog {
        inline-size: min(64rem, calc(100vw - 2rem));
      }

      h2 {
        margin-block-start: 0;
        font-size: 1.1rem;
      }

      .actions {
        display: flex;
        align-items: center;
        gap: 0.5rem;
        margin-block-start: 1rem;
      }

      @media (prefers-reduced-motion: no-preference) {
        dialog {
          animation: modal-in var(--dur) var(--ease) both;
        }

        dialog::backdrop {
          animation: fade-in var(--dur) var(--ease) both;
        }
      }

      @keyframes modal-in {
        from {
          opacity: 0;
          transform: translateY(0.5rem) scale(0.98);
        }
      }

      @keyframes fade-in {
        from {
          opacity: 0;
        }
      }
    `,
  ];

  /** The heading at the top of the dialog, and its accessible name. */
  @property()
  heading = "";

  /** The label of the cancel button the dialog provides. */
  @property({ attribute: "cancel-label" })
  cancelLabel = "Cancel";

  /** Where focus goes when the dialog opens; `cancel` targets the cancel button. */
  @property({ attribute: "initial-focus" })
  initialFocus: "first" | "cancel" = "first";

  /** Renders the dialog at a larger width, for viewing images. */
  @property({ type: Boolean, reflect: true })
  wide = false;

  private _dialog?: HTMLDialogElement;

  /**
   * Opened on the first render; ref callbacks run while the dialog is still in a
   * DocumentFragment, so it can only be shown once the render has committed.
   */
  override async firstUpdated(): Promise<void> {
    this._dialog?.showModal();
    // Slotted content is upgraded and rendered in microtasks queued after this one,
    // so focusable elements only become findable on the next microtask.
    await Promise.resolve();
    const root =
      this.initialFocus === "cancel" ? this.shadowRoot?.querySelector("form") : this._dialog;
    if (root) firstFocusable(root)?.focus();
  }

  private _dismissOnBackdrop(e: MouseEvent): void {
    const dialog = e.currentTarget as HTMLDialogElement;
    if (e.target !== dialog) return;
    const r = dialog.getBoundingClientRect();
    if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) {
      dialog.close();
    }
  }

  override render() {
    return html`
      <dialog
        aria-labelledby="heading"
        ${ref((el) => {
          this._dialog = el as HTMLDialogElement | undefined;
        })}
        @click=${(e: MouseEvent) => this._dismissOnBackdrop(e)}
        @close=${() => this.dispatchEvent(new CustomEvent("close", { bubbles: true, composed: true }))}
      >
        <h2 id="heading">${this.heading}</h2>
        <slot></slot>
        <div class="actions">
          <slot name="actions"></slot>
          <form method="dialog">
            <cozychat-button type="submit">${this.cancelLabel}</cozychat-button>
          </form>
        </div>
      </dialog>
    `;
  }
}
