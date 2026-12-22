import { useEffect, useRef } from 'react';

/** What is open, newest last: only the newest answers Escape. */
const open: (() => void)[] = [];

function onKeyDown(event: KeyboardEvent): void {
  // A widget (the code editor) used the key, or a menu is open and closes itself.
  if (event.key !== 'Escape' || event.defaultPrevented || document.querySelector('[role="menu"]')) return;
  open[open.length - 1]?.();
}

/**
 * Calls onEscape when Escape is pressed while this dialog or tray is the
 * newest one open. A caller with changed fields does nothing then, so the
 * key never throws input away.
 */
export function useEscape(onEscape: () => void, active = true): void {
  const handler = useRef(onEscape);
  handler.current = onEscape;
  useEffect(() => {
    if (!active) return;
    const entry = () => handler.current();
    if (open.length === 0) window.addEventListener('keydown', onKeyDown);
    open.push(entry);
    return () => {
      open.splice(open.indexOf(entry), 1);
      if (open.length === 0) window.removeEventListener('keydown', onKeyDown);
    };
  }, [active]);
}
