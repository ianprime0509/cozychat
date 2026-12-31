import { LitElement, css, html, nothing } from "lit";
import { customElement, property, state } from "lit/decorators.js";
import { unsafeCSS } from "lit";
import { unsafeHTML } from "lit/directives/unsafe-html.js";
import katexCss from "katex/dist/katex.min.css?inline";

import { imageURL, imageDataURL } from "./api.ts";
import type { Annotation, Chat, ChatNode, ImageMode } from "./api.ts";
import { displaySiblings } from "./tree.ts";
import { renderMarkdown } from "./markdown.ts";
import { base } from "./styles.ts";
import { readImageFiles } from "./image-preview.ts";
import { softKeyboardOpen } from "./soft-keyboard.ts";
import "./button.ts";
import "@gyeonghokim/lucide-lit/icons/image";
import "@gyeonghokim/lucide-lit/icons/image-plus";
import "@gyeonghokim/lucide-lit/icons/pencil";
import "@gyeonghokim/lucide-lit/icons/trash";
import "@gyeonghokim/lucide-lit/icons/x";
import "@gyeonghokim/lucide-lit/icons/refresh-cw";
import "@gyeonghokim/lucide-lit/icons/arrow-left";
import "@gyeonghokim/lucide-lit/icons/arrow-right";

/**
 * A single message in the conversation view: rendered Markdown (plain text
 * while editing), attached images, annotations such as the illustration of a
 * message, the model's thinking, tool calls, and tool output in collapsible
 * disclosures, the
 * action bar (edit, delete, regenerate, sibling navigation), and a streaming
 * indicator for pending responses.
 */
@customElement("cozychat-message")
export class CozyChatMessage extends LitElement {
  static styles = [
    base,
    unsafeCSS(katexCss),
    css`
      .math-display {
        overflow-x: auto;
      }

      :host {
        display: block;
        background: var(--panel);
        border: 1px solid var(--border);
        border-radius: 10px;
        padding: 0.9rem 1.1rem;
        box-shadow: 0 1px 3px var(--shadow);
      }

      .role {
        margin: 0 0 0.4rem;
        font-size: 0.8rem;
        font-weight: 600;
        text-transform: uppercase;
        letter-spacing: 0.05em;
        color: var(--muted);
      }

      .message-user .role {
        color: var(--accent);
      }

      .message-content {
        overflow-wrap: break-word;
      }

      .message-content > :first-child {
        margin-block-start: 0;
      }

      .message-content > :last-child {
        margin-block-end: 0;
      }

      .message-content pre {
        background: var(--bg);
        border: 1px solid var(--border);
        border-radius: 8px;
        padding: 0.6em 0.8em;
        overflow-x: auto;
      }

      .message-content code {
        font-family: ui-monospace, "JetBrains Mono", "Cascadia Code", monospace;
      }

      .message-content pre code {
        display: block;
      }

      .message-content blockquote {
        border-inline-start: 3px solid var(--accent);
        margin-inline-start: 0;
        padding-inline-start: 0.8em;
        color: var(--muted);
      }

      .message-content a {
        color: var(--accent);
      }

      .message-content details.thinking:not(:last-child),
      .message-content details.tool-output:not(:last-child) {
        margin-block-end: 0.8rem;
      }

      .message-content details.thinking > summary,
      .message-content details.tool-output > summary {
        cursor: pointer;
        font-size: 0.8rem;
        font-weight: 600;
        text-transform: uppercase;
        letter-spacing: 0.05em;
        color: var(--muted);
      }

      .message-content details.thinking > summary:focus-visible,
      .message-content details.tool-output > summary:focus-visible {
        outline: 2px solid var(--accent);
        outline-offset: 2px;
      }

      .message-content details.thinking[open] > summary,
      .message-content details.tool-output[open] > summary {
        margin-block-end: 0.4rem;
      }

      .message-content details.thinking > .thinking-content {
        border-inline-start: 3px solid var(--border);
        padding-inline-start: 0.9em;
        color: var(--muted);
        font-style: italic;
      }

      .message-content details.thinking > .thinking-content > :first-child {
        margin-block-start: 0;
      }

      .message-content details.thinking > .thinking-content > :last-child {
        margin-block-end: 0;
      }

      .message-content details.tool-output > .tool-output-content > :first-child {
        margin-block-start: 0;
      }

      .message-content details.tool-output > .tool-output-content > :last-child {
        margin-block-end: 0;
      }

      .streaming-cursor {
        display: inline-block;
        width: 0.6em;
        height: 1em;
        margin-inline-start: 2px;
        vertical-align: -0.15em;
        background: var(--accent);
      }

      .actions {
        display: flex;
        align-items: center;
        gap: 0.25rem;
        margin-block-start: 0.6rem;
        flex-wrap: wrap;
      }

      .sibling-nav {
        display: inline-flex;
        align-items: center;
        gap: 0.25rem;
        margin-inline-start: auto;
      }

      .sibling-index {
        font-size: 0.85rem;
        color: var(--muted);
        min-width: 3ch;
        text-align: center;
        font-variant-numeric: tabular-nums;
      }

      .edit-area {
        display: grid;
        gap: 0.5rem;
      }

      .edit-area textarea {
        width: 100%;
      }

      .edit-images,
      .message-images,
      .message-annotations {
        display: flex;
        flex-wrap: wrap;
        gap: 0.75rem;
        list-style: none;
        margin: 0;
        padding: 0.25rem;
      }

      .message-images,
      .message-annotations {
        margin-block-start: 0.6rem;
      }

      .message-annotations li {
        position: relative;
      }

      /* Matches the corner button of a removable image preview. */
      .annotation-delete {
        position: absolute;
        inset-block-start: -0.5rem;
        inset-inline-end: -0.5rem;
        background: var(--panel);
        border: 1px solid var(--border);
        border-radius: 999px;
      }

      /* Stands in for an annotation whose image is still being generated. */
      .pending-annotation {
        display: grid;
        place-items: center;
        inline-size: 6rem;
        block-size: 6rem;
        border: 1px dashed var(--border);
        border-radius: 8px;
        color: var(--muted);
      }

      .visually-hidden {
        position: absolute;
        width: 1px;
        height: 1px;
        margin: -1px;
        padding: 0;
        overflow: hidden;
        clip-path: inset(50%);
        white-space: nowrap;
      }

      @media (prefers-reduced-motion: no-preference) {
        :host {
          animation: message-in var(--dur) var(--ease) both;
        }

        .streaming-cursor {
          animation: blink 1s steps(2, start) infinite;
        }

        .pending-annotation {
          animation: pulse 1.5s var(--ease) infinite;
        }
      }

      @keyframes pulse {
        50% {
          opacity: 0.35;
        }
      }

      @keyframes message-in {
        from {
          opacity: 0;
          transform: translateY(0.4rem);
        }
      }

      @keyframes blink {
        to {
          visibility: hidden;
        }
      }
    `,
  ];

