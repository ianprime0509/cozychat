import { css } from "lit";

/**
 * Styles shared by every component's shadow root: box sizing, inherited fonts on
 * the form controls each component renders, and focus rings. Design tokens live on
 * the document root in index.css, where the document's own elements can reach them
 * too, and inherit into every shadow root from there.
 */
export const base = css`
  :host,
  *,
  ::slotted(*) {
    box-sizing: border-box;
  }

  button,
  textarea,
  select {
    font: inherit;
  }

  button:focus-visible,
  a:focus-visible,
  textarea:focus-visible,
  select:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }

  @media (prefers-reduced-motion: no-preference) {
    button,
    textarea,
    select {
      transition:
        background-color var(--dur-fast) var(--ease),
        border-color var(--dur-fast) var(--ease),
        color var(--dur-fast) var(--ease),
        opacity var(--dur-fast) var(--ease);
    }
  }
`;

/** Thin scrollbars, for the shadow roots of components that scroll. */
export const scrollbar = css`
  :host,
  * {
    scrollbar-width: thin;
    scrollbar-color: var(--border) transparent;
  }
`;
