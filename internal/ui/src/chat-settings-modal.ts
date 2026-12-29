import { LitElement, css, html, nothing } from "lit";
import { customElement, property, state } from "lit/decorators.js";

import type { ModelInfo } from "./api.ts";
import { base } from "./styles.ts";
import "./button.ts";
import "./modal.ts";
import "@gyeonghokim/lucide-lit/icons/download";
import "@gyeonghokim/lucide-lit/icons/pencil";
import "@gyeonghokim/lucide-lit/icons/trash";
import "@gyeonghokim/lucide-lit/icons/wand-sparkles";

/**
 * The settings of a single chat: its title, the models it generates with,
 * exporting it, and deleting it. It keeps nothing but an in-progress title
 * edit, and reports every change as an event for the owner to apply.
 */
@customElement("cozychat-chat-settings-modal")
export class CozyChatChatSettingsModal extends LitElement {
  static styles = [
    base,
    css`
      .settings {
        display: grid;
        /* Constrain the column so the model selector's widest option cannot
           widen it past the dialog. */
        grid-template-columns: minmax(0, 1fr);
        gap: 1rem;
      }

      .setting {
        display: grid;
        grid-template-columns: minmax(0, 1fr);
        gap: 0.35rem;
        justify-items: start;
      }

      .setting-label {
        font-size: 0.8rem;
        color: var(--muted);
      }

      .title-row,
      .title-form {
        display: flex;
        align-items: center;
        gap: 0.5rem;
        inline-size: 100%;
      }

      .title {
        flex: 1;
        min-inline-size: 0;
        margin: 0;
        overflow-wrap: anywhere;
      }

      .title-form input {
        flex: 1;
        min-inline-size: 0;
        color: var(--text);
        background: var(--bg);
        border: 1px solid var(--border);
        border-radius: 8px;
        padding: 0.3em 0.5em;
      }

      .model-row {
        display: flex;
        align-items: center;
        gap: 0.5rem;
        inline-size: 100%;
      }

      .model-row select {
        flex: 1;
        min-inline-size: 0;
        color: var(--text);
        background: var(--bg);
        border: 1px solid var(--border);
        border-radius: 8px;
        padding: 0.3em 0.5em;
        /* Let the selector shrink below the width of its longest option, so a
           long model name cannot widen the dialog. */
        text-overflow: ellipsis;
      }

      .model-row select:disabled {
        color: var(--muted);
      }

      .checkbox-row {
        display: flex;
        align-items: center;
        gap: 0.5rem;
        inline-size: 100%;
        cursor: pointer;
      }

      .checkbox-row input[type="checkbox"] {
        inline-size: 1.1em;
        block-size: 1.1em;
        accent-color: var(--accent);
      }

      .checkbox-row input[type="checkbox"]:focus-visible {
        outline: 2px solid var(--accent);
        outline-offset: 2px;
      }

      .setting-description {
        margin: 0;
        font-size: 0.85rem;
        color: var(--muted);
      }

      [role="alert"] {
        font-size: 0.8rem;
        color: var(--muted);
      }
    `,
  ];

  /** The chat's title, empty until it has one. */
  @property()
  title = "";

  /** Whether the chat can be titled by the LLM right now. */
  @property({ type: Boolean, attribute: "can-generate-title" })
  canGenerateTitle = false;

  /** The models available from the configured API, for the model selector. */
  @property({ type: Array })
  models: ModelInfo[] = [];

  /** The model selected for the chat's generations, empty until one is selected. */
  @property()
  model = "";

  /** The image model selected for the chat's image generations, empty until one is selected. */
  @property({ attribute: "image-model" })
  imageModel = "";

  /** The error from loading the models or saving the model selection. */
  @property({ attribute: "model-error" })
  modelError = "";

  /** The error from saving the image model selection. */
  @property({ attribute: "image-model-error" })
  imageModelError = "";

  /** Whether the chat preserves reasoning across turns. */
  @property({ type: Boolean, attribute: "preserve-reasoning" })
  preserveReasoning = false;

  /** The error from saving the preserve-reasoning setting. */
  @property({ attribute: "preserve-reasoning-error" })
  preserveReasoningError = "";

  /** The title being edited, once the edit has started. */
  @state()
  private editing = false;

  @state()
  private draft = "";

  private _emit(name: string, detail?: unknown): void {
    this.dispatchEvent(new CustomEvent(name, { detail }));
  }

  private async _startEdit(): Promise<void> {
    this.draft = this.title;
    this.editing = true;
    await this.updateComplete;
    this.renderRoot.querySelector<HTMLInputElement>("#title-input")?.focus();
  }

  private _saveTitle(): void {
    this.editing = false;
    this._emit("set-title", this.draft.trim());
  }

