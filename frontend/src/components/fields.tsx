'use client';
import { useHydrated } from '@/lib/hooks/use-hydrated';

import { useLocale } from './providers/locale-provider';
import {
  useId,
  useEffect,
  useState,
  useRef,
  useLayoutEffect,
  type ComponentProps,
  type ReactNode,
} from 'react';
import { AlertCircle, Eye, EyeOff, ChevronDown } from 'lucide-react';
import { Button } from './ui/button';
import { Input } from './ui/input';
import { Label } from './ui/label';

type FieldProps = {
  label: string;
  hint?: ReactNode;
  error?: string;
  secret?: boolean;
} & Omit<ComponentProps<'input'>, 'children'>;

export function Field({
  label,
  hint,
  error,
  secret = false,
  id,
  required,
  type,
  ...props
}: FieldProps) {
  const generated = useId();
  const { t, label: message } = useLocale();
  const [visible, setVisible] = useState(false);
  const name = id ?? generated;
  const hintId = hint ? name + '-hint' : undefined;
  const errorId = error ? name + '-error' : undefined;
  return (
    <div className="field">
      <Label htmlFor={name}>
        {label}
        {required && <span aria-hidden> *</span>}
      </Label>
      <div className="flex items-center gap-2">
        <Input
          {...props}
          type={secret ? (visible ? 'text' : 'password') : type}
          required={required}
          autoComplete={secret ? 'new-password' : props.autoComplete}
          spellCheck={secret ? false : props.spellCheck}
          id={name}
          aria-invalid={!!error}
          aria-describedby={[hintId, errorId].filter(Boolean).join(' ') || undefined}
        />
        {secret && (
          <Button
            variant="outline"
            size="icon"
            aria-label={t('Show {field}', { field: label })}
            aria-pressed={visible}
            onClick={() => setVisible(!visible)}
          >
            {visible ? <EyeOff aria-hidden /> : <Eye aria-hidden />}
          </Button>
        )}
      </div>
      {hint && (
        <div className="hint" id={hintId}>
          {hint}
        </div>
      )}
      {error && (
        <span className="field-error" id={errorId}>
          <AlertCircle aria-hidden />
          {message(error)}
        </span>
      )}
    </div>
  );
}

// The OS select owns the value, keyboard behavior and picker. Its closed
// caption cannot wrap even when the entire revision is needed for review.
// Mirror the actual selected label after React applies the value and options.
export function Choice(props: Omit<ComponentProps<'select'>, 'ref'>) {
  const disabled = !useHydrated() || props.disabled;
  const native = useRef<HTMLSelectElement>(null);
  const caption = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    if (!caption.current || !native.current) return;
    const label = native.current.selectedOptions[0]?.label ?? '';
    if (caption.current.textContent !== label) caption.current.textContent = label;
  });
  if (props.multiple || (props.size ?? 0) > 1) return <select {...props} disabled={disabled} />;
  return (
    <div className="choice">
      <select {...props} disabled={disabled} ref={native} />
      <span className="choice-face" aria-hidden>
        <span ref={caption} />
        <ChevronDown aria-hidden />
      </span>
    </div>
  );
}

export function SelectField({
  label,
  id,
  hint,
  error,
  required,
  ...props
}: ComponentProps<'select'> & {
  label: string;
  hint?: ReactNode;
  error?: string;
}) {
  const { label: message } = useLocale();
  const generated = useId();
  const name = id ?? generated;
  return (
    <div className="field">
      <Label htmlFor={name}>
        {label}
        {required && <span aria-hidden> *</span>}
      </Label>
      <Choice
        {...props}
        required={required}
        id={name}
        aria-invalid={!!error}
        aria-describedby={hint || error ? name + '-note' : undefined}
      />
      {(hint || error) && (
        <div className="hint" id={name + '-note'}>
          {hint}
          {error && (
            <span className="field-error">
              <AlertCircle aria-hidden />
              {message(error)}
            </span>
          )}
        </div>
      )}
    </div>
  );
}

export function CheckField({
  label,
  ...props
}: Omit<ComponentProps<'input'>, 'type'> & { label: ReactNode }) {
  const ready = useHydrated();
  return (
    <label className="check">
      <input type="checkbox" {...props} disabled={!ready || props.disabled} />
      <span>{label}</span>
    </label>
  );
}

