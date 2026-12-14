import { Suspense } from 'react';
import { pageTitle } from '@/app/request-locale';
import { Loading } from '@/components/feedback';
import { Journal } from './journal';

export function generateMetadata() {
  return pageTitle('Order journal');
}
export default function Page() {
  return (
    <Suspense fallback={<Loading label="orders" />}>
      <Journal />
    </Suspense>
  );
}