  override render() {
    // A recorded model that the API no longer lists is still selectable.
    const modelIds = this.models.map((model) => model.id);
    const modelOptions =
      this.model && !modelIds.includes(this.model) ? [this.model, ...modelIds] : modelIds;

    const imageModelIds = this.models
      .filter((model) => model.supportsImageOutput)
      .map((model) => model.id);
    const imageModelOptions =
      this.imageModel && !imageModelIds.includes(this.imageModel)
        ? [this.imageModel, ...imageModelIds]
        : imageModelIds;

    return html`
      <cozychat-modal
        heading="Chat settings"
        cancel-label="Close"
        @close=${() => this._emit("close")}
      >
        <div class="settings">
          <div class="setting">
            <span class="setting-label" id="title-label">Title</span>
            ${
              this.editing
                ? html`
                    <form
                      class="title-form"
                      @submit=${(e: Event) => (e.preventDefault(), this._saveTitle())}
                    >
                      <input
                        id="title-input"
                        aria-labelledby="title-label"
                        .value=${this.draft}
                        @input=${(e: Event) => (this.draft = (e.target as HTMLInputElement).value)}
                      />
                      <cozychat-button appearance="primary" type="submit">Save</cozychat-button>
                      <cozychat-button @click=${() => (this.editing = false)}>
                        Cancel
                      </cozychat-button>
                    </form>
                  `
                : html`
                    <div class="title-row">
                      <p class="title" aria-labelledby="title-label">${this.title || "Untitled"}</p>
                      <cozychat-button
                        appearance="icon"
                        aria-label="Edit title"
                        title="Edit title"
                        @click=${() => void this._startEdit()}
                      >
                        <lucide-pencil size="18" aria-hidden="true"></lucide-pencil>
                      </cozychat-button>
                      <cozychat-button
                        appearance="icon"
                        aria-label="Generate a title"
                        title=${
                          this.canGenerateTitle
                            ? "Generate a title"
                            : "The chat must end with an assistant message to generate a title."
                        }
                        ?disabled=${!this.canGenerateTitle}
                        @click=${() => this._emit("generate-title")}
                      >
                        <lucide-wand-sparkles size="18" aria-hidden="true"></lucide-wand-sparkles>
                      </cozychat-button>
                    </div>
                  `
            }
          </div>
          <div class="setting">
            <label class="setting-label" for="model-select">Model</label>
            <div class="model-row">
              <select
                id="model-select"
                ?disabled=${this.models.length === 0}
                @change=${(e: Event) =>
                  this._emit("set-model", (e.target as HTMLSelectElement).value)}
              >
                ${
                  this.model
                    ? nothing
                    : html`<option value="" disabled selected>Select a model…</option>`
                }
                ${modelOptions.map(
                  (model) =>
                    html`<option value=${model} ?selected=${model === this.model}>
                      ${model}
                    </option>`,
                )}
              </select>
              ${this.modelError ? html`<span role="alert">${this.modelError}</span>` : nothing}
            </div>
          </div>
          <div class="setting">
            <label class="checkbox-row" for="preserve-reasoning">
              <input
                id="preserve-reasoning"
                type="checkbox"
                .checked=${this.preserveReasoning}
                @change=${(e: Event) =>
                  this._emit("set-preserve-reasoning", (e.target as HTMLInputElement).checked)}
              />
              <span>Preserve reasoning</span>
            </label>
            <p class="setting-description">
              Send previous reasoning back to the model on later turns.
            </p>
            ${
              this.preserveReasoningError
                ? html`<span role="alert">${this.preserveReasoningError}</span>`
                : nothing
            }
          </div>
          <div class="setting">
            <label class="setting-label" for="image-model-select">Image model</label>
            <div class="model-row">
              <select
                id="image-model-select"
                ?disabled=${imageModelIds.length === 0}
                @change=${(e: Event) =>
                  this._emit("set-image-model", (e.target as HTMLSelectElement).value)}
              >
                ${
                  this.imageModel
                    ? nothing
                    : html`<option value="" disabled selected>Select an image model…</option>`
                }
                ${imageModelOptions.map(
                  (model) =>
                    html`<option value=${model} ?selected=${model === this.imageModel}>
                      ${model}
                    </option>`,
                )}
              </select>
              ${
                this.imageModelError
                  ? html`<span role="alert">${this.imageModelError}</span>`
                  : nothing
              }
            </div>
          </div>
          <div class="setting">
            <cozychat-button @click=${() => this._emit("export-chat")}>
              <lucide-download size="18" aria-hidden="true"></lucide-download>
              Export chat
            </cozychat-button>
          </div>
          <div class="setting">
            <cozychat-button @click=${() => this._emit("delete-chat")}>
              <lucide-trash size="18" aria-hidden="true"></lucide-trash>
              Delete chat
            </cozychat-button>
          </div>
        </div>
      </cozychat-modal>
    `;
  }
}
