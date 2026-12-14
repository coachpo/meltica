'use client';
import Link from 'next/link';
import { useState, type ComponentProps } from 'react';

// Route lists can contain many distinct query strings for the same dynamic
// screen. Warm only a destination the operator is actually approaching.
export function WorkspaceLink({
  href,
  onFocus,
  onMouseEnter,
  ...props
}: Omit<ComponentProps<typeof Link>, 'prefetch' | 'href'> & { href: string }) {
  const [intent, warm] = useState<string>();
  return (
    <Link
      {...props}
      href={href}
      prefetch={intent === href}
      onMouseEnter={(event) => {
        warm(href);
        onMouseEnter?.(event);
      }}
      onFocus={(event) => {
        if (event.currentTarget.matches(':focus-visible')) warm(href);
        onFocus?.(event);
      }}
    />
  );
}
