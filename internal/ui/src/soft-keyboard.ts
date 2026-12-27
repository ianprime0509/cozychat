/**
 * Tells text fields whether the on-screen (soft) keyboard is open, so they can
 * decide what Enter means: insert a newline while the soft keyboard is up, and
 * submit otherwise. The soft keyboard is detected through the Visual Viewport
 * API — opening it shrinks the visual viewport below the tallest height it has
 * reached — which reads correctly on phones, tablets, and touchscreen laptops
 * alike, unlike coarse-pointer media queries that misjudge hybrid devices.
 */

/** Viewport shrinkage, in pixels, that counts as the soft keyboard being open. */
const KEYBOARD_THRESHOLD = 150;

/**
 * Tracks the soft keyboard from a sequence of visual-viewport heights. The
 * keyboard is open while the current height is more than {@link KEYBOARD_THRESHOLD}
 * below the baseline: the tallest height seen since the last reset.
 */
export class SoftKeyboardTracker {
  private baseline = 0;
  private pendingReset = true;

  /** Records a viewport height and reports whether the keyboard is open. */
  measure(height: number): boolean {
    if (this.pendingReset || height > this.baseline) {
      this.baseline = height;
      this.pendingReset = false;
    }
    return this.baseline - height > KEYBOARD_THRESHOLD;
  }

  /** Re-establishes the baseline at the next measurement, e.g. after a rotation. */
  reset(): void {
    this.pendingReset = true;
  }
}

let coarsePointer: MediaQueryList | null = null;

/** Whether the device's primary input is touch, where the soft keyboard is used. */
function touchPrimary(): boolean {
  coarsePointer ??= window.matchMedia("(pointer: coarse)");
  return coarsePointer.matches;
}

let tracker: SoftKeyboardTracker | null = null;

/** The shared tracker, wired to the viewport and orientation events on first use. */
function sharedTracker(): SoftKeyboardTracker {
  if (tracker) return tracker;
  tracker = new SoftKeyboardTracker();
  const viewport = window.visualViewport;
  if (viewport) {
    viewport.addEventListener("resize", () => tracker?.measure(viewport.height));
    window.addEventListener("orientationchange", () => tracker?.reset());
    tracker.measure(viewport.height);
  }
  return tracker;
}

// Establish the baseline before any keyboard can open, so the first Enter is read
// against the full-height viewport rather than a shrunk one.
if (typeof window !== "undefined" && window.visualViewport) sharedTracker();

/**
 * Whether the on-screen keyboard is open, in which case Enter should insert a
 * newline rather than submit. Always false where the Visual Viewport API is
 * unavailable or the primary input is not touch.
 */
export function softKeyboardOpen(): boolean {
  if (!window.visualViewport || !touchPrimary()) return false;
  return sharedTracker().measure(window.visualViewport.height);
}
