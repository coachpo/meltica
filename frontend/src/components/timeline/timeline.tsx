'use client';
import {
  memo,
  useEffect,
  useImperativeHandle,
  type Ref,
  useId,
  useMemo,
  useRef,
  useState,
  type PointerEvent,
} from 'react';
import {
  ChevronLeft,
  ChevronRight,
  Minus,
  Plus,
  Ruler,
  SlidersHorizontal,
  Undo2,
} from 'lucide-react';
import { useLocale } from '@/components/providers/locale-provider';
import { contractUnit, feedName, simulationEventName } from '@/lib/markets';
import { Records } from '@/components/records';
import { Button } from '@/components/ui/button';
import { CheckField } from '@/components/fields';
import { Empty, Notice } from '@/components/feedback';
import type { Presentation } from '@/lib/locale';
import type { MarketSpan, SimulationFill } from '@/lib/types';
import {
  clip,
  track,
  stepFill,
  eventIndex,
  selectedRange,
  type Selection,
  nearest,
  project,
  viewport,
  type Point,
  type Domain,
  type Metric,
  type Track,
  type TimelineSource,
} from './projection';
import { TimeRange } from './time-range';
import './timeline.css';

export interface Series {
  metric: Metric;
  label: string;
  unit: string;
  optional?: boolean;
}
type CursorPoint = Point | { point: Point; fill: string };

// Only a few event identities and display choices leave the viewer. Do not
// retain a second copy of the input series or re-render the report on hover.
export interface TimelineView {
  selection?: Selection;
  focus?: CursorPoint;
  shown: ReadonlySet<Metric>;
  showFills: boolean;
}

export interface TimelineControls {
  snapshot: () => TimelineView;
  inspect: () => void;
}

interface Chart {
  source: TimelineSource;
  title: string;
  timeBase: string;
  points: readonly Point[];
  series: Series[];
  gaps: readonly MarketSpan[];
  fills?: readonly SimulationFill[];
  controls?: Ref<TimelineControls>;
  initial?: TimelineView;
  inspectOnOpen?: true | string;
}
const none: SimulationFill[] = [];
const dragThreshold = 9;
export function Timeline({ points, gaps, fills = none, source, ...options }: Chart) {
  const { t } = useLocale();
  const data = useMemo(() => {
    try {
      return track(points, gaps, fills, source);
    } catch {
      return undefined;
    }
  }, [points, gaps, fills, source]);
  if (!data) return <Notice tone="danger">{t('Event times are out of order.')}</Notice>;
  if (!points.length) return <Empty title={t('No observations to plot.')} />;
  return <Viewer source={source} {...options} data={data} />;
}

type Scale = ReturnType<typeof viewport>;
type Curve = ReturnType<typeof project>;

function timeLabels(scale: Scale, date: Presentation['date']) {
  const { min, max, width } = scale;
  const span = max - min;
  if (!span) return [];
  function label(at: number) {
    if (span >= 86400000) return date(at, 'short');
    const clock = date(at, 'time');
    return span < 60000 ? clock + '.' + String(at % 1000).padStart(3, '0') : clock;
  }
  const left = label(min),
    right = label(max);
  if (left === right)
    return [
      { at: min, text: date(min) },
      { at: max, text: date(max) },
    ];
  const ticks = [{ at: min, text: left }];
  // Do not put an endpoint at the centre, or round a half millisecond
  // onto a visibly different position when zoomed into adjacent trades.
  const middle = Math.round(scale.at(0.5));
  if (width > 520 && Math.abs(scale.x(middle) - width / 2) <= 0.5) {
    const text = label(middle);
    if (text !== left && text !== right) ticks.push({ at: middle, text });
  }
  ticks.push({ at: max, text: right });
  return ticks;
}

function trackHeight(metric: Metric) {
  return metric === 'price' ? 170 : metric === 'volume' ? 64 : 104;
}

