'use client';

import type { ReactNode } from 'react';
import { QueryProvider } from './query-provider';
import { ThemeProvider } from '@/components/ui/theme-provider';
import { ToastProvider } from '@/components/ui/toast-provider';
import { AccessProvider } from '@/components/access';

export function ClientProviders({ children }: { children: ReactNode }) {
  return (
    <QueryProvider>
      <ThemeProvider>
        <ToastProvider>
          <AccessProvider>{children}</AccessProvider>
        </ToastProvider>
      </ThemeProvider>
    </QueryProvider>
  );
}
