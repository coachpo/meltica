import { Suspense } from 'react';
import { Loading } from '@/components/feedback';
import { pageTitle } from '@/app/request-locale';
import { Sources } from './sources';

export function generateMetadata() {
  return pageTitle('Git strategy sources');
}
export default function Page() {
  return (
    <Suspense fallback={<Loading label="strategy sources" />}>
      <Sources />
    </Suspense>
  );
}
