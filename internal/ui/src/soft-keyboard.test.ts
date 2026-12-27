import { afterEach, describe, expect, it, vi } from "vite-plus/test";

import { SoftKeyboardTracker } from "./soft-keyboard.ts";

describe("SoftKeyboardTracker", () => {
  it("reports closed on the first measurement, establishing the baseline", () => {
    const tracker = new SoftKeyboardTracker();
    expect(tracker.measure(800)).toBe(false);
  });

  it("reports open once the viewport shrinks past the threshold", () => {
    const tracker = new SoftKeyboardTracker();
    tracker.measure(800);
    expect(tracker.measure(500)).toBe(true);
  });

  it("stays closed for shrinkage below the threshold, such as the address bar", () => {
    const tracker = new SoftKeyboardTracker();
    tracker.measure(800);
    expect(tracker.measure(700)).toBe(false);
  });

  it("reports closed again when the viewport returns to the baseline", () => {
    const tracker = new SoftKeyboardTracker();
    tracker.measure(800);
    expect(tracker.measure(500)).toBe(true);
    expect(tracker.measure(800)).toBe(false);
  });

  it("raises the baseline to the tallest height seen", () => {
    const tracker = new SoftKeyboardTracker();
    tracker.measure(800);
    expect(tracker.measure(900)).toBe(false);
    expect(tracker.measure(600)).toBe(true);
  });

  it("re-establishes the baseline after a reset, as after a rotation", () => {
    const tracker = new SoftKeyboardTracker();
    tracker.measure(800);
    tracker.reset();
    expect(tracker.measure(500)).toBe(false);
  });
});

describe("softKeyboardOpen", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.resetModules();
  });

  /** Stubs a window with a visual viewport and pointer media query, then loads a fresh module. */
  async function loadWith(options: { height: number; coarse: boolean; viewport?: boolean }) {
    const viewport = {
      height: options.height,
      addEventListener: () => {},
      removeEventListener: () => {},
    };
    vi.stubGlobal("window", {
      visualViewport: options.viewport === false ? undefined : viewport,
      matchMedia: (query: string) => ({
        matches: query === "(pointer: coarse)" && options.coarse,
      }),
      addEventListener: () => {},
    });
    vi.resetModules();
    const module = await import("./soft-keyboard.ts");
    return { module, viewport };
  }

  it("is false without the Visual Viewport API", async () => {
    const { module } = await loadWith({ height: 800, coarse: true, viewport: false });
    expect(module.softKeyboardOpen()).toBe(false);
  });

  it("is false when the primary pointer is not touch, however the viewport shrinks", async () => {
    const { module, viewport } = await loadWith({ height: 800, coarse: false });
    viewport.height = 500;
    expect(module.softKeyboardOpen()).toBe(false);
  });

  it("is false while a touch viewport is at its baseline", async () => {
    const { module } = await loadWith({ height: 800, coarse: true });
    expect(module.softKeyboardOpen()).toBe(false);
  });

  it("is true when the soft keyboard shrinks a touch viewport", async () => {
    const { module, viewport } = await loadWith({ height: 800, coarse: true });
    expect(module.softKeyboardOpen()).toBe(false);
    viewport.height = 500;
    expect(module.softKeyboardOpen()).toBe(true);
  });
});
