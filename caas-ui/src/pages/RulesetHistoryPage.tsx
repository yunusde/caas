import { useMemo, useState } from 'react';
import {
  ArrowRight,
  Eraser,
  History,
  Pencil,
  PlusCircle,
  Rocket,
  RotateCcw,
  Search,
  Server,
  ShieldAlert,
  Trash2,
} from 'lucide-react';
import type { EndpointLookup } from '../App';
import type { RulesetHistoryEntry } from '../api/types';
import { MethodBadge, ServiceBadge } from '../components/Badges';
import { EmptyState, LoadingPanel, SectionHeader } from '../components/States';
import { useI18n } from '../context/I18nContext';
import type { TranslationKey } from '../i18n';
import { formatClockTime, formatRelativeTime } from '../utils/format';

interface RulesetHistoryPageProps {
  entries: RulesetHistoryEntry[];
  rulesetVersion: number;
  loading: boolean;
  onInspectEndpoint: (target: EndpointLookup) => void;
}

const ACTION_META: Record<
  string,
  { labelKey: TranslationKey; icon: typeof History; badgeClass: string; dotClass: string }
> = {
  rule_created: {
    labelKey: 'history.action.rule_created',
    icon: PlusCircle,
    badgeClass:
      'border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-500/35 dark:bg-sky-500/15 dark:text-sky-300',
    dotClass: 'bg-sky-500',
  },
  rule_updated: {
    labelKey: 'history.action.rule_updated',
    icon: Pencil,
    badgeClass:
      'border-indigo-200 bg-indigo-50 text-indigo-700 dark:border-indigo-500/35 dark:bg-indigo-500/15 dark:text-indigo-300',
    dotClass: 'bg-indigo-500',
  },
  rule_promoted: {
    labelKey: 'history.action.rule_promoted',
    icon: Rocket,
    badgeClass:
      'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300',
    dotClass: 'bg-emerald-500',
  },
  rule_rolled_back: {
    labelKey: 'history.action.rule_rolled_back',
    icon: RotateCcw,
    badgeClass:
      'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-300',
    dotClass: 'bg-amber-500',
  },
  rule_purged: {
    labelKey: 'history.action.rule_purged',
    icon: Eraser,
    badgeClass:
      'border-cyan-200 bg-cyan-50 text-cyan-700 dark:border-cyan-500/35 dark:bg-cyan-500/15 dark:text-cyan-300',
    dotClass: 'bg-cyan-500',
  },
  rule_deleted: {
    labelKey: 'history.action.rule_deleted',
    icon: Trash2,
    badgeClass:
      'border-slate-300 bg-slate-100 text-slate-700 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-300',
    dotClass: 'bg-slate-400',
  },
  circuit_breaker_demoted: {
    labelKey: 'history.action.circuit_breaker_demoted',
    icon: ShieldAlert,
    badgeClass:
      'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/35 dark:bg-rose-500/15 dark:text-rose-300',
    dotClass: 'bg-rose-500',
  },
  emergency_pause_all: {
    labelKey: 'history.action.emergency_pause_all',
    icon: ShieldAlert,
    badgeClass:
      'border-rose-300 bg-rose-100 text-rose-800 dark:border-rose-500/50 dark:bg-rose-500/20 dark:text-rose-200',
    dotClass: 'bg-rose-600',
  },
  service_updated: {
    labelKey: 'history.action.service_updated',
    icon: Server,
    badgeClass:
      'border-violet-200 bg-violet-50 text-violet-700 dark:border-violet-500/35 dark:bg-violet-500/15 dark:text-violet-300',
    dotClass: 'bg-violet-500',
  },
  service_deleted: {
    labelKey: 'history.action.service_deleted',
    icon: Trash2,
    badgeClass:
      'border-slate-300 bg-slate-100 text-slate-700 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-300',
    dotClass: 'bg-slate-400',
  },
};

const FIELD_LABEL_KEYS: Record<string, TranslationKey> = {
  phase: 'history.field.phase',
  ttl_seconds: 'history.field.ttl_seconds',
  enable_background_refresh: 'history.field.enable_background_refresh',
  refresh_interval_seconds: 'history.field.refresh_interval_seconds',
  stale_if_error_seconds: 'history.field.stale_if_error_seconds',
  canary_sample_rate: 'history.field.canary_sample_rate',
  max_drift_rate: 'history.field.max_drift_rate',
  cache_key_headers: 'history.field.cache_key_headers',
  include_request_body: 'history.field.include_request_body',
  cache_key_body_fields: 'history.field.cache_key_body_fields',
  purge_epoch: 'history.field.purge_epoch',
  status_reason: 'history.field.status_reason',
  upstream: 'history.field.upstream',
  path_prefix: 'history.field.path_prefix',
  host: 'history.field.host',
};

