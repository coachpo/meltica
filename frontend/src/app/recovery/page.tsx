import { pageTitle } from '@/app/request-locale';
import { Recovery } from './recovery';

export function generateMetadata() {
  return pageTitle('Backup & restore');
}
export default function Page() {
  return <Recovery />;
}
