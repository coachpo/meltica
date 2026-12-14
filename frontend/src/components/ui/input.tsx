'use client';
import { useHydrated } from '@/lib/hooks/use-hydrated';
import type { ComponentProps } from 'react';
import { cn } from '@/lib/utils';

export function Input({ className, ...props }: ComponentProps<'input'>) {
  const ready = useHydrated();
  return (
    <input
      data-slot="input"
      className={cn('control', className)}
      {...props}
      disabled={!ready || props.disabled}
    />
  );
}