const AxisBounds = memo(function AxisBounds({
  series,
  curves,
}: {
  series: Series[];
  curves: ReadonlyMap<Metric, Curve>;
}) {
  const { t, amount } = useLocale();
  return (
    <details className="plot-controls">
      <summary>
        <Ruler aria-hidden /> {t('Axis bounds')}
      </summary>
      <div className="plot-bounds stack-sm">
        <p className="hint">
          {t('Scale endpoints include visible fill prices and any zero baseline.')}
        </p>
        <Records
          dense
          label={t('Exact axis bounds')}
          items={series.filter(({ metric }) => curves.has(metric))}
          identify={(row) => row.metric}
          columns={[
            { title: t('Series'), cell: (row) => row.label + ' · ' + row.unit },
            {
              title: t('Axis top'),
              numeric: true,
              cell: (row) => amount(curves.get(row.metric)?.top),
            },
            {
              title: t('Axis bottom'),
              numeric: true,
              cell: (row) => amount(curves.get(row.metric)?.bottom),
            },
          ]}
        />
      </div>
    </details>
  );
});

// Compare only the short display labels, never use their rounding to
// calculate a plotted coordinate. Both supported locales use decimal dots.
function tickValue(label: string) {
  return Number(label.replace(/[≈,]/g, ''));
}

const Geometry = memo(function Geometry({
  data,
  scale,
  curve,
  metric,
  current,
  selectedFill,
}: {
  data: Track;
  scale: Scale;
  curve: Curve;
  metric: Metric;
  current: Point;
  selectedFill?: SimulationFill;
}) {
  const { summary, t, amount } = useLocale();
  const height = trackHeight(metric);
  const shading = useMemo(
    () =>
      data.gaps.map((gap, n) =>
        gap.to > scale.min && gap.from <= scale.max ? (
          <rect
            key={n}
            className="plot-gap"
            x={scale.x(gap.from)}
            y={0}
            width={Math.max(2, scale.x(gap.to) - scale.x(gap.from))}
            height={height}
          />
        ) : null,
      ),
    [data.gaps, scale, height],
  );
  const labels = useMemo(() => {
    if (!curve) return;
    const top = summary(curve.top, 10);
    const bottom = summary(curve.bottom, 10);
    if (curve.top === curve.bottom) return { top };
    const inverted = metric === 'drawdownPct';
    const span = tickValue(top) - tickValue(bottom);
    if (inverted ? span < 0 : span > 0) return { top, bottom };
    // Two rounded bounds can collapse or reverse. Show a relative scale
    // using the exact difference computed before pixel projection.
    const delta = summary(curve.delta, 10);
    return inverted
      ? { top: '0', bottom: delta, base: curve.top }
      : { top: delta, bottom: '0', base: curve.bottom };
  }, [curve, metric, summary]);
  if (!curve || !labels) return <div className="hint">{t('No values in this view.')}</div>;
  const { top, bottom, base } = labels;
  const value = current[metric];
  return (
    <>
      {base !== undefined && (
        <div className="hint">{t('Axis relative to {base}', { base: amount(base) })}</div>
      )}
      <div className="plot-geometry" data-series={metric} style={{ height }}>
        <svg
          role="presentation"
          aria-hidden="true"
          focusable="false"
          width="100%"
          height={height}
          viewBox={`0 0 ${scale.width} ${height}`}
          preserveAspectRatio="none"
        >
          {shading}
          {curve.zero !== undefined && (
            <line className="plot-zero" x1={0} x2={scale.width} y1={curve.zero} y2={curve.zero} />
          )}
          {/* A volume bar stops at the observed value; round caps would
              add height even to a zero-volume bar. */}
          <path
            d={curve.line}
            className="plot-trace"
            fill="none"
            strokeLinecap={metric === 'volume' ? 'butt' : 'round'}
            strokeLinejoin="round"
            vectorEffect="non-scaling-stroke"
          />
          {curve.dots && (
            <path
              d={curve.dots}
              className="plot-single"
              strokeLinecap="round"
              vectorEffect="non-scaling-stroke"
            />
          )}
          {value !== undefined && metric !== 'volume' && !selectedFill && (
            <circle
              className="plot-reading"
              cx={scale.x(current.time)}
              cy={curve.markerY(value)}
              r={4}
            />
          )}
          {curve.count > 0 && (
            <g fillOpacity={curve.dense ? 0.72 : 1}>
              <path d={curve.buys} className="plot-buy" />
              <path d={curve.sells} className="plot-sell" />
            </g>
          )}
          {selectedFill && curve.count > 0 && (
            <circle
              className="plot-chosen"
              cx={scale.x(selectedFill.time)}
              cy={curve.markerY(selectedFill.price)}
              r={5}
              fill="none"
            />
          )}
        </svg>
        <div className="plot-y" aria-hidden>
          <span>{top}</span>
          {bottom !== undefined && <span>{bottom}</span>}
        </div>
      </div>
    </>
  );
});

