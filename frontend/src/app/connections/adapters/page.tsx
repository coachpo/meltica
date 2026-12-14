import { pageTitle } from '@/app/request-locale';
import { AdapterCatalog } from './catalog';
export function generateMetadata() {
  return pageTitle('Adapter catalog');
}
export default function Page() {
  return <AdapterCatalog />;
}
