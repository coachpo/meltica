'use client';
import { useLocale } from '@/components/providers/locale-provider';

import { useId, useState, type ReactNode } from 'react';
import { ArrowDown, ArrowUpDown } from 'lucide-react';
import { Pagination } from './pagination';
import { Choice } from './fields';
import { cn } from '@/lib/utils';
import {
  Table,
  TableHeader,
  TableHead,
  TableBody,
  TableCell,
  TableRow,
  TableCaption,
} from './ui/table';
import { Button } from './ui/button';
import { Label } from './ui/label';

type ColumnOrder = { column: number; descending: boolean };
type RemoteSort<K extends string> = {
  pending: boolean;
  field?: K;
  descending: boolean;
  change: (field: K | undefined, descending: boolean) => void;
};

type Column<T, K extends string> = {
  title: string;
  cell: (row: T) => ReactNode;
  sort?: ((row: T) => string | number) | K;
  width?: string;
  numeric?: boolean;
};

interface RecordsProps<T, K extends string> {
  label: string;
  items: readonly T[];
  identify: (row: T) => string;
  columns: Column<T, K>[];
  remoteSort?: RemoteSort<K>;
  pageSize?: number;
  empty?: ReactNode;
  dense?: boolean;
  labelRowHeader?: boolean;
}

export function Records<T, K extends string = never>({
  label,
  items,
  identify,
  columns,
  pageSize,
  empty,
  dense,
  labelRowHeader,
  remoteSort,
}: RecordsProps<T, K>) {
  const { collator, t } = useLocale();
  const sortId = useId();
  const [localSort, setLocalSort] = useState<ColumnOrder>();
  const sort = remoteSort
    ? remoteSort.field
      ? {
          column: columns.findIndex((c) => c.sort === remoteSort.field),
          descending: remoteSort.descending,
        }
      : undefined
    : localSort;
  function setSort(next?: ColumnOrder) {
    if (!remoteSort) return setLocalSort(next);
    if (remoteSort.pending) return;
    const field = next && columns[next.column]?.sort;
    remoteSort.change(typeof field === 'string' ? field : undefined, !!next?.descending);
  }
  const [paging, setPaging] = useState({ offset: 0, limit: pageSize ?? 25 });
  if (!items.length && empty) return empty;
  const by = sort ? columns[sort.column]?.sort : undefined;
  const sorted =
    typeof by === 'function'
      ? [...items].sort((a, b) => {
          const x = by(a),
            y = by(b);
          const order =
            typeof x === 'number' && typeof y === 'number'
              ? x - y
              : collator.compare(String(x), String(y));
          return sort?.descending ? -order : order;
        })
      : items;
  const { limit } = paging;
  const offset = Math.min(paging.offset, Math.max(0, Math.ceil(items.length / limit) - 1) * limit);
  const rows = pageSize ? sorted.slice(offset, offset + limit) : sorted;
  const sortable = columns.some((col) => col.sort);
  const table = (
    <div className={cn('record-box', dense && 'dense')}>
      {sortable && (
        <div className="mobile-order">
          <Label htmlFor={sortId}>{t('Sort by')}</Label>
          <Choice
            id={sortId}
            aria-disabled={remoteSort?.pending}
            value={sort?.column ?? ''}
            onChange={(e) => {
              setSort(
                e.target.value === ''
                  ? undefined
                  : { column: Number(e.target.value), descending: false },
              );
              setPaging({ ...paging, offset: 0 });
            }}
          >
            <option value="">{t('Original order')}</option>
            {columns.map(
              (col, i) =>
                col.sort && (
                  <option key={i} value={i}>
                    {col.title}
                  </option>
                ),
            )}
          </Choice>
          <Button
            variant="outline"
            size="icon"
            aria-label={t(sort?.descending ? 'Sort ascending' : 'Sort descending')}
            disabled={!sort}
            aria-disabled={remoteSort?.pending || !sort}
            onClick={() => {
              if (sort) {
                setSort({ ...sort, descending: !sort.descending });
                setPaging({ ...paging, offset: 0 });
              }
            }}
          >
            {sort ? (
              <ArrowDown className={sort.descending ? '' : 'rotate-180'} aria-hidden />
            ) : (
              <ArrowUpDown aria-hidden />
            )}
          </Button>
          <span role="status" className="sr-only">
            {sort && t(sort.descending ? 'Descending' : 'Ascending')}
          </span>
        </div>
      )}
      <Table role="table" data-label-header={labelRowHeader || undefined}>
        <TableCaption className="sr-only">{label}</TableCaption>
        <TableHeader role="rowgroup" data-sortable={sortable}>
          <TableRow role="row">
            {/* Column positions, like sort keys, are stable across translations. */}
            {columns.map(({ title, width, sort: sortBy, numeric }, column) => (
              <TableHead
                scope="col"
                role="columnheader"
                aria-label={title}
                key={column}
                style={{ width }}
                data-sortable={!!sortBy}
                data-numeric={numeric}
                aria-sort={
                  sort?.column === column
                    ? sort.descending
                      ? 'descending'
                      : 'ascending'
                    : undefined
                }
              >
                {sortBy ? (
                  <button
                    type="button"
                    aria-disabled={remoteSort?.pending}
                    onClick={() => {
                      setSort({ column, descending: sort?.column === column && !sort.descending });
                      setPaging({ ...paging, offset: 0 });
                    }}
                  >
                    {title}
                    <ArrowDown aria-hidden />
                    <ArrowUpDown aria-hidden />
                  </button>
                ) : (
                  title
                )}
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody role="rowgroup">
          {rows.map((item) => (
            <TableRow key={identify(item)} role="row">
              {columns.map(({ title, cell, numeric }, index) => {
                const Cell = index === 0 ? TableHead : TableCell;
                return (
                  <Cell
                    key={index}
                    scope={index === 0 ? 'row' : undefined}
                    role={index === 0 ? 'rowheader' : 'cell'}
                    data-numeric={numeric}
                  >
                    <span className="cell-label" aria-hidden>
                      {title}
                    </span>
                    <div className="cell-value">{cell(item)}</div>
                  </Cell>
                );
              })}
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  );
  if (!pageSize) return table;
  return (
    <Pagination
      label={label}
      result={{ total: items.length }}
      offset={offset}
      limit={limit}
      onChange={(offset, limit) => setPaging({ offset, limit })}
    >
      {table}
    </Pagination>
  );
}

export function Facts({ rows }: { rows: [string, ReactNode][] }) {
  const { t } = useLocale();

  return (
    <dl className="facts">
      {rows.map(([term, value], index) => (
        <div key={index}>
          <dt>{term}</dt>
          <dd>{value ?? t('Not reported')}</dd>
        </div>
      ))}
    </dl>
  );
}
