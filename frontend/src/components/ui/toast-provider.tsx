'use client';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from 'react';
import { CircleCheck, Info, TriangleAlert, X } from 'lucide-react';
import type { Message, Presentation } from '@/lib/locale';
import { useLocale } from '@/components/providers/locale-provider';
import { Button } from './button';

export interface ToastOptions {
  title: Message;
  // Plain text is an opaque name or identifier, never a translation key.
  description?: string | ((ui: Presentation) => string);
  variant?: 'success' | 'destructive';
  duration?: number;
}
const ToastContext = createContext<{
  show: (notice: ToastOptions) => void;
  enterDialog: () => () => void;
} | null>(null);

export function useToast() {
  const controls = useContext(ToastContext);
  if (!controls) throw new Error('ToastProvider missing');
  return controls;
}

// Only the latest supplemental result belongs above the work surface.
// A modal owns its own errors. Do not cover it with a previous result or
// start a new result's reading timeout while its owner is still inert.
export function ToastProvider({ children }: { children: ReactNode }) {
  const [notice, setNotice] = useState<ToastOptions>();
  const [dialogs, count] = useState(0);
  const announcer = useRef<HTMLSpanElement>(null);
  const dismiss = useCallback(
    (current: ToastOptions) => setNotice((shown) => (shown === current ? undefined : shown)),
    [],
  );
  const enterDialog = useCallback(() => {
    setNotice(undefined);
    count((n) => n + 1);
    return () => count((n) => n - 1);
  }, []);
  const controls = useMemo(
    () => ({
      show: (item: ToastOptions) => setNotice(item),
      enterDialog,
    }),
    [enterDialog],
  );
  return (
    <ToastContext.Provider value={controls}>
      {children}
      <span className="sr-only" aria-live="polite" aria-atomic="true" ref={announcer} />
      {notice && dialogs === 0 && (
        <Notification notice={notice} dismiss={dismiss} announcer={announcer} />
      )}
    </ToastContext.Provider>
  );
}

function Notification({
  notice,
  dismiss,
  announcer,
}: {
  notice: ToastOptions;
  dismiss: (item: ToastOptions) => void;
  announcer: RefObject<HTMLSpanElement | null>;
}) {
  const ui = useLocale();
  const { t, locale } = ui;
  const title = t(notice.title);
  const description =
    typeof notice.description === 'function' ? notice.description(ui) : notice.description;
  const id = useId();
  const region = useRef<HTMLElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const previous = useRef<HTMLElement | null>(null);
  const [hovered, hover] = useState(false);
  const [focused, focus] = useState(false);

  useLayoutEffect(() => {
    const panel = region.current!;
    panel.showPopover?.();
    const root = document.documentElement;
    // Keep the document as the scroll root. The status strip can grow on a
    // locale change, with text zoom or when a different receipt replaces it.
    function uncoverFocus() {
      const current = document.activeElement;
      if (!(current instanceof HTMLElement) || !current.matches('#work *')) return;
      const bounds = current.getBoundingClientRect();
      const strip = panel.getBoundingClientRect();
      if (bounds.bottom > strip.top && bounds.top < strip.bottom && bounds.top >= 0)
        current.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }
    function reserve() {
      const size = Math.ceil(panel.getBoundingClientRect().height) + 'px';
      if (root.style.getPropertyValue('--notice-height') === size) return;
      const atEnd =
        root.scrollTop > 0 && root.scrollTop + root.clientHeight >= root.scrollHeight - 1;
      root.style.setProperty('--notice-height', size);
      if (atEnd) root.scrollTop = root.scrollHeight;
      uncoverFocus();
    }
    reserve();
    // Reserving room changes the document height. Let the current
    // resize delivery finish before notifying other observed regions.
    let frame = 0;
    const observer = new ResizeObserver(() => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(reserve);
    });
    observer.observe(panel);
    document.addEventListener('focusin', uncoverFocus);
    function shortcut(event: KeyboardEvent) {
      if (
        event.altKey &&
        !event.ctrlKey &&
        !event.metaKey &&
        !event.shiftKey &&
        event.code === 'KeyT'
      ) {
        event.preventDefault();
        button.current?.focus();
      }
    }
    document.addEventListener('keydown', shortcut);
    return () => {
      observer.disconnect();
      cancelAnimationFrame(frame);
      document.removeEventListener('focusin', uncoverFocus);
      document.removeEventListener('keydown', shortcut);
      root.style.removeProperty('--notice-height');
    };
  }, []);

  useEffect(() => {
    const fallback = announcer.current!;
    const frame = requestAnimationFrame(() => {
      const text = [title, description].filter(Boolean).join('. ');
      const doc = document as Document & { ariaNotify?: (text: string) => void };
      if (doc.ariaNotify) doc.ariaNotify(text);
      else fallback.textContent = text;
    });
    return () => {
      cancelAnimationFrame(frame);
      fallback.textContent = '';
    };
  }, [notice, announcer, title, description]);

  useEffect(() => {
    if (hovered || focused) return;
    const timeout = setTimeout(() => dismiss(notice), notice.duration ?? 5000);
    return () => clearTimeout(timeout);
  }, [notice, hovered, focused, dismiss, locale]);

  function close() {
    if (region.current?.contains(document.activeElement)) {
      const target = previous.current;
      if (target?.isConnected && !target.matches(':disabled')) target.focus();
      // A responsive layout can keep the original control mounted but
      // remove it from both the visual and keyboard navigation order.
      if (!target || document.activeElement !== target || target === document.body)
        document.getElementById('work')?.focus({ preventScroll: true });
    }
    dismiss(notice);
  }

  const Icon =
    notice.variant === 'success'
      ? CircleCheck
      : notice.variant === 'destructive'
        ? TriangleAlert
        : Info;
  return (
    <section
      role="region"
      aria-label={t('Notifications')}
      id={id}
      ref={region}
      popover="manual"
      className="notification"
      data-kind={notice.variant}
      onFocus={(event) => {
        if (
          event.relatedTarget instanceof HTMLElement &&
          !event.currentTarget.contains(event.relatedTarget)
        ) {
          previous.current = event.relatedTarget;
        }
        focus(true);
      }}
      onBlur={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget)) focus(false);
      }}
      onPointerEnter={(event) => {
        if (event.pointerType !== 'touch') hover(true);
      }}
      onPointerLeave={() => hover(false)}
      onKeyDown={(event) => {
        if (event.key === 'Escape') {
          event.preventDefault();
          close();
        }
      }}
    >
      <div className="notification-body">
        <div lang={locale}>
          <strong>
            <Icon aria-hidden />
            {title}
          </strong>
          {description && <p>{description}</p>}
        </div>
        <Button
          ref={button}
          variant="ghost"
          size="icon"
          aria-label={t('Close notification')}
          aria-keyshortcuts="Alt+T"
          title={t('Close notification') + ' (Alt+T)'}
          popoverTarget={id}
          popoverTargetAction="hide"
          onClick={close}
        >
          <X aria-hidden />
        </Button>
      </div>
    </section>
  );
}
