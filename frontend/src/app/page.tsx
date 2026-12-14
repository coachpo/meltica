import { pageTitle } from '@/app/request-locale';
import { Overview } from './overview';
import './overview.css';

export function generateMetadata() {
  return pageTitle('Strategy operations');
}
export default function Page() {
  return <Overview />;
}