  @property({ type: Object })
  node!: ChatNode;

  @property({ type: Object })
  chat!: Chat;

  /** The annotations attached to this message, such as its illustration. */
  @property({ type: Array })
  annotations: Annotation[] = [];

  /** Whether the selected model accepts image input, enabling image editing. */
  @property({ type: Boolean, attribute: "supports-images" })
  supportsImages = false;

  @state()
  editing = false;

  @state()
  draft = "";

  /** The images of the message being edited, pending confirmation. */
  @state()
  draftImages: string[] = [];

  /** The images the message being edited started with, for detecting changes. */
  private editImages: string[] = [];

  private get _siblings(): ChatNode[] {
    return displaySiblings(this.chat, this.node);
  }

  private get _thinkingLive(): boolean {
    return this.node.pending === true && !this.node.content;
  }

  private _emit(name: string, detail?: unknown): void {
    this.dispatchEvent(new CustomEvent(name, { detail, bubbles: true, composed: true }));
  }

  /** The URL of an image of the message or of an annotation, in the given mode. */
  private _imageURL(owner: { id: string }, ref: string, mode: ImageMode = "full"): string {
    return imageURL(this.chat.id, owner.id, ref, mode);
  }

  private async _startEdit(): Promise<void> {
    this.draft = this.node.content;
    this.editing = true;
    // An edit starts from the images themselves: the API reports them as
    // references, and takes their data back.
    this.editImages = await Promise.all(
      (this.node.images ?? []).map((ref) => imageDataURL(this.chat.id, this.node.id, ref)),
    );
    this.draftImages = [...this.editImages];
  }

  /** Whether the message being edited is a user message the model can take images for. */
  private get _editsImages(): boolean {
    return this.node.type === "user" && this.supportsImages;
  }

  private async _attachImages(e: Event): Promise<void> {
    const input = e.target as HTMLInputElement;
    if (!input.files?.length) return;
    this.draftImages = [...this.draftImages, ...(await readImageFiles(input.files))];
    input.value = "";
  }