export function RulesetHistoryPage({
  entries,
  rulesetVersion,
  loading,
  onInspectEndpoint,
}: RulesetHistoryPageProps) {
  const { t } = useI18n();
  const [search, setSearch] = useState('');
  const [serviceFilter, setServiceFilter] = useState('');
  const [actionFilter, setActionFilter] = useState('');

  const services = useMemo(
    () =>
      Array.from(
        new Set(entries.map((e) => e.service_id).filter((s): s is string => Boolean(s))),
      ).sort(),
    [entries],
  );

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return entries.filter((entry) => {
      if (serviceFilter && entry.service_id !== serviceFilter) return false;
      if (actionFilter && entry.action !== actionFilter) return false;
      if (q) {
        const changesText = (entry.changes ?? [])
          .map((c) => `${c.field} ${c.from ?? ''} ${c.to ?? ''}`)
          .join(' ');
        const hay = `v${entry.ruleset_version} ${entry.action} ${entry.actor} ${entry.service_id ?? ''} ${entry.method ?? ''} ${entry.route_template ?? ''} ${entry.summary} ${changesText}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [entries, serviceFilter, actionFilter, search]);

  if (loading && entries.length === 0) {
    return <LoadingPanel label={t('history.loading')} />;
  }

  return (
    <div className="space-y-6">
      <SectionHeader
        title={t('history.title')}
        subtitle={t('history.subtitle')}
        actions={
          <div className="flex items-center gap-2">
            <span className="inline-flex items-center gap-1.5 rounded-lg border border-sky-200 bg-sky-50 px-2.5 py-1 font-mono text-xs font-semibold text-sky-700 dark:border-sky-500/35 dark:bg-sky-500/15 dark:text-sky-300">
              {t('history.currentRuleset', { version: rulesetVersion })}
            </span>
            <span className="inline-flex items-center rounded-lg border border-slate-200 bg-surface-900 px-2.5 py-1 font-mono text-xs text-slate-600 dark:border-slate-700 dark:text-slate-300">
              {t(entries.length === 1 ? 'history.revisionSingle' : 'history.revisionPlural', {
                count: entries.length,
              })}
            </span>
          </div>
        }
      />

      {/* Filter Bar */}
      <div className="card flex flex-wrap items-center gap-3 p-3.5">
        <div className="relative min-w-[220px] flex-1">
          <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t('history.searchPlaceholder')}
            className="input-field w-full pl-8"
          />
        </div>

        <select
          value={serviceFilter}
          onChange={(e) => setServiceFilter(e.target.value)}
          className="input-field"
        >
          <option value="">{t('common.allServices')}</option>
          {services.map((svc) => (
            <option key={svc} value={svc}>
              {svc}
            </option>
          ))}
        </select>

        <select
          value={actionFilter}
          onChange={(e) => setActionFilter(e.target.value)}
          className="input-field"
        >
          <option value="">{t('common.allActions')}</option>
          {Object.entries(ACTION_META).map(([key, meta]) => (
            <option key={key} value={key}>
              {t(meta.labelKey)}
            </option>
          ))}
        </select>

        {(search || serviceFilter || actionFilter) && (
          <button
            type="button"
            onClick={() => {
              setSearch('');
              setServiceFilter('');
              setActionFilter('');
            }}
            className="btn-ghost text-xs"
          >
            {t('common.clearFilters')}
          </button>
        )}
      </div>

      {/* History Timeline */}
      {filtered.length === 0 ? (
        <EmptyState
          icon={History}
          title={entries.length === 0 ? t('history.emptyNoneTitle') : t('history.emptyFilterTitle')}
          description={
            entries.length === 0
              ? t('history.emptyNoneDesc')
              : t('history.emptyFilterDesc')
          }
        />
      ) : (
        <div className="relative space-y-3 before:absolute before:bottom-4 before:left-5 before:top-4 before:w-px before:bg-slate-200 dark:before:bg-slate-800">
          {filtered.map((entry) => {
            const matchedMeta = ACTION_META[entry.action];
            const meta = matchedMeta
              ? { ...matchedMeta, label: t(matchedMeta.labelKey) }
              : {
                  label: entry.action,
                  icon: History,
                  badgeClass:
                    'border-slate-200 bg-slate-100 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300',
                  dotClass: 'bg-slate-400',
                };
            const Icon = meta.icon;
            const changes = entry.changes ?? [];
            const canInspect = Boolean(entry.service_id && entry.method && entry.route_template);

            return (
              <div key={entry.id} className="relative pl-12">
                {/* Timeline Dot */}
                <span
                  className={`absolute left-[15px] top-5 h-2.5 w-2.5 rounded-full ring-4 ring-surface-950 ${meta.dotClass}`}
                />

                <div className="card p-4 transition hover:border-slate-300 dark:hover:border-slate-700">
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="flex flex-wrap items-center gap-2">
                      {/* Ruleset Version Pill */}
                      <span className="inline-flex items-center rounded-md border border-slate-300 bg-slate-900 px-2 py-0.5 font-mono text-xs font-bold text-white dark:border-slate-600 dark:bg-slate-100 dark:text-slate-900">
                        v{entry.ruleset_version}
                      </span>

                      {/* Action Badge */}
                      <span
                        className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-[11px] font-semibold ${meta.badgeClass}`}
                      >
                        <Icon className="h-3 w-3" />
                        {meta.label}
                      </span>

                      {/* Actor Pill */}
                      <span className="rounded-md border border-slate-200 bg-surface-850 px-1.5 py-0.5 font-mono text-[10px] text-slate-600 dark:border-slate-700 dark:bg-surface-950 dark:text-slate-400">
                        {t('history.byActor', { actor: entry.actor })}
                      </span>

                      {entry.rule_version ? (
                        <span className="font-mono text-[11px] text-slate-500 dark:text-slate-400">
                          {t('history.ruleRev', { rev: entry.rule_version })}
                        </span>
                      ) : null}
                    </div>

                    <div className="flex items-center gap-2 text-[11px] text-slate-500 dark:text-slate-400">
                      <span className="font-mono">{formatClockTime(entry.timestamp)}</span>
                      <span>·</span>
                      <span>{formatRelativeTime(entry.timestamp, t)}</span>
                    </div>
                  </div>

                  {/* Target Endpoint / Service */}
                  <div className="mt-2.5 flex flex-wrap items-center gap-2">
                    {entry.service_id && <ServiceBadge serviceId={entry.service_id} />}
                    {entry.method && <MethodBadge method={entry.method} />}
                    {entry.route_template &&
                      (canInspect ? (
                        <button
                          type="button"
                          onClick={() =>
                            onInspectEndpoint({
                              serviceId: entry.service_id,
                              method: entry.method,
                              routeTemplate: entry.route_template,
                            })
                          }
                          className="font-mono text-xs font-semibold text-slate-900 underline-offset-2 hover:text-sky-600 hover:underline dark:text-slate-100 dark:hover:text-sky-300"
                        >
                          {entry.route_template}
                        </button>
                      ) : (
                        <span className="font-mono text-xs font-semibold text-slate-900 dark:text-slate-100">
                          {entry.route_template}
                        </span>
                      ))}
                  </div>

                  {/* Summary */}
                  {entry.summary && (
                    <p className="mt-1.5 text-xs text-slate-600 dark:text-slate-300">{entry.summary}</p>
                  )}

                  {/* Field-Level Diffs */}
                  {changes.length > 0 && (
                    <div className="mt-3 flex flex-wrap gap-2 border-t border-slate-200/80 pt-3 dark:border-slate-800/80">
                      {changes.map((c, idx) => (
                        <div
                          key={`${c.field}-${idx}`}
                          className="inline-flex flex-wrap items-center gap-1.5 rounded-lg border border-slate-200 bg-surface-850 px-2.5 py-1 text-[11px] dark:border-slate-800 dark:bg-surface-950"
                        >
                          <span className="font-medium text-slate-600 dark:text-slate-400">
                            {FIELD_LABEL_KEYS[c.field] ? t(FIELD_LABEL_KEYS[c.field]) : c.field}:
                          </span>
                          {c.from ? (
                            <>
                              <span className="rounded bg-rose-50 px-1.5 py-0.5 font-mono text-[11px] text-rose-700 line-through decoration-rose-400/70 dark:bg-rose-500/10 dark:text-rose-300">
                                {c.from}
                              </span>
                              <ArrowRight className="h-3 w-3 text-slate-400" />
                              <span className="rounded bg-emerald-50 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300">
                                {c.to || '—'}
                              </span>
                            </>
                          ) : (
                            <span className="rounded bg-sky-50 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-sky-700 dark:bg-sky-500/15 dark:text-sky-300">
                              {c.to || '—'}
                            </span>
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
