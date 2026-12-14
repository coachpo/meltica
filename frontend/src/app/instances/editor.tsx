'use client';
import { waitForEditorReturn } from '@/lib/editor-history';
import { MissingOperationReceipt } from '@/lib/api/errors';
import {
  selection,
  retainRevision,
  changesOrigin,
  reviewedStrategyName,
} from '@/lib/instance-definition';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { useAccess } from '@/components/access';
import { useControlReview } from '@/lib/hooks/use-control-review';
import { fetchProviders } from '@/lib/api/providers';
import { beginReview } from '@/lib/api/control';
import { useLocale } from '@/components/providers/locale-provider';

import { useEffect, useId, useMemo, useState, type FormEvent } from 'react';
import { useCreateInstanceMutation, useUpdateInstanceMutation } from '@/lib/hooks/use-instances';
import { useProviderInventoryStale, useProvidersQuery } from '@/lib/hooks/use-providers';
import { useStrategyModuleQuery, useStrategyModulesQuery } from '@/lib/hooks/use-strategies';
import { fetchInstance } from '@/lib/api/instances';
import { fetchStrategyModule } from '@/lib/api/strategies';
import { initialValues, readValues, type Values } from '@/lib/configuration';
import { isSensitiveSettingKey } from '@/lib/settings';
import type {
  InstanceSnapshotResponse,
  InstanceSpec,
  Provider,
  StrategyModuleSummary,
} from '@/lib/types';
import { shortHash, resourceLabel } from '@/lib/display';
import { CodeEditor } from '@/components/code';
import { Field, CheckField, SelectField, FormError, focusInvalid } from '@/components/fields';
import {
  CopyButton,
  Digest,
  Failure,
  Notice,
  QueryNotice,
  QueryProblem,
} from '@/components/feedback';
import { SourceOrigin } from '@/components/source-origin';
import { SettingsFields } from '@/components/settings-fields';
import { ProviderVersions, ConnectionState, TradingMode, Status } from '@/components/states';
import { Facts } from '@/components/records';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Modal } from '@/components/modal';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { SymbolPicker } from './symbol-picker';
import {
  draftKey,
  instanceVersion,
  emptySpec,
  formatInstanceSpec,
  immutableError,
  onlySpec,
  parseInstanceSpecDraft,
  persistDraft,
  type SavedDraft,
} from './spec-utils';

interface EditorProps {
  base?: InstanceSnapshotResponse;
  saved?: SavedDraft;
  preset?: string;
  close: () => void;
  done: (id: string) => void;
}

function Assignments({
  providers,
  scope,
  change,
}: {
  providers: Provider[];
  scope: InstanceSpec['scope'];
  change: (scope: InstanceSpec['scope']) => void;
}) {
  const { t } = useLocale();

  function assign(name: string, symbols?: string[]) {
    const next = { ...scope };
    if (symbols) change({ ...next, [name]: { symbols } });
    else {
      delete next[name];
      change(next);
    }
  }
  // Refresh market availability without silently changing the configuration
  // generation that opened this editor.
  const inventory = useProvidersQuery();
  const stale = useProviderInventoryStale(inventory);
  const current = new Map(inventory.data?.rows.map((item) => [item.name, item]));
  const offline = Object.keys(scope).filter(
    (name) => !stale && !!inventory.data && !current.get(name)?.running,
  );
  return (
    <>
      <p className="hint">
        {t(
          'Select symbols separately for each running provider. Use the JSON spec to register an offline assignment.',
        )}
      </p>
      {!providers.length && (
        <Notice>
          {t('No providers configured. Add a connection before creating an instance.')}
        </Notice>
      )}
      <QueryNotice query={inventory} label={t('Providers')} />
      <div className="divide">
        {providers.map((provider) => {
          const active = current.get(provider.name);
          const matches = !stale && active?.revision === provider.revision;
          const selected = Object.hasOwn(scope, provider.name);
          return (
            <div key={provider.name}>
              <CheckField
                checked={selected}
                disabled={!selected && (!matches || !active?.running)}
                label={
                  <span className="cluster">
                    {resourceLabel(provider.name)}
                    {matches ? (
                      <ConnectionState state={active.status} pendingStop={active.pendingStop} />
                    ) : (
                      <Status tone="warn">{t('Unknown')}</Status>
                    )}
                  </span>
                }
                onChange={(event) => assign(provider.name, event.target.checked ? [] : undefined)}
              />
              {selected && !matches && !inventory.isPending && (
                <Notice tone="warning">
                  {t(
                    stale
                      ? 'Connection status not verified.'
                      : 'A connection changed during editing. Reopen this editor and review the current provider settings.',
                  )}
                </Notice>
              )}
              {selected && matches && active.running && (
                <SymbolPicker
                  inventory={inventory}
                  name={provider.name}
                  symbols={scope[provider.name].symbols}
                  change={(values) => assign(provider.name, values)}
                />
              )}
            </div>
          );
        })}
      </div>
      {!!offline.length && (
        <Notice tone="warning">
          {t(
            'Offline assignment: {providers}. These providers must be running before you start the instance.',
            { providers: offline.map(resourceLabel).join(', ') },
          )}
        </Notice>
      )}
    </>
  );
}

