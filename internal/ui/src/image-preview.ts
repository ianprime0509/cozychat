import { LitElement, css, html, nothing } from "lit";
import { customElement, property } from "lit/decorators.js";

import { base } from "./styles.ts";
import "./button.ts";
import "@gyeonghokim/lucide-lit/icons/x";

/** Reads image files as data URLs, the format images are sent and stored as. */
export function readImageFiles(files: FileList): Promise<string[]> {
  return Promise.all(
    [...files].map(
      (file) =>
        new Promise<string>((resolve, reject) => {
          const reader = new FileReader();
          reader.onload = () => resolve(reader.result as string);
          reader.onerror = () => reject(reader.error);
          reader.readAsDataURL(file);
        }),
    ),
  );
}

/**
 * An image thumbnail: clicking it emits `view-image` carrying the URL of the
 * image for the viewer to show, and a removable preview additionally offers a
 * corner button emitting `remove-image`. Both events bubble and compose, so any
 * ancestor can listen for them.
 */
@customElement("cozychat-image-preview")
export class CozyChatImagePreview extends LitElement {
  static styles = [
    base,
    css`
      :host {
        position: relative;
        display: inline-block;
      }

      .thumbnail {
        display: block;
        inline-size: 6rem;
        block-size: 6rem;
        padding: 0;
        border: 1px solid var(--border);
        border-radius: 8px;
        background: var(--bg);
        overflow: hidden;
        cursor: zoom-in;
      }

      .thumbnail img {
        display: block;
        inline-size: 100%;
        block-size: 100%;
        object-fit: cover;
      }

      .remove {
        position: absolute;
        inset-block-start: -0.5rem;
        inset-inline-end: -0.5rem;
        background: var(--panel);
        border: 1px solid var(--border);
        border-radius: 999px;
      }
    `,
  ];

  /** The URL of the image to show as a thumbnail, which may be a preview of it. */
  @property()
  src = "";

  /**
   * The URL of the image for the viewer to show, defaulting to `src`: a
   * thumbnail is often a preview of a larger image.
   */
  @property()
  fullSrc = "";

  /** Whether the preview offers a button for removing the image. */
  @property({ type: Boolean, reflect: true })
  removable = false;

  private get _viewSrc(): string {
    return this.fullSrc || this.src;
  }

  private _emit(name: string, detail?: unknown): void {
    this.dispatchEvent(new CustomEvent(name, { detail, bubbles: true, composed: true }));
  }

  override render() {
    return html`
      <button
        class="thumbnail"
        aria-label="View image"
        @click=${() => this._emit("view-image", this._viewSrc)}
      >
        <img src=${this.src} alt="" />
      </button>
      ${
        this.removable
          ? html`
              <cozychat-button
                class="remove"
                appearance="icon"
                aria-label="Remove image"
                title="Remove image"
                @click=${() => this._emit("remove-image")}
              >
                <lucide-x size="14" aria-hidden="true"></lucide-x>
              </cozychat-button>
            `
          : nothing
      }
    `;
  }
}
