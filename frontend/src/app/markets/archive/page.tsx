import { Suspense } from 'react';
import { pageTitle } from '@/app/request-locale';
import { Loading } from '@/components/feedback';
import { Archive } from './archive';
export function generateMetadata() {
  return pageTitle('Local archive');
}
export default function Page() {
  return (
    <Suspense fallback={<Loading label="Local archive" />}>
      <Archive />
    </Suspense>
  );
}