  private _confirmEdit(): void {
    this.editing = false;
    const imagesChanged = JSON.stringify(this.draftImages) !== JSON.stringify(this.editImages);
    if (this.draft !== this.node.content || imagesChanged) {
      this._emit("edit-message", {
        id: this.node.id,
        content: this.draft,
        images: this.draftImages,
      });
    }
  }

  /** Clears drafted images when the selected model stops taking image input. */
  override willUpdate(changed: Map<string, unknown>): void {
    if (changed.has("supportsImages") && !this.supportsImages && this.draftImages.length)
      this.draftImages = [];
  }

  /**
   * Renders one annotation: an image preview once generated, a placeholder while
   * pending, and a button for deleting it either way.
   */
  private _renderAnnotation(annotation: Annotation) {
    if (annotation.type !== "image") return nothing;
    return html`
      <li>
        ${
          annotation.pending
            ? html`
                <span
                  class="pending-annotation"
                  role="img"
                  aria-label="Illustration being generated"
                >
                  <lucide-image size="24" aria-hidden="true"></lucide-image>
                </span>
              `
            : html`
                <cozychat-image-preview
                  .src=${this._imageURL(annotation, annotation.content, "preview")}
                  .fullSrc=${this._imageURL(annotation, annotation.content)}
                ></cozychat-image-preview>
              `
        }
        <cozychat-button
          class="annotation-delete"
          appearance="icon"
          aria-label="Delete illustration"
          title="Delete illustration"
          @click=${() => this._emit("delete-annotation", annotation.id)}
        >
          <lucide-x size="14" aria-hidden="true"></lucide-x>
        </cozychat-button>
      </li>
    `;
  }

  private _navigateSibling(delta: number): void {
    const siblings = this._siblings;
    const idx = siblings.findIndex((n) => n.id === this.node.id);
    const target = siblings[idx + delta];
    if (target) this._emit("select-sibling", target.id);
  }