function Viewer({
  source,
  data,
  title,
  timeBase,
  series,
  controls,
  initial,
  inspectOnOpen,
}: { data: Track } & Omit<Chart, 'points' | 'fills' | 'gaps'>) {
  const ui = useLocale();
  const { t, amount, date, label } = ui;
  const { points, markers, byIndex } = data;
  const id = useId();
  const [chosen] = useState(() =>
    typeof inspectOnOpen === 'string'
      ? markers.find((m) => m.fill.id === inspectOnOpen)
      : undefined,
  );
  const [selection, setSelection] = useState<Selection | undefined>(() => {
    if (!chosen || !initial?.selection) return initial?.selection;
    const match = selectedRange(points, initial.selection);
    if (match && chosen.index >= match.start && chosen.index <= match.end) return initial.selection;
    // An explicit fill outside the old window must be visible.
    return undefined;
  });
  const [focus, setFocus] = useState<CursorPoint | undefined>(() =>
    chosen ? { point: points[chosen.index], fill: chosen.fill.id } : initial?.focus,
  );
  const cursor = useRef<HTMLInputElement>(null);
  const moment = useRef<HTMLTimeElement>(null);
  function focusCursor() {
    const node = cursor.current?.disabled ? moment.current : cursor.current;
    node?.focus({ preventScroll: true });
    node?.scrollIntoView({ block: 'center' });
  }
  useEffect(() => {
    if (inspectOnOpen) focusCursor();
  }, [inspectOnOpen]);
  const mixed = useMemo(
    () => points.some((p) => p.kind === 'market') && points.some((p) => p.kind !== 'market'),
    [points],
  );
  const [shown, setShown] = useState(() => {
    const visible = new Set(
      initial?.shown ?? series.filter((row) => !row.optional).map((row) => row.metric),
    );
    if (chosen) visible.add('price');
    return visible;
  });
  const [showFills, toggleFills] = useState(chosen ? true : (initial?.showFills ?? true));
  useImperativeHandle(
    controls,
    () => ({
      snapshot: () => ({ selection, focus, shown, showFills }),
      inspect: focusCursor,
    }),
    [selection, focus, shown, showFills],
  );
  const length = points.length;
  const matched = useMemo(() => selection && selectedRange(points, selection), [selection, points]);
  const range = useMemo(() => matched ?? clip(0, length, length), [matched, length]);
  const { start, end } = range;
  // A touch can turn into a browser scroll. Only release on the plot
  // commits a new cursor; cancellation keeps the exact prior fill and
  // the snapshot used when switching tabs.
  const [sweep, setSweep] = useState<{ start: Point; current: Point }>();
  const inspected = sweep?.current ?? focus;
  const target = inspected && 'point' in inspected ? inspected.point : inspected;
  const targetIndex = target && eventIndex(points, target);
  const targetLost =
    !!target && (targetIndex === undefined || targetIndex < start || targetIndex > end);
  const selected = targetLost ? end : (targetIndex ?? end);
  const fillID = inspected && 'fill' in inspected && !targetLost ? inspected.fill : undefined;
  const current = points[selected];
  const eventLabel =
    source === 'archive' ? feedName(current.kind, ui) : simulationEventName(current.kind, ui);
  const visible = series.filter((s) => shown.has(s.metric));
  const span = end - start + 1;
  const plot = useRef<HTMLDivElement>(null);
  const [width, resize] = useState(900);
  const drag = useRef<{ id: number; point: Point; x: number } | null>(null);
  const anchor = sweep && eventIndex(points, sweep.start);
  const activeMarkers = useMemo(
    () => markers.filter((m) => m.index >= start && m.index <= end),
    [markers, start, end],
  );
  const scale = useMemo(() => viewport(points, range, width), [width, range, points]);
  const instant = scale.min === scale.max;
  // Geometry and the accessible bounds table share one projection per
  // visible series. Moving the cursor does not scan the data again.
  const curves = useMemo(() => {
    const active = new Map<Metric, Curve>();
    if (!instant) {
      for (const metric of shown)
        active.set(metric, project(data, range, scale, metric, trackHeight(metric), showFills));
    }
    return active;
  }, [data, range, scale, shown, showFills, instant]);
  const selectedX = scale.x(current.time);
  const selectedFills = byIndex.get(selected) ?? none;
  const fillPosition = fillID ? selectedFills.findIndex((f) => f.id === fillID) : 0;
  const fill = selectedFills[fillPosition];
  const units = series.find((s) => s.metric === 'volume')?.unit ?? '';
  const fillUnit = units === t('Contracts') ? contractUnit(t, fill?.quantity) : units;
  const currency = series.find((s) => s.metric === 'price')?.unit ?? '';
  const execution = fill
    ? amount(fill.quantity) + ' ' + fillUnit + ' @ ' + amount(fill.price) + ' ' + currency
    : '';
  const fee = fill ? t('Fee') + ': ' + amount(fill.fee) + ' ' + fill.feeAsset : '';
  const fillText = fill ? [fill.id, label(fill.side), execution, fee].join(' · ') : '';
  useEffect(() => {
    if (instant) return;
    const el = plot.current!;
    const listener = new ResizeObserver(([entry]) =>
      resize(Math.max(1, Math.floor(entry.contentRect.width))),
    );
    listener.observe(el);
    return () => listener.disconnect();
  }, [instant]);

  function selectDomain(next: Domain) {
    setSelection({ first: points[next.start], last: points[next.end] });
  }
  function shift(direction: number) {
    const next = clip(start + direction * Math.ceil(span / 2), span, length);
    selectDomain(next);
    setFocus(points[next.start + (selected - start)]);
  }
  function zoom(multiplier: number) {
    const next = Math.max(2, Math.round(span * multiplier));
    if (next >= length) setSelection(undefined);
    else selectDomain(clip(selected - Math.floor(next / 2), next, length));
    if (!focus || targetLost) setFocus(current);
  }
  function indexAt(e: PointerEvent<HTMLDivElement>) {
    // Labels and exact values sit above each track. Reading or selecting
    // them must not move the cursor. Only a drag begun on the plot may
    // continue through the surrounding text under pointer capture.
    if (!drag.current && !(e.target instanceof SVGElement)) return;
    const rect = plot.current!.getBoundingClientRect();
    if (!drag.current && (e.clientX < rect.left || e.clientX > rect.right)) return;
    return nearest(points, range, scale.at((e.clientX - rect.left) / rect.width));
  }
  function beginDrag(e: PointerEvent<HTMLDivElement>) {
    if (drag.current || e.button !== 0 || !e.isPrimary) return;
    const index = indexAt(e);
    if (index === undefined) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    drag.current = { id: e.pointerId, x: e.clientX, point: points[index] };
    if (e.pointerType !== 'touch') setSweep({ start: points[index], current: points[index] });
  }
  function release(e: PointerEvent<HTMLDivElement>) {
    if (drag.current?.id !== e.pointerId) return;
    drag.current = null;
    setSweep(undefined);
  }
  function goNextMarker(step: 1 | -1) {
    const dest = stepFill(activeMarkers, selected, step, fill?.id);
    if (dest) {
      setFocus({ point: points[dest.index], fill: dest.fill.id });
      if (activeMarkers.length === 1) requestAnimationFrame(focusCursor);
    }
  }
  const timestamps = useMemo(() => timeLabels(scale, date), [scale, date]);
  const readout = visible
    .map((s) => s.label + ' ' + amount(current[s.metric]) + ' ' + s.unit)
    .join(' · ');
  const markerLabel = t('{count} fills', { count: activeMarkers.length });
  const canStepFill =
    activeMarkers.length > 1 || (activeMarkers.length === 1 && activeMarkers[0].index !== selected);
  return (
    <section aria-labelledby={id} className="trace-view stack-sm">
      <div className="between">
        <div className="stack-sm">
          <h3 id={id}>{title}</h3>
          <span className="hint">{timeBase}</span>
        </div>
        <div className="cluster plot-actions">
          <Button
            size="icon"
            aria-label={t('Pan earlier')}
            title={t('Pan earlier')}
            variant="outline"
            disabled={!start}
            onClick={() => shift(-1)}
          >
            <ChevronLeft aria-hidden />
          </Button>
          <Button
            size="icon"
            aria-label={t('Pan later')}
            title={t('Pan later')}
            variant="outline"
            disabled={end === length - 1}
            onClick={() => shift(1)}
          >
            <ChevronRight aria-hidden />
          </Button>
          <Button
            size="icon"
            aria-label={t('Zoom in')}
            title={t('Zoom in')}
            variant="outline"
            disabled={span <= 2}
            onClick={() => zoom(0.5)}
          >
            <Plus aria-hidden />
          </Button>
          <Button
            size="icon"
            aria-label={t('Zoom out')}
            title={t('Zoom out')}
            variant="outline"
            disabled={span === length}
            onClick={() => zoom(2)}
          >
            <Minus aria-hidden />
          </Button>
          <Button
            variant="ghost"
            size="icon"
            aria-label={t('Reset view')}
            title={t('Reset view')}
            onClick={() => {
              setFocus(undefined);
              setSelection(undefined);
            }}
            disabled={!selection && focus === undefined}
          >
            <Undo2 aria-hidden />
          </Button>
        </div>
      </div>
      <div className="between plot-options">
        <details className="plot-controls">
          <summary>
            <SlidersHorizontal aria-hidden /> {t('Visible series')}
          </summary>
          <div className="cluster">
            {series.map((s) => (
              <CheckField
                key={s.metric}
                checked={shown.has(s.metric)}
                disabled={shown.has(s.metric) && shown.size === 1}
                label={s.label}
                onChange={(e) => {
                  const updated = new Set(shown);
                  if (e.target.checked) updated.add(s.metric);
                  else updated.delete(s.metric);
                  setShown(updated);
                }}
              />
            ))}
            {markers.length > 0 && (
              <CheckField
                label={t('Fill markers')}
                checked={showFills}
                disabled={!shown.has('price')}
                onChange={(e) => toggleFills(e.target.checked)}
              />
            )}
          </div>
        </details>
        <TimeRange
          points={points}
          range={range}
          requested={selection && 'from' in selection ? selection : undefined}
          onSelect={(bounds, next) => {
            setSelection(bounds);
            setFocus(points[next.start]);
            requestAnimationFrame(focusCursor);
          }}
        />
        {!instant && <AxisBounds series={series} curves={curves} />}
        <div className="cluster hint">
          {t(
            mixed
              ? '{visible} of {total} events including valuations'
              : '{visible} of {total} observations',
            { visible: span, total: length },
          )}
        </div>
        {data.unplaced > 0 && (
          <Notice tone="warning">
            {t('No corresponding market event for {count} fills. They remain in the ledger.', {
              count: data.unplaced,
            })}
          </Notice>
        )}
        {markers.length > 0 && (
          <div className="between plot-markers">
            <div className="cluster plot-key">
              <strong>{markerLabel}</strong>
              {showFills && shown.has('price') && (
                <>
                  <span className="plot-buy">{t('Buy')}</span>
                  <span className="plot-sell">{t('Sell')}</span>
                </>
              )}
            </div>
            <div className="cluster">
              <Button
                size="sm"
                variant="outline"
                disabled={!canStepFill}
                onClick={() => goNextMarker(-1)}
              >
                {t('Previous fill')}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={!canStepFill}
                onClick={() => goNextMarker(1)}
              >
                {t('Next fill')}
              </Button>
            </div>
          </div>
        )}
      </div>
      {selection && !matched ? (
        <Notice tone="warning" announce>
          {t('The selected interval is no longer loaded. Showing all loaded events.')}
        </Notice>
      ) : targetLost || fillPosition < 0 ? (
        <Notice tone="warning" announce>
          {t('The selected event is no longer loaded. Check the visible time and sequence.')}
        </Notice>
      ) : null}
      <div className="plot-cursor">
        <div className="between mono" id={id + '-event'}>
          <time tabIndex={-1} ref={moment} dateTime={new Date(current.time).toISOString()}>
            {date(current.time)}
          </time>
          <span>
            {eventLabel} · {current.sequence}
          </span>
        </div>
        <input
          type="range"
          className="plot-slider"
          ref={cursor}
          aria-label={t('Inspect event')}
          aria-valuetext={[date(current.time), eventLabel, current.sequence, readout, fillText]
            .filter(Boolean)
            .join(' · ')}
          value={selected}
          min={start}
          max={end}
          disabled={span === 1}
          onChange={(e) => setFocus(points[Number(e.target.value)])}
        />
      </div>
      {markers.length > 0 && (
        <div
          className="plot-detail"
          aria-label={t('Fills at event')}
          role="group"
          aria-atomic="true"
          aria-live={fillID && activeMarkers.length > 1 ? 'polite' : 'off'}
        >
          {fill ? (
            <div className="plot-execution">
              <span className="sr-only">{date(current.time)}</span>
              <strong className={fill.side === 'BUY' ? 'plot-buy' : 'plot-sell'}>
                {label(fill.side)}
              </strong>
              <span className="mono">{execution}</span>
              <span className="hint">{fee}</span>
              <code>{fill.id}</code>
              {selectedFills.length > 1 && (
                <span className="hint">
                  {t('Fill {index} of {count} at this event', {
                    index: fillPosition + 1,
                    count: selectedFills.length,
                  })}
                </span>
              )}
            </div>
          ) : (
            <span className="hint">{t('No fills at the selected event.')}</span>
          )}
        </div>
      )}
      {instant ? (
        <div className="stack-sm">
          <dl className="plot-values" aria-label={t('Values at this event')}>
            {visible.map((row) => (
              <div key={row.metric}>
                <dt className="label">
                  {row.label} · {row.unit}
                </dt>
                <dd className="mono" data-value={row.metric}>
                  {amount(current[row.metric])}
                </dd>
              </div>
            ))}
          </dl>
          <p className="hint">
            {t(
              span === 1
                ? 'One event in this view. Expand the range to compare values.'
                : 'These events share a timestamp. Use the slider to inspect each one.',
            )}
          </p>
          {data.gaps.some((g) => g.from <= current.time && current.time < g.to) && (
            <p className="warning">{t('This event is recorded within an unverified interval.')}</p>
          )}
        </div>
      ) : (
        <>
          <div className="plot-stage">
            <div
              className="plot-hitbox"
              onPointerDown={beginDrag}
              onPointerMove={(e) => {
                if (!e.isPrimary) return;
                const begin = drag.current;
                if (begin) {
                  if (e.pointerId !== begin.id) return;
                  // Avoid a flash while scrolling, but follow a drag back to
                  // its starting point once the horizontal sweep has begun.
                  if (
                    !sweep &&
                    e.pointerType === 'touch' &&
                    Math.abs(e.clientX - begin.x) <= dragThreshold
                  )
                    return;
                } else {
                  // After a native text drag WebKit can deliver the new primary
                  // press as a button transition on pointermove. A movement
                  // with a held button (button === -1) must not start a zoom.
                  if (e.pointerType === 'mouse' && e.button === 0 && e.buttons === 1)
                    return beginDrag(e);
                  if (e.pointerType === 'touch' || e.buttons !== 0) return;
                }
                const index = indexAt(e);
                if (index === undefined) return;
                if (begin) setSweep({ start: begin.point, current: points[index] });
                else setFocus(points[index]);
              }}
              onPointerUp={(e) => {
                const begin = drag.current;
                if (!begin || begin.id !== e.pointerId) return;
                const origin = eventIndex(points, begin.point);
                const index = indexAt(e);
                if (index !== undefined && origin !== undefined) {
                  if (Math.abs(e.clientX - begin.x) > dragThreshold && index !== origin) {
                    selectDomain({ start: Math.min(origin, index), end: Math.max(origin, index) });
                  }
                  setFocus(points[index]);
                }
                release(e);
              }}
              onLostPointerCapture={release}
              onPointerCancel={release}
            >
              {visible.map((row) => (
                <div key={row.metric} className="plot-pane">
                  <div className="between">
                    <span className="label">
                      {row.label} · {row.unit}
                    </span>
                    <span className="mono" data-value={row.metric}>
                      {amount(current[row.metric])}
                    </span>
                  </div>
                  <Geometry
                    data={data}
                    scale={scale}
                    curve={curves.get(row.metric)}
                    metric={row.metric}
                    current={current}
                    selectedFill={row.metric === 'price' && showFills ? fill : undefined}
                  />
                </div>
              ))}
              <div className="plot-overlay" ref={plot} aria-hidden>
                <div className="plot-guide" style={{ left: (selectedX / width) * 100 + '%' }} />
                {anchor !== undefined && points[anchor] && (
                  <div
                    className="plot-sweep"
                    style={{
                      left: (Math.min(scale.x(points[anchor].time), selectedX) / width) * 100 + '%',
                      width:
                        (Math.abs(scale.x(points[anchor].time) - selectedX) / width) * 100 + '%',
                    }}
                  />
                )}
              </div>
            </div>
            <div className="between plot-time hint">
              {timestamps.map(({ at, text }) => (
                <time key={at} dateTime={new Date(at).toISOString()}>
                  {text}
                </time>
              ))}
            </div>
          </div>
          <div className="stack-sm hint">
            <p>
              {t(
                'UTC · Hover or tap to inspect. Drag across time to zoom. Use the slider to step through simultaneous events.',
              )}
            </p>
            <p>
              {t(
                'Lines retain first, last and extreme values per pixel. Volume bars show event size, not a bucket total.',
              )}
            </p>
            {markers.length > 0 && (
              <p>
                {t(
                  'Markers show execution prices. They can overlap at this scale. Step through fills to see the exact values.',
                )}
              </p>
            )}
            {data.gaps.length > 0 && (
              <p className="warning">{t('Shaded spans are unverified. The lines stop at gaps.')}</p>
            )}
          </div>
        </>
      )}
    </section>
  );
}
