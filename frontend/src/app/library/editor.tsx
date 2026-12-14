'use client';
import { waitForEditorReturn } from '@/lib/editor-history';
import { useContextHold } from '@/components/context-status';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { useLocale } from '@/components/providers/locale-provider';

import { useId, useRef, useState, type ChangeEvent } from 'react';
import { CodeEditor, CodeViewer } from '@/components/code';
import { Button } from '@/components/ui/button';
import { AliasReview } from './alias-review';
import { SourceOrigin } from '@/components/source-origin';
import { useAccess } from '@/components/access';
import { CheckField, FileField } from '@/components/fields';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { CopyButton, Digest, Failure, Notice, QueryNotice } from '@/components/feedback';
import { Facts } from '@/components/records';
import { Modal } from '@/components/modal';
import {
  usePreviewModuleMutation,
  useStageModuleMutation,
  useStrategyModuleSourceQuery,
} from '@/lib/hooks/use-strategies';
import { StrategyValidationError } from '@/lib/api/errors';
import { readUtf8 } from '@/lib/utf8';
import { revisionSelector } from '@/lib/strategy-selector';
import { bytes, requestLimit, resourceLabel } from '@/lib/display';
import type {
  SourceSelection,
  StrategyDiagnostic,
  StrategyModuleOperationResponse,
  StrategyModuleResolution,
} from '@/lib/types';
import { nextValidationFeedbackAfterEdit, STRATEGY_MODULE_TEMPLATE } from './revisions';

export type Source = SourceSelection & { file: string; restricted: boolean };
export type Editing = {
  identifier: string;
  restricted: boolean;
  source: string;
  accessRevision: number;
};

export function SourceView({
  source,
  edit,
  close,
}: {
  source: Source;
  edit: (value: Editing) => void;
  close: () => void;
}) {
  const { t } = useLocale();

  const access = useAccess();
  const enabled = !source.restricted || access.hasToken;
  const identifier = revisionSelector(source);
  const query = useStrategyModuleSourceQuery(source, enabled);
  return (
    <Modal
      title={t('Source: {file}', { file: source.file })}
      size="wide"
      onClose={close}
      footer={
        enabled &&
        query.data && (
          <>
            <CopyButton label={t('Copy source')} value={query.data} />
            <Button
              disabled={!!query.error}
              onClick={() =>
                edit({
                  identifier,
                  restricted: source.restricted,
                  source: query.data!,
                  accessRevision: access.revision,
                })
              }
            >
              {t('Edit source')}
            </Button>
          </>
        )
      }
    >
      <p className="mono">{identifier}</p>
      {enabled ? (
        <QueryNotice query={query} label={t('Module source')} />
      ) : (
        <Notice>
          <p>{t('Gateway token required for Git scripts.')}</p>
          <Button variant="outline" onClick={access.open}>
            {t('Open Access')}
          </Button>
        </Notice>
      )}
      {enabled && query.data && (
        <CodeViewer
          label={t('JavaScript source')}
          language="javascript"
          value={query.data}
          height="55dvh"
        />
      )}
    </Modal>
  );
}

type Feedback = { error: string | null; diagnostics: StrategyDiagnostic[] };
const initial: Feedback = { error: null, diagnostics: [] };

export function Diagnostics({ items }: { items: StrategyDiagnostic[] }) {
  const { t } = useLocale();

  const stages = {
    compile: 'Compile error',
    execute: 'Initialization failed',
    validation: 'Metadata validation',
  } as const;
  if (!items.length) return null;
  return (
    <Notice tone="danger" title={t('Source diagnostics')} announce>
      <ul className="stack-sm">
        {items.map((diag, index) => (
          <li key={index}>
            <strong>
              {t(stages[diag.stage])}
              {diag.line ? ' · ' + t('Line {line}', { line: diag.line }) : ''}
              {diag.column ? ', ' + t('column {column}', { column: diag.column }) : ''}
            </strong>
            <p>{diag.message}</p>
            {diag.hint && <p>{diag.hint}</p>}
          </li>
        ))}
      </ul>
    </Notice>
  );
}

