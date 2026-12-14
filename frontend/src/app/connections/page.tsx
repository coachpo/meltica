import { pageTitle } from '@/app/request-locale';
import { Suspense } from 'react';
import { Loading } from '@/components/feedback';
import { Connections } from './connections';

export function generateMetadata() {
  return pageTitle('Connections');
}
export default function Page() {
  return (
    <Suspense fallback={<Loading label="connections" />}>
      <Connections />
    </Suspense>
  );
}
