import { pageTitle } from '@/app/request-locale';
import { Suspense } from 'react';
import { Loading } from '@/components/feedback';
import { Library } from './library';

export function generateMetadata() {
  return pageTitle('Strategy library');
}
export default function Page() {
  return (
    <Suspense fallback={<Loading label="strategy library" />}>
      <Library />
    </Suspense>
  );
}
