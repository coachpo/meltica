'use client';
import { useLayoutEffect, useRef, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { queryKeys } from '@/lib/hooks/query-keys';
import type { Values } from '@/lib/configuration';
import { isSensitiveSettingKey } from '@/lib/settings';
import type { Provider, SettingsSchema } from '@/lib/types';

type PublicDraft = { name: string; adapter: string; edits: Values };

// One in-memory checkpoint per editor. No history state, browser storage,
// authorization, review, startup or credential removal instruction.
export function useConnectionDraft(
  provider: Provider | undefined,
  preset: string | undefined,
  access: number,
) {
  const client = useQueryClient();
  const [start] = useState(() => {
    const key = queryKeys.connectionDraft(access, provider?.name, provider?.revision, preset);
    return { key, access, prior: client.getQueryData<PublicDraft>(key) };
  });
  useLayoutEffect(() => {
    if (start.prior) client.removeQueries({ queryKey: start.key, exact: true });
  }, [client, start]);
  return start;
}

export function useHistoryCheckpoint(
  origin: ReturnType<typeof useConnectionDraft>,
  active: boolean,
  name: string,
  adapter: string,
  edits: Values,
  schema: SettingsSchema[],
) {
  const client = useQueryClient();
  const finished = useRef(false);
  useLayoutEffect(() => {
    if (!active) return;
    const source = location.pathname + location.search;
    // The router can retire the dialog before a popstate listener on
    // this component runs. Only checkpoint an actual change of location.
    return () => {
      if (finished.current || source === location.pathname + location.search) return;
      // Keep the editable market fields of the supported adapters. Do not
      // cache arbitrary pasted JSON or carry secret form controls across pages.
      const fields = schema.filter(
        (f) =>
          !isSensitiveSettingKey(f.name) &&
          (f.type === 'int' || f.type === 'duration') &&
          Object.hasOwn(edits, f.name),
      );
      const values = Object.fromEntries(fields.map((f) => [f.name, edits[f.name]]));
      client.setQueryData<PublicDraft>(origin.key, { name, adapter, edits: values });
    };
  }, [client, origin, active, name, adapter, edits, schema]);
  return () => {
    finished.current = true;
    client.removeQueries({ queryKey: origin.key, exact: true });
  };
}
