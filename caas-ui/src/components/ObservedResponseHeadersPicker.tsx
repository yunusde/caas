import { Sparkles } from 'lucide-react';
import type { ObservedResponseHeader } from '../api/types';
import { useI18n } from '../context/I18nContext';
import { formatNumber } from '../utils/format';

interface ObservedResponseHeadersPickerProps {
  headers: ObservedResponseHeader[];
  selectedHeaders: string[];
  onToggleHeader: (headerName: string, nextSelected: boolean) => void;
  onSelectVolatile?: (volatileNames: string[]) => void;
  disabled?: boolean;
}

export function parseHeaderList(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean);
}

export function toggleHeaderInRaw(raw: string, headerName: string, nextSelected: boolean): string {
  const targetLower = headerName.trim().toLowerCase();
  const current = parseHeaderList(raw);
  const filtered = current.filter((h) => h.toLowerCase() !== targetLower);
  if (nextSelected) {
    filtered.push(headerName.trim());
  }
  return filtered.join(', ');
}

export function mergeHeadersIntoRaw(raw: string, additions: string[]): string {
  const current = parseHeaderList(raw);
  const seen = new Set(current.map((h) => h.toLowerCase()));
  const next = [...current];
  for (const h of additions) {
    const trimmed = h.trim();
    if (!trimmed) continue;
    const lower = trimmed.toLowerCase();
    if (!seen.has(lower)) {
      seen.add(lower);
      next.push(trimmed);
    }
  }
  return next.join(', ');
}

export function ObservedResponseHeadersPicker({
  headers,
  selectedHeaders,
  onToggleHeader,
  onSelectVolatile,
  disabled = false,
}: ObservedResponseHeadersPickerProps) {
  const { t } = useI18n();

  if (headers.length === 0) {
    return (
      <p className="mt-2 text-[11px] text-slate-500 dark:text-slate-400">
        {t('respHeaders.empty')}
      </p>
    );
  }

  const selectedSet = new Set(selectedHeaders.map((h) => h.trim().toLowerCase()));
  const volatileHeaders = headers.filter((h) => h.suggested_ignore || h.change_rate > 0);

  return (
    <div className="mt-3 overflow-hidden rounded-lg border border-slate-200/90 bg-surface-900/70 dark:border-slate-800 dark:bg-surface-950/70">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200/80 px-3 py-2 dark:border-slate-800">
        <span className="text-[11px] font-semibold text-slate-700 dark:text-slate-300">
          {t('respHeaders.observedTitle', { count: headers.length })}
        </span>
        {onSelectVolatile && volatileHeaders.length > 0 && (
          <button
            type="button"
            disabled={disabled}
            onClick={() => onSelectVolatile(volatileHeaders.map((h) => h.name))}
            className="inline-flex items-center gap-1 rounded-md border border-amber-300 bg-amber-50 px-2 py-0.5 text-[10px] font-semibold text-amber-900 transition hover:bg-amber-100 disabled:opacity-50 dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-200 dark:hover:bg-amber-500/25"
          >
            <Sparkles className="h-3 w-3" />
            {t('respHeaders.selectAllVolatile')} ({volatileHeaders.length})
          </button>
        )}
      </div>

      <div className="max-h-56 overflow-y-auto">
        <table className="w-full text-left text-[11px]">
          <thead className="sticky top-0 bg-surface-850/95 text-[10px] uppercase tracking-wide text-slate-500 backdrop-blur-sm dark:bg-surface-900/95 dark:text-slate-400">
            <tr>
              <th className="w-8 px-3 py-1.5" />
              <th className="px-2 py-1.5 font-semibold">{t('respHeaders.colHeader')}</th>
              <th className="px-2 py-1.5 font-semibold">{t('respHeaders.colChangeRate')}</th>
              <th className="px-2 py-1.5 font-semibold">{t('respHeaders.colCardinality')}</th>
              <th className="hidden px-2 py-1.5 font-semibold sm:table-cell">{t('respHeaders.colSample')}</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-200/60 dark:divide-slate-800/70">
            {headers.map((hdr) => {
              const checked = selectedSet.has(hdr.name.toLowerCase());
              const pct = Math.min(100, Math.max(0, hdr.change_rate * 100));
              const rateColor =
                pct >= 50
                  ? 'text-rose-700 dark:text-rose-300'
                  : pct > 0
                    ? 'text-amber-700 dark:text-amber-300'
                    : 'text-emerald-700 dark:text-emerald-400';
              const barColor =
                pct >= 50
                  ? 'bg-rose-500'
                  : pct > 0
                    ? 'bg-amber-500'
                    : 'bg-emerald-500/70';

              return (
                <tr
                  key={hdr.name}
                  onClick={() => {
                    if (!disabled) onToggleHeader(hdr.name, !checked);
                  }}
                  className={`cursor-pointer transition ${
                    checked
                      ? 'bg-amber-50/60 hover:bg-amber-50 dark:bg-amber-500/10 dark:hover:bg-amber-500/15'
                      : 'hover:bg-slate-100/70 dark:hover:bg-slate-800/40'
                  }`}
                >
                  <td className="px-3 py-1.5" onClick={(e) => e.stopPropagation()}>
                    <input
                      type="checkbox"
                      checked={checked}
                      disabled={disabled}
                      onChange={(e) => onToggleHeader(hdr.name, e.target.checked)}
                      className="h-3.5 w-3.5 rounded border-slate-300 bg-white text-amber-600 focus:ring-amber-500/40 dark:border-slate-600 dark:bg-surface-950 dark:text-amber-500"
                    />
                  </td>
                  <td className="px-2 py-1.5">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="font-mono font-medium text-slate-900 dark:text-slate-100">
                        {hdr.name}
                      </span>
                      {hdr.suggested_ignore && (
                        <span className="inline-flex items-center gap-0.5 rounded border border-amber-200 bg-amber-50 px-1 py-0.2 text-[9px] font-semibold text-amber-800 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-300">
                          <Sparkles className="h-2.5 w-2.5" />
                          {t('respHeaders.suggestedBadge')}
                        </span>
                      )}
                    </div>
                  </td>
                  <td className="px-2 py-1.5">
                    <div className="flex items-center gap-2">
                      <div className="h-1.5 w-14 overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800">
                        <div
                          className={`h-full rounded-full ${barColor}`}
                          style={{ width: `${pct > 0 ? Math.max(pct, 6) : 0}%` }}
                        />
                      </div>
                      <span className={`font-mono font-semibold ${rateColor}`}>
                        {pct.toFixed(1)}%
                      </span>
                    </div>
                  </td>
                  <td className="px-2 py-1.5 font-mono text-slate-600 dark:text-slate-400">
                    {formatNumber(hdr.distinct_values)} / {formatNumber(hdr.observations)}
                  </td>
                  <td
                    className="hidden max-w-[180px] truncate px-2 py-1.5 font-mono text-[10px] text-slate-500 dark:text-slate-400 sm:table-cell"
                    title={hdr.sample_value || ''}
                  >
                    {hdr.sample_value || '—'}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </div>
  );
}
