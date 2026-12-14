'use client';
import { useLocale } from '@/components/providers/locale-provider';

import { useState } from 'react';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { Plus } from 'lucide-react';
import { useAdaptersQuery } from '@/lib/hooks/use-providers';
import { Button } from '@/components/ui/button';
import { Heading, QueryNotice, Refresh, Empty } from '@/components/feedback';
import { Modal } from '@/components/modal';
import { SchemaTable } from '@/components/settings-fields';
import { ConnectionsNav } from '../subnav';

export function AdapterCatalog() {
  const { t, label } = useLocale();

  const query = useAdaptersQuery();
  const [selected, select] = useState('');
  const adapter = query.data?.find((item) => item.identifier === selected);
  const setup = (id: string) => '/connections?' + new URLSearchParams({ adapter: id });
  return (
    <div className="page-main">
      <Heading title={t('Connections')}>
        <Refresh queries={[query]} label={t('Refresh adapters')} />
      </Heading>
      <ConnectionsNav adapters />
      <div className="stack-sm">
        <h2>{t('Adapter catalog')}</h2>
        <p className="muted">
          {t('Check supported markets and settings before creating a provider.')}
        </p>
      </div>
      <QueryNotice query={query} label={t('Adapters')} />
      {query.data && !query.data.length && (
        <Empty title={t('No adapters registered')}>
          <p>{t('Check which adapters the gateway loads at startup.')}</p>
        </Empty>
      )}
      {query.data?.map((item) => (
        <section className="sheet inset stack" key={item.identifier}>
          <div className="between">
            <h3>{label(item.displayName ?? item.identifier)}</h3>
            <span className="mono">
              {item.venue} · {item.identifier}
            </span>
          </div>
          {item.description && <p>{label(item.description)}</p>}
          <div className="between">
            <ul className="cluster" aria-label={t('Capabilities')}>
              {item.capabilities.map((capability) => (
                <li className="tag" key={capability}>
                  {label(capability)}
                </li>
              ))}
            </ul>
            <div className="cluster">
              <Button
                variant="outline"
                aria-haspopup="dialog"
                onClick={() => select(item.identifier)}
              >
                {t('View settings ({count})', { count: item.settingsSchema.length })}
              </Button>
              <Button variant="outline" asChild>
                <Link href={setup(item.identifier)}>
                  <Plus aria-hidden />
                  {t('Add provider')}
                </Link>
              </Button>
            </div>
          </div>
        </section>
      ))}
      {adapter && (
        <Modal
          title={label(adapter.displayName ?? adapter.identifier)}
          size="wide"
          onClose={() => select('')}
          footer={
            <Button asChild>
              <Link href={setup(adapter.identifier)}>{t('Add provider')}</Link>
            </Button>
          }
        >
          <p className="hint">
            {t('These are adapter defaults. Saved providers may use different values.')}
          </p>
          <SchemaTable schema={adapter.settingsSchema} />
        </Modal>
      )}
    </div>
  );
}
