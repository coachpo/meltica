import { Suspense } from 'react';
import { pageTitle } from '@/app/request-locale';
import { Loading } from '@/components/feedback';
import { Transfers } from './transfers';

export function generateMetadata() {
  return pageTitle('Transfers');
}
export default function Page() {
  return (
    <Suspense fallback={<Loading label="Transfers" />}>
      <Transfers />
    </Suspense>
  );
}
