import { pageTitle } from '@/app/request-locale';
import { Suspense } from 'react';
import { Loading } from '@/components/feedback';
import { Instances } from './instances';
import './instances.css';

export function generateMetadata() {
  return pageTitle('Strategy instances');
}
export default function Page() {
  return (
    <Suspense fallback={<Loading label="instances" />}>
      <Instances />
    </Suspense>
  );
}