// A validation row inserted between pointerdown and click can move the
// intended control. Publish blur feedback after the press (or cancel);
// keyboard navigation and submit validation remain independent.
export function useFieldVisits() {
  const [visited, setVisited] = useState<ReadonlySet<string>>(() => new Set());
  const pointer = useRef<number | null>(null);
  const queued = useRef(new Set<string>());
  useEffect(() => {
    const listeners = new AbortController();
    const options = { capture: true, signal: listeners.signal };
    let frame: number | undefined;
    function begin(event: PointerEvent) {
      if (!event.isPrimary) return;
      if (frame !== undefined) cancelAnimationFrame(frame);
      frame = undefined;
      pointer.current = event.pointerId;
    }
    function finish(event?: PointerEvent) {
      if (
        pointer.current === null ||
        (event && pointer.current !== event.pointerId) ||
        frame !== undefined
      )
        return;
      frame = requestAnimationFrame(() => {
        frame = undefined;
        pointer.current = null;
        const names = queued.current;
        if (!names.size) return;
        queued.current = new Set();
        setVisited((old) => new Set([...old, ...names]));
      });
    }
    document.addEventListener('pointerdown', begin, options);
    document.addEventListener('pointerup', finish, options);
    document.addEventListener('pointercancel', finish, options);
    window.addEventListener('blur', () => finish(), { signal: listeners.signal });
    return () => {
      listeners.abort();
      if (frame !== undefined) cancelAnimationFrame(frame);
    };
  }, []);
  function visit(name: string) {
    if (visited.has(name)) return;
    if (pointer.current !== null) queued.current.add(name);
    else setVisited((old) => new Set(old).add(name));
  }
  return { visited, visit };
}

export type FieldErrors = Record<string, string>;
export function focusInvalid(form: HTMLElement) {
  requestAnimationFrame(() => {
    const first =
      form.querySelector<HTMLElement>(
        '[aria-invalid=true]:is(input,textarea,select,[contenteditable=true])',
      ) ?? form.querySelector<HTMLElement>('[data-error-summary]');
    if (!first?.isConnected) return;
    // Focus alone neither reveals associated text nor scrolls an input
    // that already had focus when the validation summary appeared.
    first.focus({ preventScroll: true });
    const options = { block: 'nearest', inline: 'nearest' } as const;
    first.closest('.field')?.scrollIntoView(options);
    // Keep the control visible even if the whole field cannot fit.
    first.scrollIntoView(options);
  });
}

export function FormError({
  errors,
  title = 'Check the form',
}: {
  errors: FieldErrors;
  title?: string;
}) {
  const { t, label } = useLocale();
  const count = Object.keys(errors).length;
  if (!count) return null;
  return (
    <div className="notice danger" role="alert" tabIndex={-1} data-error-summary>
      <AlertCircle aria-hidden />
      <div>
        <strong>{label(title)}</strong>
        <p>{t('{count} fields need attention.', { count })}</p>
      </div>
    </div>
  );
}

export function Filters({
  search,
  label,
  placeholder,
  change,
  children,
}: {
  search: string;
  label: string;
  placeholder?: string;
  change: (value: string) => void;
  children?: ReactNode;
}) {
  return (
    <div className="filter-row">
      <Field
        type="search"
        label={label}
        placeholder={placeholder}
        value={search}
        onChange={(e) => change(e.target.value)}
      />
      {children}
    </div>
  );
}

export function FileField({
  id,
  label,
  accept,
  disabled,
  onChange,
}: {
  id: string;
  label: string;
  accept: string;
  disabled?: boolean;
  onChange: ComponentProps<'input'>['onChange'];
}) {
  const { t } = useLocale();
  const ready = useHydrated();
  return (
    <div className="field">
      <Label htmlFor={id}>{label}</Label>
      <div className="file-picker">
        <input
          type="file"
          id={id}
          accept={accept}
          onChange={onChange}
          disabled={!ready || disabled}
        />
        <span aria-hidden className="btn btn--secondary">
          {t('Choose file')}
        </span>
      </div>
    </div>
  );
}