export function ModuleEditor({
  editing,
  close,
  staged,
}: {
  editing?: Editing;
  close: () => void;
  staged: (value: StrategyModuleResolution) => void;
}) {
  const { t } = useLocale();

  const scope = useReviewScope();
  const preview = usePreviewModuleMutation();
  const stage = useStageModuleMutation();
  const [source, setSource] = useState(editing?.source ?? '');
  const [moveLatest, setMoveLatest] = useState(false);
  const [moveTag, setMoveTag] = useState(false);
  const choices = { moveLatest, moveTag };
  const [file, setFile] = useState('');
  const [replace, setReplace] = useState<{ value: string; name: string }>();
  const access = useAccess();
  const [review, setReview] = useState<
    StrategyModuleOperationResponse & { accessRevision: number }
  >();
  if (review && review.accessRevision !== access.revision) setReview(undefined);
  const [feedback, setFeedback] = useState(initial);
  const [failure, setFailure] = useState<unknown>();
  const id = useId();
  const generation = useRef(0);
  const [reading, setReading] = useState(false);
  const [importFailed, setImportFailed] = useState(false);
  const hold = useContextHold();
  const busy = preview.isPending || stage.isPending || reading;
  function edit(value: string, name = '') {
    generation.current++;
    setImportFailed(false);
    setFile(name);
    setFeedback(nextValidationFeedbackAfterEdit(feedback.diagnostics, feedback.error));
    setSource(value);
    setFailure(undefined);
  }
  function replaceSource(value: string, name: string) {
    setMoveLatest(false);
    setMoveTag(false);
    edit(value, name);
  }
  function load(value: string, name = '') {
    if (source.trim()) setReplace({ value, name });
    else replaceSource(value, name);
  }
  async function upload(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setImportFailed(true);
    setFailure(undefined);
    if (!/\.(js|mjs)$/i.test(file.name)) {
      setFailure('Choose a .js or .mjs file.');
      return;
    }
    if (file.size > requestLimit) {
      setFailure('The encoded source exceeds the 1 MiB request limit.');
      return;
    }
    const ticket = ++generation.current;
    setReading(true);
    try {
      const value = await readUtf8(file, 'raw');
      if (ticket === generation.current)
        load(value, file.name + ' · ' + t('{count} bytes', { count: file.size }));
    } catch (reason) {
      if (ticket === generation.current)
        setFailure(
          reason instanceof DOMException ? 'Cannot read this file. Select it again.' : reason,
        );
    } finally {
      setReading(false);
    }
  }
  async function check() {
    if (busy || review || importFailed || replace || hold) return;
    generation.current++;
    setFailure(undefined);
    setFeedback(initial);
    if (!source.trim()) {
      setFeedback({ error: 'Strategy source code cannot be empty.', diagnostics: [] });
      return;
    }
    if (bytes(JSON.stringify({ source, ...choices })) > requestLimit) {
      setFeedback({
        error: 'The encoded source exceeds the 1 MiB request limit.',
        diagnostics: [],
      });
      return;
    }
    try {
      const { beforeSend: current } = scope.capture();
      const prepared = await preview.mutateAsync({
        identifier: editing?.identifier,
        source,
        ...choices,
      });
      await waitForEditorReturn();
      current();
      setReview({ ...prepared, accessRevision: access.revision });
    } catch (error) {
      if (error instanceof StrategyValidationError) {
        const { diagnostics } = error;
        setFeedback({ diagnostics, error: error.message });
        window.dispatchEvent(
          new CustomEvent('strategy_module.validation_failure', {
            detail: {
              stage: diagnostics[0]?.stage ?? 'unknown',
              diagnostics: diagnostics.length,
            },
          }),
        );
      } else setFailure(error);
    }
  }
  return (
    <>
      <Modal
        title={editing ? t('Edit source') : t('Register strategy module')}
        size="wide"
        busy={busy}
        submitting={stage.isPending}
        dirty={source !== (editing?.source ?? '')}
        onClose={close}
        footer={(dismiss) => (
          <>
            <Button variant="outline" disabled={busy} onClick={dismiss}>
              {t('Cancel')}
            </Button>
            <Button onClick={check} disabled={busy || importFailed || !!hold}>
              {preview.isPending ? t('Checking source…') : t('Review module')}
            </Button>
          </>
        )}
      >
        {hold && (
          <Notice tone="warning">
            {t('Configuration changes are paused until the gateway state is verified.')}
          </Notice>
        )}
        {editing && <p className="mono">{editing.identifier}</p>}
        {editing?.restricted && (
          <p>{t('Editing a local copy does not change the Git repository.')}</p>
        )}
        <p className="hint">
          {t(
            'Review runs module initialization on the gateway, without saving it. Use trusted JavaScript only.',
          )}
        </p>
        <div className="filter-row">
          <FileField
            id={id}
            label={t('Load .js or .mjs')}
            accept=".js,.mjs"
            onChange={upload}
            disabled={busy}
          />
          <Button variant="outline" onClick={() => load(STRATEGY_MODULE_TEMPLATE)} disabled={busy}>
            {t('Insert template')}
          </Button>
        </div>
        {file && (
          <p role="status" className="hint">
            {t('Loaded {file}', { file })}
          </p>
        )}
        {importFailed && !reading && !replace && (
          <p role="status">{t('Load a file or edit the source before reviewing it.')}</p>
        )}
        <Failure error={failure} title={t('Cannot prepare this revision')} />
        <Diagnostics items={feedback.diagnostics} />
        <div data-slot="module-source-editor">
          <CodeEditor
            label={t('Strategy JavaScript source')}
            value={source}
            onChange={edit}
            readOnly={busy}
            language="javascript"
            error={feedback.error ?? undefined}
            onSubmitShortcut={check}
          />
        </div>
        <fieldset className="stack-sm" disabled={busy}>
          <legend className="label">{t('Existing aliases')}</legend>
          <div className="between">
            <CheckField
              checked={moveLatest}
              label={t('Move latest if the strategy exists')}
              onChange={(e) => setMoveLatest(e.target.checked)}
            />
            <CheckField
              checked={moveTag}
              label={t('Move the version tag if it is in use')}
              onChange={(e) => setMoveTag(e.target.checked)}
            />
          </div>
        </fieldset>
        <p className="hint">
          {t('Review shortcut')}: <kbd>Ctrl</kbd> {t('or')} <kbd>⌘</kbd> + <kbd>Enter</kbd> ·{' '}
          {t('A running instance keeps its existing code until refresh.')}
        </p>
      </Modal>
      {replace && (
        <ConfirmDialog
          title={t('Replace editor contents')}
          action={t('Replace source')}
          summary={t('Discard the current source in this editor? The registry will not change.')}
          onConfirm={async () => replaceSource(replace.value, replace.name)}
          onClose={() => {
            setReplace(undefined);
            setImportFailed(false);
          }}
        />
      )}
      {review?.review && (
        <ConfirmDialog
          configWrite
          title={t('Stage this revision')}
          action={t('Stage revision')}
          summary={resourceLabel(review.module.name) + ' · ' + resourceLabel(review.module.tag)}
          destructive={review.review.aliases.some((a) => !!a.previous)}
          expireOnConflict
          size="default"
          onClose={() => setReview(undefined)}
          onConfirm={(beforeSend) =>
            stage.mutateAsync({
              beforeSend,
              source,
              ...choices,
              identifier: editing?.identifier,
              review: review.review!.key,
            })
          }
          onSuccess={(result) => staged(result.module)}
        >
          <p>{t('Update the registry now. The gateway loads this code on refresh or restart.')}</p>
          <Facts
            rows={[
              [t('New SHA-256'), <Digest key="new" value={review.module.hash} full />],
              [
                t('Current latest'),
                review.review.latestHash ? (
                  <Digest key="current" value={review.review.latestHash} />
                ) : (
                  t('New strategy')
                ),
              ],
              [
                t('Current tag target'),
                review.review.tagHash ? (
                  <Digest key="tag" value={review.review.tagHash} />
                ) : (
                  t('New tag')
                ),
              ],
            ]}
          />
          <SourceOrigin origin={review.module.origin} contract={review.module.contract} />
          {editing?.restricted && review.module.origin.kind === 'local' && (
            <p>
              {t('This name belongs to a Git source. Local edits also require a token to read.')}
            </p>
          )}
          <AliasReview aliases={review.review.aliases} affected={review.review.affected} />
        </ConfirmDialog>
      )}
    </>
  );
}
