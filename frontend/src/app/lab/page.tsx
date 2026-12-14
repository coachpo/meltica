import { Suspense } from 'react';
import { pageTitle } from '@/app/request-locale';
import { Loading } from '@/components/feedback';
import { Lab } from './lab';

export function generateMetadata() {
  return pageTitle('Simulations');
}
export default function Page() {
  return (
    <Suspense fallback={<Loading label="Simulations" />}>
      <Lab />
    </Suspense>
  );
}