function RevisionSelect({
  item,
  spec,
  change,
}: {
  item: StrategyModuleSummary;
  spec: InstanceSpec;
  change: (selector: string) => void;
}) {
  const { t } = useLocale();

  const current = selection(spec.strategy);
  const tags = Object.keys(item.tagAliases);
  const options = [
    item.name,
    ...tags.map((tag) => item.name + ':' + tag),
    ...item.revisions.map((rev) => item.name + '@' + rev.hash),
  ];
  return (
    <SelectField
      label={t('Revision policy')}
      value={current}
      onChange={(event) => change(event.target.value)}
      hint={t('Names and tags follow changes on refresh. A hash locks the version.')}
    >
      {!options.includes(current) && <option value={current}>{resourceLabel(current)}</option>}
      <option value={item.name}>
        {t('Follow latest ·')} {resourceLabel(item.name)}
      </option>
      <optgroup label={t('Follow a tag')}>
        {tags.map((tag) => (
          <option key={tag} value={item.name + ':' + tag}>
            {resourceLabel(item.name + ':' + tag)} · {t('Loaded alias target')}{' '}
            {shortHash(item.tagAliases[tag])}
          </option>
        ))}
      </optgroup>
      <optgroup label={t('Pin a hash')}>
        {item.revisions.map((rev) => (
          <option key={rev.hash} value={item.name + '@' + rev.hash}>
            {rev.tag ? resourceLabel(rev.tag) + ' · ' : ''}
            {shortHash(rev.hash)}
          </option>
        ))}
      </optgroup>
    </SelectField>
  );
}

function RevisionComparison({
  base,
  item,
  spec,
}: {
  base?: InstanceSnapshotResponse;
  item: StrategyModuleSummary;
  spec: InstanceSpec;
}) {
  const { t } = useLocale();
  const selector = selection(spec.strategy);
  const pin = base?.strategy.hash;
  if (!base || !pin || spec.strategy.hash !== pin || selection(base.strategy) !== selector)
    return null;
  const tag =
    selector === item.name
      ? 'latest'
      : selector.startsWith(item.name + ':')
        ? selector.slice(item.name.length + 1)
        : undefined;
  if (!tag) return null;
  const target = Object.hasOwn(item.tagAliases, tag) ? item.tagAliases[tag] : undefined;
  if (target === pin) return null;
  return (
    <div role="group" aria-label={t('Revision comparison')}>
      <Notice tone="warning">
        <p>
          {t(
            target
              ? 'Changing settings does not update the saved revision. Review the target before refreshing.'
              : 'The loaded catalog has no target for this alias. Refreshing can stop the instance.',
          )}
        </p>
        <Facts
          rows={[
            [t('Saved revision'), <Digest key="saved" value={pin} full />],
            [
              t('Loaded alias target'),
              target ? <Digest key="alias" value={target} full /> : t('Unavailable'),
            ],
          ]}
        />
      </Notice>
    </div>
  );
}

