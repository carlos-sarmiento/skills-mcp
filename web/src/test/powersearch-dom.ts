/**
 * What jsdom lacks for PowerSearch: ResizeObserver, the Popover API
 * (showPopover, hidePopover, :popover-open) and, for its editor, the
 * toggle event. Verified against 0.7.16: without them the field menu never
 * opens and the editor popover never reports itself open. The published
 * package ships no test files of its own, so these are the working set.
 */
import {afterAll, beforeAll, vi} from 'vitest';

export function installPowerSearchDom() {
  const originalMatches = HTMLElement.prototype.matches;
  const open = new WeakMap<HTMLElement, boolean>();
  const toggle = (el: HTMLElement, state: 'open' | 'closed') => {
    open.set(el, state === 'open');
    const event = new Event('toggle');
    Object.defineProperty(event, 'newState', {value: state});
    el.dispatchEvent(event);
  };
  beforeAll(() => {
    globalThis.ResizeObserver ??= class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;
    HTMLElement.prototype.showPopover = vi.fn(function (this: HTMLElement) {
      toggle(this, 'open');
    });
    HTMLElement.prototype.hidePopover = vi.fn(function (this: HTMLElement) {
      toggle(this, 'closed');
    });
    (HTMLElement.prototype as {matches: (s: string) => boolean}).matches = function (this: HTMLElement, selector: string) {
      return selector === ':popover-open' ? (open.get(this) ?? false) : originalMatches.call(this, selector);
    };
  });
  afterAll(() => {
    HTMLElement.prototype.matches = originalMatches;
  });
}