  override render() {
    const siblings = this._siblings;
    const siblingIndex = siblings.findIndex((n) => n.id === this.node.id);
    const isRoot = !this.node.parent;

    return html`
      <article class="message message-${this.node.type}">
        <p class="role">${this.node.type === "tool" ? this.node.toolName : this.node.type}</p>
        ${
          this.editing
            ? html`
                <div class="edit-area">
                  <textarea
                    rows="6"
                    aria-label="Message content"
                    .value=${this.draft}
                    @input=${(e: Event) => (this.draft = (e.target as HTMLTextAreaElement).value)}
                    @keydown=${(e: KeyboardEvent) => {
                      // With the soft keyboard up, Enter types a newline; Save commits.
                      if (e.key === "Enter" && !e.shiftKey && !softKeyboardOpen()) {
                        e.preventDefault();
                        this._confirmEdit();
                      }
                    }}
                  ></textarea>
                  ${
                    this._editsImages
                      ? html`
                          ${
                            this.draftImages.length
                              ? html`
                                  <ul class="edit-images" role="list" aria-label="Attached images">
                                    ${this.draftImages.map(
                                      (src, index) => html`
                                        <li>
                                          <cozychat-image-preview
                                            .src=${src}
                                            removable
                                            @remove-image=${() =>
                                              (this.draftImages = this.draftImages.filter(
                                                (_, i) => i !== index,
                                              ))}
                                          ></cozychat-image-preview>
                                        </li>
                                      `,
                                    )}
                                  </ul>
                                `
                              : ""
                          }
                          <div>
                            <cozychat-button
                              appearance="icon"
                              aria-label="Attach image"
                              title="Attach image"
                              @click=${() =>
                                this.renderRoot
                                  .querySelector<HTMLInputElement>("input[type=file]")
                                  ?.click()}
                            >
                              <lucide-image-plus size="18" aria-hidden="true"></lucide-image-plus>
                            </cozychat-button>
                            <input
                              class="visually-hidden"
                              type="file"
                              accept="image/*"
                              multiple
                              tabindex="-1"
                              @change=${(e: Event) => void this._attachImages(e)}
                            />
                          </div>
                        `
                      : ""
                  }
                  <div class="actions">
                    <cozychat-button appearance="primary" @click=${() => this._confirmEdit()}>
                      Confirm
                    </cozychat-button>
                    <cozychat-button @click=${() => (this.editing = false)}>Cancel</cozychat-button>
                  </div>
                </div>
              `
            : html`
                <div class="message-content">
                  ${
                    this.node.type === "assistant" && this.node.thinking
                      ? html`
                          <details class="thinking">
                            <summary>Thinking</summary>
                            <div class="thinking-content">
                              ${unsafeHTML(renderMarkdown(this.node.thinking))}
                              ${
                                this._thinkingLive
                                  ? html`<span
                                      class="streaming-cursor"
                                      aria-label="Streaming"
                                    ></span>`
                                  : ""
                              }
                            </div>
                          </details>
                        `
                      : ""
                  }
                  ${
                    this.node.type === "tool" && this.node.content
                      ? html`
                          <details class="tool-output">
                            <summary>Output</summary>
                            <div class="tool-output-content">
                              ${unsafeHTML(renderMarkdown(this.node.content))}
                            </div>
                          </details>
                        `
                      : unsafeHTML(renderMarkdown(this.node.content))
                  }
                  ${this.node.toolCalls?.map(
                    (call) => html`
                      <details class="thinking">
                        <summary>${call.name}</summary>
                        <pre><code>${JSON.stringify(call.input, null, 2)}</code></pre>
                      </details>
                    `,
                  )}
                  ${this.node.pending ? html`<span class="streaming-cursor" aria-label="Streaming"></span>` : ""}
                </div>
                ${
                  this.node.images?.length
                    ? html`
                        <ul class="message-images" role="list" aria-label="Attached images">
                          ${this.node.images.map(
                            (ref) => html`
                              <li>
                                <cozychat-image-preview
                                  .src=${this._imageURL(this.node, ref, "preview")}
                                  .fullSrc=${this._imageURL(this.node, ref)}
                                ></cozychat-image-preview>
                              </li>
                            `,
                          )}
                        </ul>
                      `
                    : ""
                }
                ${
                  this.annotations.length
                    ? html`
                        <ul class="message-annotations" role="list" aria-label="Annotations">
                          ${this.annotations.map((annotation) => this._renderAnnotation(annotation))}
                        </ul>
                      `
                    : ""
                }
              `
        }
        <div class="actions" aria-label="Message actions">
          ${
            !isRoot && !this.editing
              ? html`
                  ${
                    this.node.type !== "tool"
                      ? html`
                          <cozychat-button
                            appearance="icon"
                            aria-label="Edit"
                            title="Edit"
                            @click=${() => void this._startEdit()}
                          >
                            <lucide-pencil size="18" aria-hidden="true"></lucide-pencil>
                          </cozychat-button>
                        `
                      : ""
                  }
                  <cozychat-button
                    appearance="icon"
                    aria-label="Delete"
                    title="Delete"
                    @click=${() => this._emit("delete-message", this.node.id)}
                  >
                    <lucide-trash size="18" aria-hidden="true"></lucide-trash>
                  </cozychat-button>
                `
              : ""
          }
          ${
            this.node.type === "assistant" && !this.node.pending && !this.editing
              ? html`
                  <cozychat-button
                    appearance="icon"
                    aria-label="Regenerate"
                    title="Regenerate"
                    @click=${() => this._emit("regenerate-message", this.node.id)}
                  >
                    <lucide-refresh-cw size="18" aria-hidden="true"></lucide-refresh-cw>
                  </cozychat-button>
                  <cozychat-button
                    appearance="icon"
                    aria-label="Illustrate"
                    title="Illustrate"
                    @click=${() => this._emit("illustrate-message", this.node.id)}
                  >
                    <lucide-image size="18" aria-hidden="true"></lucide-image>
                  </cozychat-button>
                `
              : ""
          }
          ${
            siblings.length > 1
              ? html`
                  <span class="sibling-nav">
                    <cozychat-button
                      appearance="icon"
                      aria-label="Previous sibling"
                      ?disabled=${siblingIndex <= 0}
                      @click=${() => this._navigateSibling(-1)}
                    >
                      <lucide-arrow-left size="18" aria-hidden="true"></lucide-arrow-left>
                    </cozychat-button>
                    <span class="sibling-index">${siblingIndex + 1}/${siblings.length}</span>
                    <cozychat-button
                      appearance="icon"
                      aria-label="Next sibling"
                      ?disabled=${siblingIndex >= siblings.length - 1}
                      @click=${() => this._navigateSibling(1)}
                    >
                      <lucide-arrow-right size="18" aria-hidden="true"></lucide-arrow-right>
                    </cozychat-button>
                  </span>
                `
              : ""
          }
        </div>
      </article>
    `;
  }
}
