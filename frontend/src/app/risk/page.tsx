import { pageTitle } from '@/app/request-locale';
import { RiskWorkspace } from './risk-workspace';
import './risk.css';

export function generateMetadata() {
  return pageTitle('Risk limits');
}
export default function Page() {
  return <RiskWorkspace />;
}
