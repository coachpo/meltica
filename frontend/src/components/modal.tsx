'use client';
import { useLocale } from '@/components/providers/locale-provider';

import { useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { X } from 'lucide-react';
import { useLeaveWarning } from '@/lib/hooks/use-leave-warning';
import { useHydrated } from '@/lib/hooks/use-hydrated';
import { useToast } from './ui/toast-provider';
import { Button } from './ui/button';

interface ModalProps {
  title: string;
  description?: ReactNode;
  children: ReactNode;
  size?: 'compact' | 'default' | 'wide' | 'menu' | 'inspector';
  footer?: ReactNode | ((dismiss: () => void) => ReactNode);
  busy?: boolean;
  submitting?: boolean;
  dirty?: boolean;
  onClose: () => void;
}

// Mount while open. Native modal stacking keeps the page (and a parent
// editor during a confirmation) inert and returns focus on close.
export function Modal({
  title,
  description,
  children,
  size = 'default',
  footer,
  busy,
  submitting = busy,
  dirty,
  onClose,
}: ModalProps) {
  const { t } = useLocale();

  const ready = useHydrated();
  const { enterDialog } = useToast();
  const ref = useRef<HTMLDialogElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const close = useRef<HTMLButtonElement>(null);
  const notified = useRef(false);
  const focus = useRef<{ target: HTMLElement; displaced: boolean } | null>(null);
  const body = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const [scrollable, setScrollable] = useState(false);
  const titleId = useId();
  const descriptionId = useId();
  const [discarding, setDiscarding] = useState(false);

  useLayoutEffect(() => {
    // When opened by a direct link, wait for the focus target to be
    // interactive before asking the browser to choose initial focus.
    if (!ready) return;
    const el = ref.current!;
    const opener = document.activeElement;
    const openedWidth = window.innerWidth;
    const region = opener?.closest<HTMLElement>('section[tabindex="-1"], main[tabindex="-1"]');
    (el.querySelector('[data-autofocus]') ?? close.current)?.setAttribute('autofocus', '');
    el.showModal();
    const leave = enterDialog();
    return () => {
      el.close();
      leave();
      // Dismissing an editor and its discard prompt in one commit can
      // leave the opener inert until both native dialogs have closed.
      queueMicrotask(() => {
        if (el.isConnected) return;
        if (opener instanceof HTMLElement && opener.isConnected && opener !== document.body) {
          if (document.activeElement === document.body) opener.focus({ preventScroll: true });
          // Native close restores focus but not the new row position
          // when a wide table became a narrow list during the review.
          if (
            window.innerWidth !== openedWidth &&
            document.activeElement === opener &&
            opener.matches('#work *') &&
            !document.querySelector('dialog:modal')
          )
            opener.scrollIntoView({ block: 'nearest', inline: 'nearest' });
        }
        // The task or access prompt may no longer exist. Stay at its
        // reading position rather than focusing the opposite command.
        if (document.activeElement !== document.body || document.querySelector('dialog:modal'))
          return;
        const target = region?.isConnected ? region : document.getElementById('work');
        target?.focus({ preventScroll: true });
      });
    };
  }, [enterDialog, ready]);

  // Async preflight disables its trigger before the native dialog can
  // remember it. A retry button may also disappear with the error. Repair
  // only displaced focus; never move it away from a new selection.
  useLayoutEffect(() => {
    const dialog = ref.current;
    const saved = focus.current;
    if (!dialog?.open || !saved) return;
    const missing = !dialog.contains(saved.target) || saved.target.matches(':disabled');
    if (missing) saved.displaced = true;
    if (!saved.displaced || busy || document.activeElement !== document.body) return;
    saved.displaced = false;
    if (!missing) saved.target.focus({ preventScroll: true });
    if (document.activeElement === document.body) heading.current?.focus();
  });

  // Read-only ledgers may have no focusable control inside the scroll
  // area. Watch content as well as viewport: either can change while open.
  useLayoutEffect(() => {
    const area = body.current!;
    const observer = new ResizeObserver(() => {
      setScrollable(
        area.scrollHeight > area.clientHeight && getComputedStyle(area).overflowY === 'auto',
      );
    });
    observer.observe(area);
    observer.observe(content.current!);
    return () => observer.disconnect();
  }, []);

  const unguarded = useLeaveWarning(
    !!dirty,
    !!submitting,
    t('Leave “{name}”? Unsaved edits may be lost.', { name: title }) +
      '\n\n' +
      t('If you stay, use the editor’s Close button to leave. Using Back again may skip a page.'),
  );

  function keepEditing() {
    setDiscarding(false);
    const el = ref.current;
    if (el && !el.open) el.showModal();
  }

  function dismiss() {
    if (busy) return;
    if (dirty) setDiscarding(true);
    else onClose();
  }

  return (
    <>
      <dialog
        ref={ref}
        className="modal"
        data-size={size}
        aria-labelledby={titleId}
        aria-describedby={description ? descriptionId : undefined}
        closedby={busy ? 'none' : dirty ? 'closerequest' : 'any'}
        onFocusCapture={(event) => {
          if (event.target.closest('dialog') === event.currentTarget)
            focus.current = { target: event.target, displaced: false };
        }}
        onCancel={(event) => {
          if (event.target !== event.currentTarget) return;
          // Release a clean review before focus returns to its trigger.
          // The queued native close event may follow another Enter.
          if (!busy && !dirty) {
            notified.current = true;
            onClose();
            return;
          }
          // A repeated platform request can be non-cancelable. Closing the
          // editor is not consent to discard: ask in onClose in that case.
          if (event.cancelable) {
            event.preventDefault();
            dismiss();
          }
        }}
        onClose={(event) => {
          const el = event.currentTarget;
          if (event.target !== el || el.open || !el.isConnected) return;
          // URL-backed dialogs can remain mounted while the route changes.
          if (notified.current) return;
          if (busy) el.showModal();
          else dismiss();
        }}
        onClick={(event) => {
          // Backdrop fallback for engines without closedby="any".
          if (
            busy ||
            dirty ||
            'closedBy' in HTMLDialogElement.prototype ||
            event.target !== event.currentTarget
          )
            return;
          const el = event.currentTarget;
          const { left, right, top, bottom } = el.getBoundingClientRect();
          if (
            event.clientX < left ||
            event.clientX > right ||
            event.clientY < top ||
            event.clientY > bottom
          )
            el.close();
        }}
      >
        <header className="modal-head">
          <h1 ref={heading} tabIndex={-1} id={titleId}>
            {title}
          </h1>
          <Button
            ref={close}
            size="icon"
            variant="ghost"
            onClick={dismiss}
            aria-label={t('Close dialog')}
            disabled={busy}
          >
            <X aria-hidden />
          </Button>
        </header>
        <div
          ref={body}
          className="modal-body"
          aria-busy={busy}
          role={scrollable ? 'region' : undefined}
          aria-labelledby={scrollable ? titleId : undefined}
          tabIndex={scrollable ? 0 : undefined}
        >
          <div className="stack" ref={content}>
            {description && (
              <div id={descriptionId} className="measure">
                {description}
              </div>
            )}
            {children}
            {unguarded && (
              <p className="hint" role="status">
                {t('Browser Back may lose unsaved edits. Use Cancel to review them first.')}
              </p>
            )}
          </div>
        </div>
        {footer && (
          <footer className="modal-actions">
            {typeof footer === 'function' ? footer(dismiss) : footer}
          </footer>
        )}
      </dialog>
      {discarding && (
        <Modal
          title={t('Unsaved changes')}
          size="compact"
          description={t('Discard your changes to “{name}”?', { name: title })}
          onClose={keepEditing}
          footer={
            <>
              <Button data-autofocus variant="outline" onClick={keepEditing}>
                {t('Keep editing')}
              </Button>
              <Button variant="destructive" onClick={onClose}>
                {t('Discard changes')}
              </Button>
            </>
          }
        >
          <p className="hint">
            {t('Discarding this draft does not undo a change already sent to the gateway.')}
          </p>
        </Modal>
      )}
    </>
  );
}