export function SavedInstanceDraft({ saved }: { saved: SavedDraft }) {
  const { t } = useLocale();
  const text = formatInstanceSpec(saved.spec);
  return (
    <div className="stack-sm">
      <div>
        <CopyButton value={text} label={t('Copy draft')} />
      </div>
      <pre>{text}</pre>
    </div>
  );
}

export function InstanceEditor({ base, preset, saved: previous, close, done }: EditorProps) {
  const ui = useLocale();
  const { t, label } = ui;
  const [saved] = useState(previous);
  const storage = draftKey(base?.id, preset);
  const preparation = useReviewScope();
  const [preparing, setPreparing] = useState(false);
  const staleDraft = !!(saved && base && saved.baseVersion !== instanceVersion(base));

  const formId = useId();
  const [initial] = useState(() => (base ? onlySpec(base) : emptySpec(preset)));
  const [spec, setSpec] = useState(() => retainRevision(saved?.spec ?? initial, base));
  const [edits, setEdits] = useState<Values>({});
  const [mode, setMode] = useState<'guided' | 'json'>(
    () => saved?.mode ?? (base ? 'json' : 'guided'),
  );
  const [raw, setRaw] = useState(() => formatInstanceSpec(spec));
  const [submitted, setSubmitted] = useState(false);
  const [error, setError] = useState<unknown>();
  const [review, setReview] = useState<InstanceSpec>();
  const access = useAccess();
  const [approval, setApproval] = useState<{
    revision: string;
    access: number;
    module: StrategyModuleSummary;
  }>();
  if (approval && access.revision !== approval.access) {
    setReview(undefined);
    setApproval(undefined);
  }
  const [edited, mark] = useState(!!saved);
  const catalog = useStrategyModulesQuery();
  const providers = useControlReview(fetchProviders);
  const [versions, setVersions] = useState<Provider[]>([]);
  const create = useCreateInstanceMutation();
  const update = useUpdateInstanceMutation();
  const outcome = update.error ?? create.error;
  const unconfirmed = outcome instanceof MissingOperationReceipt;
  const busy = preparing || create.isPending || update.isPending;
  const name = spec.strategy.identifier.split(/[:@]/)[0];
  const active = catalog.data?.modules.find((item) => item.name === name);
  const target = spec.strategy.hash ? name + '@' + spec.strategy.hash : selection(spec.strategy);
  const detail = useStrategyModuleQuery(target, target !== '' && target !== name);
  const meta = target === name ? active : detail.data;
  const schema = useMemo(
    () =>
      meta?.metadata.config.filter(
        (field) => field.name !== 'dry_run' && !isSensitiveSettingKey(field.name),
      ) ?? [],
    [meta],
  );
  const values = useMemo(
    () => ({ ...initialValues(schema, spec.strategy.config), ...edits }),
    [schema, spec, edits],
  );
  const draft = useMemo(() => {
    const parsed = readValues(schema, values, spec.strategy.config);
    const config = { ...parsed.config, dry_run: spec.strategy.config.dry_run !== false };
    return { item: { ...spec, strategy: { ...spec.strategy, config } }, fields: parsed.fields };
  }, [spec, schema, values]);

  const fields: Values = { ...draft.fields };
  if (!spec.id.trim()) fields.id = 'Instance ID is required.';
  else if (['.', '..'].includes(spec.id.trim()) || spec.id.includes('/'))
    fields.id = 'Enter an ID without path segments.';
  if (!name) fields.strategy = 'Select a strategy.';
  if (
    !Object.keys(spec.scope).length ||
    Object.values(spec.scope).some((item) => !item.symbols.length)
  )
    fields.scope = 'Assign at least one symbol for each provider.';
  const dryRun = spec.strategy.config.dry_run !== false;
  const documentIssue = useMemo(() => {
    if (mode !== 'json') return;
    const result = parseInstanceSpecDraft(raw, true, ui);
    return result.error ?? (base && result.spec ? immutableError(base, result.spec) : undefined);
  }, [mode, raw, ui, base]);

  useEffect(() => {
    // Cache only a parsed, sanitized draft, never arbitrary pasted JSON.
    const parsed = mode === 'guided' ? draft.item : parseInstanceSpecDraft(raw, false, ui).spec;
    if (parsed && edited && !staleDraft)
      persistDraft(storage, {
        mode,
        baseVersion: base ? instanceVersion(base) : undefined,
        spec: parsed,
      });
  }, [mode, raw, draft, base, storage, edited, ui, staleDraft]);

  function change(item: InstanceSpec) {
    mark(true);
    setError(undefined);
    setSpec(item);
  }
  function switchMode(next: string) {
    setError(undefined);
    if (next === 'json') {
      if (Object.keys(draft.fields).length) {
        setSubmitted(true);
        return;
      }
      setRaw(formatInstanceSpec(draft.item));
      setMode('json');
    } else {
      const parsed = parseInstanceSpecDraft(raw, false, ui);
      if (!parsed.spec) {
        setError(parsed.error);
        return;
      }
      if (base) {
        const issue = immutableError(base, parsed.spec);
        if (issue) {
          setError(issue);
          return;
        }
      }
      setSpec(retainRevision(parsed.spec, base));
      setEdits({});
      setMode('guided');
    }
    setSubmitted(false);
  }
  function changeSelection(selector: string) {
    const nextName = selector.split(/[:@]/)[0];
    setEdits({});
    change(
      retainRevision(
        {
          ...spec,
          strategy: {
            identifier: nextName,
            selector,
            config: nextName === name ? draft.item.strategy.config : { dry_run: true },
          },
        },
        base,
      ),
    );
  }

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (busy || review || unconfirmed) return;
    setError(undefined);
    setSubmitted(true);
    if (mode === 'guided') {
      if (Object.keys(fields).length) {
        focusInvalid(e.currentTarget);
        return;
      }
      if (!meta || detail.error || catalog.error) {
        setError('Wait for a valid revision before submitting.');
        return;
      }
    }
    const result = parseInstanceSpecDraft(
      mode === 'json' ? raw : formatInstanceSpec(draft.item),
      true,
      ui,
    );
    if (!result.spec) {
      setError(result.error);
      return;
    }
    if (base) {
      const issue = immutableError(base, result.spec);
      if (issue) {
        setError(issue);
        return;
      }
    }
    const selected = retainRevision(result.spec, base);
    const ref = selection(selected.strategy);
    const keep =
      base && ref === selection(base.strategy) && selected.strategy.hash === base.strategy.hash;
    setPreparing(true);
    try {
      // Editing a running instance can restart it in live mode. Bind
      // dependencies before displaying this confirmation, not afterwards.
      const { beforeSend: currentAccess } = preparation.capture();
      const revision = await beginReview();
      const [resolved, current] = await Promise.all([
        fetchStrategyModule(keep ? base.strategy.identifier + '@' + base.strategy.hash : ref, true),
        fetchProviders(),
      ]);
      await waitForEditorReturn();
      currentAccess();
      const opened = providers.data?.input;
      if (!opened) throw new Error(t('Cannot confirm instance dependencies. Refresh and retry.'));
      const names = new Set([...(base?.providers ?? []), ...Object.keys(selected.scope)]);
      if (
        [...names].some(
          (key) =>
            opened.find((p) => p.name === key)?.revision !==
            current.find((p) => p.name === key)?.revision,
        )
      )
        throw new Error(
          t(
            'A connection changed during editing. Reopen this editor and review the current provider settings.',
          ),
        );
      setVersions(current.filter((p) => names.has(p.name)));
      const identifier = reviewedStrategyName(selected.strategy);
      if (!identifier || resolved.name !== identifier) {
        throw new Error(t('Use the same strategy name and revision in identifier and selector.'));
      }
      if (
        mode === 'guided' &&
        (meta?.selectedRevisionHash !== resolved.selectedRevisionHash ||
          meta?.contract !== resolved.contract)
      ) {
        await (target === name ? catalog.refetch() : detail.refetch());
        throw new Error(
          t('This revision changed. Review the refreshed settings before submitting.'),
        );
      }
      if (
        selected.strategy.contract !== undefined &&
        selected.strategy.contract !== resolved.contract
      )
        throw new Error(t('registered script uses a different contract'));
      if (
        selected.strategy.hash &&
        selected.strategy.hash
          .trim()
          .toLowerCase()
          .replace(/^sha256:/, '') !== resolved.selectedRevisionHash.replace(/^sha256:/, '')
      ) {
        throw new Error(t('Instance state changed. Check the target again.'));
      }
      setApproval({ revision, access: access.revision, module: resolved });
      setReview({
        ...selected,
        strategy: {
          ...selected.strategy,
          identifier,
          selector: ref,
          hash: resolved.selectedRevisionHash,
          contract: resolved.contract,
        },
      });
    } catch (e) {
      setError(e);
    } finally {
      setPreparing(false);
    }
  }
  const dismiss = () => {
    persistDraft(storage);
    close();
  };
  const replacing = !!(base && review && changesOrigin(base, review));
  const action = t(
    !base ? 'Create instance' : replacing && base.running ? 'Stop and replace' : 'Save settings',
  );
  if (saved && staleDraft) {
    return (
      <Modal
        title={t('Saved draft')}
        description={resourceLabel(saved.spec.id)}
        onClose={close}
        footer={
          <>
            <Button data-autofocus variant="outline" onClick={close}>
              {t('Keep draft')}
            </Button>
            <Button variant="destructive" onClick={dismiss}>
              {t('Discard draft')}
            </Button>
          </>
        }
      >
        <Notice tone="warning">
          {t(
            'The instance has changed. This draft is read-only. Copy what you need before discarding it to edit the current instance.',
          )}
        </Notice>
        <SavedInstanceDraft saved={saved} />
      </Modal>
    );
  }
  return (
    <>
      <Modal
        title={base ? t('Edit instance') : t('Create strategy instance')}
        size="wide"
        onClose={dismiss}
        busy={busy}
        submitting={create.isPending || update.isPending}
        dirty={edited}
        footer={(cancel) => (
          <>
            {/* Keep the mode tabs and draft in place as the provider snapshot arrives. */}
            {providers.isPending && (
              <span role="status" className="modal-status hint me-auto">
                {t('Loading {name}…', { name: t('providers') })}
              </span>
            )}
            <Button variant="outline" onClick={cancel} disabled={busy}>
              {t('Cancel')}
            </Button>
            <Button
              form={formId}
              type="submit"
              disabled={busy || unconfirmed || !!documentIssue || !providers.data}
            >
              {busy ? t('Saving…') : t('Review instance')}
            </Button>
          </>
        )}
      >
        <form className="stack" id={formId} onSubmit={submit} noValidate>
          <p className="hint">
            {base
              ? t(
                  base.running
                    ? 'Changing strategy, revision or scope stops this instance. Start the new definition separately. Settings-only changes restart the current strategy.'
                    : 'The instance ID is fixed. Changing the strategy, revision or scope starts a new order history. Previous orders remain in the journal.',
                )
              : t('New instances start stopped. Fields marked * are required.')}
          </p>
          {saved && <p className="hint">{t('Draft restored in this tab')}</p>}
          {unconfirmed && <Failure error={outcome} />}
          <Failure error={error} title={t('Check the specification')} />
          <QueryProblem query={providers} label={t('Providers')} />
          <fieldset disabled={busy} className="min-w-0">
            <Tabs value={mode} onValueChange={switchMode}>
              <TabsList aria-label={t('Specification mode')}>
                <TabsTrigger value="guided">{t('Guided form')}</TabsTrigger>
                <TabsTrigger value="json">{t('JSON spec')}</TabsTrigger>
              </TabsList>
              <TabsContent value="guided" className="stack-lg">
                {submitted && <FormError errors={fields} />}
                <QueryNotice query={catalog} label={t('Strategy catalog')} />
                <div className="form-grid">
                  <Field
                    data-autofocus={!base || undefined}
                    required
                    label={t('Instance ID')}
                    disabled={!!base}
                    value={spec.id}
                    error={submitted ? fields.id : undefined}
                    onChange={(e) => change({ ...spec, id: e.target.value })}
                  />
                  <SelectField
                    label={t('Strategy')}
                    required
                    value={name}
                    onChange={(e) => changeSelection(e.target.value)}
                    error={submitted ? fields.strategy : undefined}
                  >
                    <option value="">{t('Select a strategy')}</option>
                    {catalog.data?.modules.map((item) => (
                      <option key={item.name} value={item.name}>
                        {item.metadata.displayName} · {resourceLabel(item.name)}
                      </option>
                    ))}
                  </SelectField>
                </div>
                {active && (
                  <>
                    <RevisionSelect item={active} spec={spec} change={changeSelection} />
                    <RevisionComparison base={base} item={active} spec={spec} />
                  </>
                )}
                {target && target !== name && (
                  <QueryNotice query={detail} label={t('Selected revision')} />
                )}
                {meta && (
                  <>
                    <div className="stack-sm">
                      <p>{meta.metadata.description && label(meta.metadata.description)}</p>
                      <span className="mono">
                        {t('Configuration revision')}: {resourceLabel(meta.selectedRevisionTag)} ·{' '}
                        {shortHash(meta.selectedRevisionHash)}
                      </span>
                      <SourceOrigin origin={meta.origin} contract={meta.contract} />
                    </div>
                    {!!schema.length && (
                      <fieldset className="fields">
                        <legend>{t('Strategy settings')}</legend>
                        <SettingsFields
                          key={target}
                          schema={schema}
                          values={values}
                          errors={fields}
                          submitted={submitted}
                          change={(key, value) => {
                            mark(true);
                            setEdits({ ...edits, [key]: value });
                          }}
                        />
                      </fieldset>
                    )}
                  </>
                )}
                <fieldset className="fields">
                  <legend>{t('Order mode')}</legend>
                  <div className="run-mode form-grid">
                    <label className="check">
                      <input
                        type="radio"
                        name="mode"
                        checked={dryRun}
                        onChange={() =>
                          change({
                            ...spec,
                            strategy: {
                              ...spec.strategy,
                              config: { ...spec.strategy.config, dry_run: true },
                            },
                          })
                        }
                      />
                      <span>
                        <strong>{t('Dry run')}</strong>
                        <span className="hint block">
                          {t('Log intent only. No simulated fills.')}
                        </span>
                      </span>
                    </label>
                    <label className="check">
                      <input
                        type="radio"
                        name="mode"
                        checked={!dryRun}
                        onChange={() =>
                          change({
                            ...spec,
                            strategy: {
                              ...spec.strategy,
                              config: { ...spec.strategy.config, dry_run: false },
                            },
                          })
                        }
                      />
                      <span>
                        <strong>{t('Live orders')}</strong>
                        <span className="hint block">
                          {t('Can send real orders when running.')}
                        </span>
                      </span>
                    </label>
                  </div>
                </fieldset>
                <fieldset className="fields" aria-busy={providers.isPending}>
                  <legend>{t('Providers and symbols')}</legend>
                  {submitted && fields.scope && (
                    <p className="field-error">{label(fields.scope)}</p>
                  )}
                  {providers.data && (
                    <Assignments
                      providers={providers.data.input}
                      scope={spec.scope}
                      change={(scope) => change({ ...spec, scope })}
                    />
                  )}
                </fieldset>
              </TabsContent>
              <TabsContent value="json" className="stack">
                <p className="hint">
                  {t(
                    'Use name, name:tag or name@hash as the selector. Omitting dry_run defaults to true. Keep credentials out of strategy settings.',
                  )}
                </p>
                {documentIssue && (
                  <Notice tone="warning" announce>
                    {label(documentIssue)}
                  </Notice>
                )}
                <CodeEditor
                  label={t('Instance specification')}
                  language="json"
                  value={raw}
                  readOnly={busy}
                  onChange={(value) => {
                    mark(true);
                    setRaw(value);
                    setError(undefined);
                  }}
                  onSubmitShortcut={() =>
                    (document.getElementById(formId) as HTMLFormElement)?.requestSubmit()
                  }
                />
              </TabsContent>
            </Tabs>
          </fieldset>
        </form>
      </Modal>
      {review && approval && (
        <ConfirmDialog
          configWrite
          size="default"
          title={t('Review instance')}
          expireOnFailure
          action={action}
          summary={resourceLabel(review.id)}
          onClose={() => {
            setReview(undefined);
            setApproval(undefined);
          }}
          destructive={review.strategy.config.dry_run === false || !!base?.running}
          onConfirm={async (beforeSend) => {
            const { revision } = approval;
            if (base && instanceVersion(await fetchInstance(base.id)) !== instanceVersion(base))
              throw new Error(t('Instance state changed. Check the target again.'));
            await waitForEditorReturn();
            beforeSend();
            if (base)
              await update.mutateAsync({ before: base, input: review, revision, beforeSend });
            else await create.mutateAsync({ input: review, revision, beforeSend });
          }}
          onSuccess={() => {
            persistDraft(storage);
            done(review.id);
          }}
        >
          <div>
            <TradingMode dryRun={review.strategy.config.dry_run !== false} />
          </div>
          {base && replacing && (
            <Notice tone="warning" title={t('New order origin')}>
              <p>
                {t(
                  'The old orders stay in the journal and still count toward risk limits. The new definition will not receive their callbacks.',
                )}
              </p>
              <Facts
                rows={[
                  [t('Previous strategy'), resourceLabel(selection(base.strategy))],
                  [t('Previous order origin'), base.originId],
                  [
                    t('Previous scope'),
                    Object.entries(base.scope)
                      .map(([key, v]) => resourceLabel(key) + ': ' + v.symbols.join(', '))
                      .join(' · '),
                  ],
                ]}
              />
            </Notice>
          )}
          {review.strategy.config.dry_run === false && (
            <Notice tone="warning">
              {t(
                'When running, this instance can send real orders through its configured providers.',
              )}
            </Notice>
          )}
          <p>
            {base?.running
              ? replacing
                ? t(
                    'Saving stops this instance. Review and start the replacement separately. Existing orders stay open.',
                  )
                : t('Saving restarts the running strategy. Existing orders are not canceled.')
              : t('The instance will be stopped.')}
          </p>
          <Facts
            rows={[
              [t('Selector'), resourceLabel(selection(review.strategy))],
              [
                t('Revision to use'),
                <Digest key="reviewHash" value={review.strategy.hash!} full />,
              ],
              ...Object.entries(review.scope).map(([name, value]): [string, string] => [
                resourceLabel(name),
                value.symbols.join(', '),
              ]),
            ]}
          />
          <SourceOrigin origin={approval.module.origin} contract={approval.module.contract} />
          <ProviderVersions providers={versions} />
          <details>
            <summary>{t('Review specification')}</summary>
            <pre>{formatInstanceSpec(review)}</pre>
          </details>
        </ConfirmDialog>
      )}
    </>
  );
}
