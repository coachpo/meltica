'use client';
import { useEffect } from 'react';

// Rows reflow into several lines on small screens. Preserving a pixel
// offset can put an active control or the end of a ledger off screen.
export function useWorkspacePosition() {
  useEffect(() => {
    const root = document.documentElement;
    const work = document.getElementById('work')!;
    let endPadding = 0;
    let width = window.innerWidth;
    let address = location.href;

    let atEnd = false;
    let visible: HTMLElement | undefined;
    function remember() {
      // A scroll caused by the new layout can precede ResizeObserver.
      if (width !== window.innerWidth) return;
      address = location.href;
      const offset = root.scrollTop;
      atEnd = offset > 0 && offset + root.clientHeight >= root.scrollHeight - endPadding;
      visible = undefined;
      const cell = document.activeElement;
      if (!(cell instanceof HTMLElement) || !cell.matches('#work *') || cell.closest('dialog'))
        return;
      const box = cell.getBoundingClientRect();
      if (
        box.height &&
        box.top >= 0 &&
        box.bottom <= root.clientHeight &&
        cell.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2))
      )
        visible = cell;
    }
    const viewport = new ResizeObserver(() => {
      if (width !== window.innerWidth) {
        width = window.innerWidth;
        // Compare with the last rendered view, not a raw scroll offset:
        // native scroll anchoring itself can change that offset on resize.
        if (location.href === address && !document.querySelector('dialog[open]')) {
          if (atEnd) root.scrollTop = root.scrollHeight;
          if (visible && visible === document.activeElement)
            visible.scrollIntoView({ block: 'nearest', inline: 'nearest' });
        }
      }
      // The final control can be fully visible with bottom padding left to scroll.
      endPadding = Math.ceil(parseFloat(getComputedStyle(work).paddingBlockEnd));
      remember();
    });
    viewport.observe(document.body);
    window.addEventListener('scroll', remember, { passive: true });
    document.addEventListener('focusin', remember);
    return () => {
      viewport.disconnect();
      window.removeEventListener('scroll', remember);
      document.removeEventListener('focusin', remember);
    };
  }, []);
}
