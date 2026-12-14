'use client';
import { useHydrated } from '@/lib/hooks/use-hydrated';

import { useId, useRef, useState, type ReactNode } from 'react';
import { ArrowUp, ChevronLeft, ChevronRight, ChevronsLeft } from 'lucide-react';
import { useLocale } from './providers/locale-provider';
import { Button } from './ui/button';
import { Label } from './ui/label';

// Some endpoints expose only the current window and a look-ahead bit.
// A missing response is neither an empty page nor evidence of another page.
type Result = { total: number } | { count: number; more: boolean };
type Props = {
  label: string;
  result: Result | undefined;
  offset: number;
  limit: number;
  onChange: (offset: number, limit: number) => void;
  pending?: boolean;
  options?: readonly number[];
  showRange?: boolean;
  children?: ReactNode;
};

const defaultSizes = [10, 25, 50, 100];

export function Pagination({
  label,
  result,
  offset,
  limit,
  onChange,
  pending = false,
  options = defaultSizes,
  showRange = false,
  children,
}: Props) {
  const { t, amount } = useLocale();
  const ready = useHydrated();
  const id = useId();
  const toolbar = useRef<HTMLDivElement>(null);
  const forward = useRef<HTMLButtonElement>(null);
  const back = useRef<HTMLButtonElement>(null);
  const size = useRef<HTMLSelectElement>(null);
  const [used, setUsed] = useState(false);
  const count = !result
    ? undefined
    : 'count' in result
      ? result.count
      : Math.max(0, Math.min(result.total - offset, limit));
  const more = !!result && ('more' in result ? result.more : offset + limit < result.total);
  const previous = !pending && offset > 0;
  const next = !pending && more;
  const emptyPage = offset > 0 && count === 0;
  // Do not unmount the initiating control while the requested page is
  // loading, or if the list has since shrunk to one page.
  const controls = used || offset > 0 || more || (count ?? 0) > Math.min(...options);
  const sizes = options.includes(limit) ? options : [...options, limit].sort((a, b) => a - b);
  function change(start: number, rows = limit) {
    setUsed(true);
    onChange(start, rows);
  }
  function returnToControls() {
    const target = next ? forward : previous ? back : size;
    target.current?.focus({ preventScroll: true });
    toolbar.current?.scrollIntoView({ block: 'start', inline: 'nearest' });
  }
  return (
    <>
      {(controls || (showRange && !!count)) && (
        <div
          ref={toolbar}
          className="pager"
          role="group"
          aria-label={t('Page controls · {name}', { name: label })}
        >
          <span role="status">
            {emptyPage
              ? t('This page has no results.')
              : count && result
                ? 'total' in result
                  ? t('{start}–{end} of {total}', {
                      start: offset + 1,
                      end: offset + count,
                      total: result.total,
                    })
                  : t('Showing {start}–{end}', { start: offset + 1, end: offset + count })
                : null}
          </span>
          {controls && (
            <div className="cluster">
              <div className="cluster">
                <Label htmlFor={id}>{t('Rows')}</Label>
                <select
                  ref={size}
                  disabled={!ready}
                  id={id}
                  value={limit}
                  aria-disabled={pending}
                  onChange={(event) => {
                    if (!pending) change(0, Number(event.target.value));
                  }}
                >
                  {sizes.map((value) => (
                    <option key={value} value={value}>
                      {amount(value)}
                    </option>
                  ))}
                </select>
              </div>
              <div className="cluster">
                <Button
                  variant="outline"
                  size="icon"
                  title={t('First page')}
                  aria-label={t('First page')}
                  aria-disabled={!previous}
                  tabIndex={previous ? 0 : -1}
                  onClick={() => previous && change(0)}
                >
                  <ChevronsLeft aria-hidden />
                </Button>
                <Button
                  ref={back}
                  variant="outline"
                  size="icon"
                  title={t('Previous page')}
                  aria-label={t('Previous page')}
                  aria-disabled={!previous}
                  tabIndex={previous ? 0 : -1}
                  onClick={() => previous && change(Math.max(offset - limit, 0))}
                >
                  <ChevronLeft aria-hidden />
                </Button>
                <Button
                  ref={forward}
                  variant="outline"
                  size="icon"
                  title={t('Next page')}
                  aria-label={t('Next page')}
                  aria-disabled={!next}
                  tabIndex={next ? 0 : -1}
                  onClick={() => next && change(offset + limit)}
                >
                  <ChevronRight aria-hidden />
                </Button>
              </div>
            </div>
          )}
        </div>
      )}
      {!emptyPage && children}
      {children && controls && !!count && (
        <div className="pager-return">
          <Button variant="link" onClick={returnToControls}>
            <ArrowUp aria-hidden />
            {t('Back to page controls')}
          </Button>
        </div>
      )}
    </>
  );
}
