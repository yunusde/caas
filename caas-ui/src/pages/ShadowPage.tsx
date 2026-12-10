import { useMemo, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  FlaskConical,
  Loader2,
  PauseCircle,
  Pencil,
  RefreshCw,
  Rocket,
  RotateCcw,
  SlidersHorizontal,
  Trash2,
  X,
  XCircle,
} from 'lucide-react';
import type { EndpointLookup } from '../App';
import { api } from '../api/client';
import type { CacheRule, EndpointProfile, ProxyInfo, RuleWithStats } from '../api/types';
import { MethodBadge, PhaseBadge, ServiceBadge } from '../components/Badges';
import { ProxyGroupSection } from '../components/ProxyGroupSection';
import { RuleEditorModal } from '../components/RuleEditorModal';
import { EmptyState, LoadingPanel, SectionHeader } from '../components/States';
import { useI18n } from '../context/I18nContext';
import { useToast } from '../context/ToastContext';
import { describeStatusReason, formatDuration, formatNumber, formatRatePct, formatRelativeTime } from '../utils/format';
import { buildProxyLookup, groupItemsByProxy } from '../utils/proxyGrouping';
import {
  DEFAULT_SHADOW_READINESS_CONFIG,
  evaluateShadowReadiness,
  useShadowReadinessConfig,
} from '../utils/shadowReadiness';

interface ShadowPageProps {
  rules: RuleWithStats[];
  endpoints?: EndpointProfile[];
  proxies: ProxyInfo[];
  loading: boolean;
  onRefresh: () => Promise<void>;
  onNavigateToSuggestions: () => void;
  onInspectEndpoint: (target: EndpointLookup) => void;
}

export function ShadowPage({
  rules,
  endpoints = [],
  proxies,
  loading,
  onRefresh,
  onNavigateToSuggestions,
  onInspectEndpoint,
}: ShadowPageProps) {
  const { t } = useI18n();
  const { notify } = useToast();
  const [editingRule, setEditingRule] = useState<CacheRule | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [showReadinessConfig, setShowReadinessConfig] = useState(false);
  const [collapsedProxies, setCollapsedProxies] = useState<Record<string, boolean>>({});
  const { config: readinessConfig, updateConfig: updateReadinessConfig, resetConfig: resetReadinessConfig } =
    useShadowReadinessConfig();
  const [busyMap, setBusyMap] = useState<Record<string, string>>({});

  const proxyLookup = useMemo(() => buildProxyLookup(proxies, endpoints), [proxies, endpoints]);

  const shadowRules = useMemo(
    () =>
      rules
        .filter((r) => r.rule.phase === 'shadow')
        .sort((a, b) => {
          const aTotal = a.stats.shadow_match + a.stats.shadow_mismatch;
          const bTotal = b.stats.shadow_match + b.stats.shadow_mismatch;
          return bTotal - aTotal;
        }),
    [rules],
  );

  const shadowGroups = useMemo(
    () =>
      groupItemsByProxy(shadowRules, proxyLookup, (item) => ({
        serviceId: item.rule.service_id,
        method: item.rule.method,
        routeTemplate: item.rule.route_template || item.rule.path_pattern,
        weight: item.stats.shadow_match + item.stats.shadow_mismatch,
      })),
    [shadowRules, proxyLookup],
  );

  const endpointRpmByKey = useMemo(() => {
    const map = new Map<string, number>();
    for (const ep of endpoints) {
      map.set(`${ep.service_id}|${ep.method.toUpperCase()}|${ep.route_template}`, ep.requests_per_minute);
    }
    return map;
  }, [endpoints]);

  const getEndpointRpm = (rule: CacheRule): number | undefined => {
    const key = `${rule.service_id}|${rule.method.toUpperCase()}|${rule.route_template || rule.path_pattern}`;
    return endpointRpmByKey.get(key);
  };

  const summary = useMemo(() => {
    let matches = 0;
    let mismatches = 0;
    let demoted = 0;
    let readyCount = 0;
    for (const r of shadowRules) {
      matches += r.stats.shadow_match;
      mismatches += r.stats.shadow_mismatch;
      if (r.rule.status_reason) demoted += 1;
      if (
        evaluateShadowReadiness(r.rule, r.stats, {
          requestsPerMinute: getEndpointRpm(r.rule),
          config: readinessConfig,
        }).isReady
      ) {
        readyCount += 1;
      }
    }
    const total = matches + mismatches;
    return {
      total,
      accuracy: total > 0 ? matches / total : 0,
      demoted,
      readyCount,
    };
  }, [shadowRules, endpointRpmByKey, readinessConfig]);

  const handlePromote = async (r: RuleWithStats) => {
    const id = r.rule.rule_id;
    setBusyMap((prev) => ({ ...prev, [id]: 'promote' }));
    try {
      await api.promoteRule(id);
      notify(
        'success',
        t('shadow.toastPromotedTitle'),
        t('shadow.toastPromotedDesc', {
          method: r.rule.method,
          route: r.rule.route_template || r.rule.path_pattern,
        }),
      );
      await onRefresh();
    } catch (err) {
      notify('error', t('shadow.toastPromoteFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
    }
  };

  const handleDelete = async (r: RuleWithStats) => {
    const id = r.rule.rule_id;
    setBusyMap((prev) => ({ ...prev, [id]: 'delete' }));
    try {
      await api.deleteRule(id);
      notify('info', t('shadow.toastDeleted'), `${r.rule.method} ${r.rule.route_template || r.rule.path_pattern}`);
      setConfirmDeleteId(null);
      await onRefresh();
    } catch (err) {
      notify('error', t('shadow.toastDeleteFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
    }
  };

  const handleDemoteToProxy = async (r: RuleWithStats) => {
    const id = r.rule.rule_id;
    setBusyMap((prev) => ({ ...prev, [id]: 'pause' }));
    try {
      await api.rollbackRule(id, {
        target_phase: 'paused',
        reason: 'manual_demote_to_proxy',
      });
      notify(
        'info',
        t('shadow.toastDemotedTitle'),
        t('shadow.toastDemotedDesc', {
          method: r.rule.method,
          route: r.rule.route_template || r.rule.path_pattern,
        }),
      );
      await onRefresh();
    } catch (err) {
      notify('error', t('shadow.toastDemoteFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
    }
  };

  const handleDismissNotice = async (r: RuleWithStats) => {
    const id = r.rule.rule_id;
    setBusyMap((prev) => ({ ...prev, [id]: 'dismiss' }));
    try {
      await api.updateRule(id, { status_reason: '' });
      notify('info', t('shadow.toastNoticeDismissed'), `${r.rule.method} ${r.rule.route_template || r.rule.path_pattern}`);
      await onRefresh();
    } catch (err) {
      notify('error', t('shadow.toastNoticeFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
    }
  };

  if (loading && rules.length === 0) {
    return <LoadingPanel label={t('shadow.loading')} />;
  }

  return (
    <div className="space-y-5">
      <SectionHeader
        title={t('shadow.title')}
        subtitle={t('shadow.subtitle')}
        actions={
          <button
            type="button"
            onClick={() => setShowReadinessConfig((v) => !v)}
            className={`btn-secondary ${showReadinessConfig ? 'ring-1 ring-sky-400 dark:ring-sky-500/60' : ''}`}
          >
            <SlidersHorizontal className="h-3.5 w-3.5" />
            {t('shadow.readinessThresholds')}
          </button>
        }
      />

      {showReadinessConfig && (
        <div className="card space-y-3 p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2 className="text-xs font-semibold text-slate-900 dark:text-slate-100">
                {t('shadow.configTitle')}
              </h2>
              <p className="text-[11px] text-slate-500 dark:text-slate-400">
                {t('shadow.configFormula', {
                  count: formatNumber(
                    Math.min(
                      readinessConfig.maxSamples,
                      Math.max(
                        readinessConfig.minSamples,
                        Math.ceil(5 * readinessConfig.tpsMultiplierSeconds),
                      ),
                    ),
                  ),
                })}
              </p>
            </div>
            <button
              type="button"
              onClick={resetReadinessConfig}
              className="btn-ghost text-xs"
              title={t('shadow.resetTitle')}
            >
              <RotateCcw className="h-3.5 w-3.5" />
              {t('common.resetDefaults')}
            </button>
          </div>

          <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                {t('shadow.tpsMultiplier')}
              </label>
              <input
                type="number"
                min={0}
                max={86400}
                step={30}
                value={readinessConfig.tpsMultiplierSeconds}
                onChange={(e) =>
                  updateReadinessConfig({
                    tpsMultiplierSeconds: Number(e.target.value),
                  })
                }
                placeholder={String(DEFAULT_SHADOW_READINESS_CONFIG.tpsMultiplierSeconds)}
                className="input-field w-full font-mono"
              />
            </div>

            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                {t('shadow.minSamples')}
              </label>
              <input
                type="number"
                min={1}
                max={100000}
                step={10}
                value={readinessConfig.minSamples}
                onChange={(e) =>
                  updateReadinessConfig({
                    minSamples: Number(e.target.value),
                  })
                }
                className="input-field w-full font-mono"
              />
            </div>

            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                {t('shadow.maxSamples')}
              </label>
              <input
                type="number"
                min={readinessConfig.minSamples}
                max={1000000}
                step={500}
                value={readinessConfig.maxSamples}
                onChange={(e) =>
                  updateReadinessConfig({
                    maxSamples: Number(e.target.value),
                  })
                }
                className="input-field w-full font-mono"
              />
            </div>

            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                {t('shadow.minAccuracy')}
              </label>
              <input
                type="number"
                min={50}
                max={100}
                step={0.5}
                value={readinessConfig.minAccuracyPct}
                onChange={(e) =>
                  updateReadinessConfig({
                    minAccuracyPct: Number(e.target.value),
                  })
                }
                className="input-field w-full font-mono"
              />
            </div>

            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                {t('shadow.soakMultiplier')}
              </label>
              <input
                type="number"
                min={0}
                max={20}
                step={0.5}
                value={readinessConfig.soakTtlMultiplier}
                onChange={(e) =>
                  updateReadinessConfig({
                    soakTtlMultiplier: Number(e.target.value),
                  })
                }
                className="input-field w-full font-mono"
              />
            </div>
          </div>
        </div>
      )}

      {/* Summary Strip */}
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <SummaryCard label={t('shadow.summary.rules')} value={String(shadowRules.length)} />
        <SummaryCard label={t('shadow.summary.comparisons')} value={formatNumber(summary.total)} />
        <SummaryCard
          label={t('shadow.summary.weightedAccuracy')}
          value={summary.total > 0 ? formatRatePct(summary.accuracy) : '—'}
          tone={summary.accuracy >= 0.95 ? 'emerald' : summary.total > 0 ? 'amber' : 'slate'}
        />
        <SummaryCard
          label={t('shadow.summary.readyToPromote')}
          value={String(summary.readyCount)}
          sub={
            summary.demoted > 0
              ? t('shadow.summary.demotedByBreaker', { count: summary.demoted })
              : t('shadow.summary.thresholdSub', {
                  acc: readinessConfig.minAccuracyPct,
                  tps: readinessConfig.tpsMultiplierSeconds,
                  soak: readinessConfig.soakTtlMultiplier,
                })
          }
          tone={summary.demoted > 0 ? 'rose' : 'sky'}
        />
      </div>

      {shadowRules.length === 0 ? (
        <EmptyState
          title={t('shadow.emptyTitle')}
          description={t('shadow.emptyDesc')}
          icon={FlaskConical}
          action={
            <button type="button" onClick={onNavigateToSuggestions} className="btn-primary">
              {t('shadow.goToSuggestions')}
            </button>
          }
        />
      ) : (
        <div className="space-y-5">
          {shadowGroups.map((group) => (
            <ProxyGroupSection
              key={group.id}
              groupId={group.id}
              proxy={group.proxy}
              services={group.services}
              count={group.items.length}
              collapsed={Boolean(collapsedProxies[group.id])}
              onToggle={() =>
                setCollapsedProxies((prev) => ({ ...prev, [group.id]: !prev[group.id] }))
              }
              variant="list"
            >
              {group.items.map((item) => {
            const { rule, stats } = item;
            const readiness = evaluateShadowReadiness(rule, stats, {
              requestsPerMinute: getEndpointRpm(rule),
              config: readinessConfig,
              t,
            });
            const { totalSamples, accuracyPct, isReady: isReadyToPromote, notReadyReason, badgeText } = readiness;
            const busy = busyMap[rule.rule_id];
            const isDemoted = Boolean(rule.status_reason);

            const barColor =
              totalSamples === 0
                ? 'bg-slate-300 dark:bg-slate-600'
                : accuracyPct >= 95
                  ? 'bg-emerald-500'
                  : accuracyPct >= 85
                    ? 'bg-amber-500'
                    : 'bg-rose-500';

            const accuracyText =
              totalSamples === 0
                ? 'text-slate-500 dark:text-slate-400'
                : accuracyPct >= 95
                  ? 'text-emerald-600 dark:text-emerald-300'
                  : accuracyPct >= 85
                    ? 'text-amber-600 dark:text-amber-300'
                    : 'text-rose-600 dark:text-rose-300';

            return (
              <div
                key={`${group.id}:${rule.rule_id}`}
                className={`card overflow-hidden ${
                  isDemoted ? 'border-amber-300 dark:border-amber-500/45' : ''
                }`}
              >
                <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-200 bg-surface-850/70 px-5 py-3.5 dark:border-slate-800/80 dark:bg-surface-850/60">
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <MethodBadge method={rule.method} />
                    <button
                      type="button"
                      onClick={() =>
                        onInspectEndpoint({
                          serviceId: rule.service_id,
                          method: rule.method,
                          routeTemplate: rule.route_template || rule.path_pattern,
                        })
                      }
                      className="truncate text-left font-mono text-sm font-semibold text-slate-900 underline-offset-2 transition hover:text-sky-600 hover:underline dark:text-slate-100 dark:hover:text-sky-300"
                      title={t('suggestions.inspectTooltip')}
                    >
                      {rule.route_template || rule.path_pattern}
                    </button>
                    <ServiceBadge serviceId={rule.service_id} />
                    <PhaseBadge phase={rule.phase} />
                    {isReadyToPromote ? (
                      <span className="inline-flex items-center rounded-full border border-emerald-200 bg-emerald-50 px-2 py-0.5 text-[10px] font-semibold text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300">
                        {t('common.ready')}
                      </span>
                    ) : (
                      <span
                        className="inline-flex items-center rounded-full border border-amber-200 bg-amber-50 px-2 py-0.5 text-[10px] font-semibold text-amber-700 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-300"
                        title={notReadyReason}
                      >
                        {badgeText}
                      </span>
                    )}
                    <span className="font-mono text-[10px] text-slate-500">v{rule.version}</span>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => setEditingRule(rule)}
                      className="btn-secondary"
                    >
                      <Pencil className="h-3.5 w-3.5" />
                      {t('common.edit')}
                    </button>

                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => void handleDemoteToProxy(item)}
                      className="btn-amber"
                      title={t('shadow.demoteToProxyTitle')}
                    >
                      {busy === 'pause' ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      ) : (
                        <PauseCircle className="h-3.5 w-3.5" />
                      )}
                      {t('shadow.demoteToProxy')}
                    </button>

                    {confirmDeleteId === rule.rule_id ? (
                      <div className="flex items-center gap-1.5">
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => handleDelete(item)}
                          className="btn-danger"
                        >
                          {busy === 'delete' ? (
                            <Loader2 className="h-3.5 w-3.5 animate-spin" />
                          ) : (
                            <Trash2 className="h-3.5 w-3.5" />
                          )}
                          {t('common.confirm')}
                        </button>
                        <button
                          type="button"
                          onClick={() => setConfirmDeleteId(null)}
                          className="btn-ghost"
                        >
                          {t('common.cancel')}
                        </button>
                      </div>
                    ) : (
                      <button
                        type="button"
                        disabled={Boolean(busy)}
                        onClick={() => setConfirmDeleteId(rule.rule_id)}
                        className="btn-ghost text-slate-500 hover:text-rose-600 dark:text-slate-400 dark:hover:text-rose-300"
                        title={t('shadow.deleteRuleTitle')}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    )}

                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => handlePromote(item)}
                      className={
                        isReadyToPromote
                          ? 'btn-emerald'
                          : 'btn-secondary border-dashed text-slate-600 hover:border-amber-300 hover:text-amber-800 dark:text-slate-400 dark:hover:border-amber-500/45 dark:hover:text-amber-200'
                      }
                      title={
                        isReadyToPromote
                          ? t('shadow.promoteReadyTitle')
                          : t('shadow.promoteForceTitle', { reason: notReadyReason })
                      }
                    >
                      {busy === 'promote' ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      ) : (
                        <Rocket className="h-3.5 w-3.5" />
                      )}
                      {isReadyToPromote ? t('shadow.promoteToLive') : t('shadow.forcePromote')}
                    </button>
                  </div>
                </div>

                <div className="space-y-4 p-5">
                  {isDemoted && (() => {
                    const desc = describeStatusReason(
                      rule.status_reason,
                      {
                        driftRate: stats.canary_drift,
                        maxDriftRate: rule.max_drift_rate,
                        sampleCount: stats.canary_match + stats.canary_mismatch,
                        ttlSeconds: rule.ttl_seconds,
                      },
                      t,
                    );
                    return (
                      <div className="flex items-start justify-between gap-2.5 rounded-lg border border-amber-300 bg-amber-50 px-3.5 py-2.5 text-xs text-amber-900 dark:border-amber-500/40 dark:bg-amber-950/30 dark:text-amber-200">
                        <div className="flex items-start gap-2.5">
                          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
                          <div className="space-y-1">
                            <p className="font-semibold text-amber-950 dark:text-amber-100">{desc.title}</p>
                            <p className="leading-relaxed text-amber-900/90 dark:text-amber-200/90">{desc.detail}</p>
                            {desc.guidance && (
                              <p className="text-[11px] text-amber-800/85 dark:text-amber-300/85">{desc.guidance}</p>
                            )}
                          </div>
                        </div>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => void handleDismissNotice(item)}
                          className="shrink-0 rounded-md p-1 text-amber-700/75 transition hover:bg-amber-200/60 hover:text-amber-950 disabled:opacity-40 dark:text-amber-300/75 dark:hover:bg-amber-500/20 dark:hover:text-amber-100"
                          title={t('common.dismissMessage')}
                          aria-label={t('common.dismissMessage')}
                        >
                          {busy === 'dismiss' ? (
                            <Loader2 className="h-3.5 w-3.5 animate-spin" />
                          ) : (
                            <X className="h-3.5 w-3.5" />
                          )}
                        </button>
                      </div>
                    );
                  })()}

                  {/* Accuracy Progress Section */}
                  <div className="space-y-2">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                      <div className="flex items-center gap-4">
                        <span className="flex items-center gap-1.5 text-emerald-600 dark:text-emerald-300">
                          <CheckCircle2 className="h-3.5 w-3.5" />
                          <span className="font-mono font-semibold">{formatNumber(stats.shadow_match)}</span>{' '}
                          <span className="text-slate-500 dark:text-slate-400">{t('shadow.matches')}</span>
                        </span>
                        <span className="flex items-center gap-1.5 text-rose-600 dark:text-rose-300">
                          <XCircle className="h-3.5 w-3.5" />
                          <span className="font-mono font-semibold">{formatNumber(stats.shadow_mismatch)}</span>{' '}
                          <span className="text-slate-500 dark:text-slate-400">{t('shadow.mismatches')}</span>
                        </span>
                        <span className="text-[11px] text-slate-500 dark:text-slate-400">
                          {t('shadow.samples')}{' '}
                          <span className="font-mono font-medium text-slate-900 dark:text-slate-200">
                            {formatNumber(totalSamples)} / {formatNumber(readiness.minSamples)}
                          </span>
                          {readiness.remainingSamples > 0 ? (
                            <span className="ml-1.5 font-mono text-amber-600 dark:text-amber-300">
                              {t('shadow.moreNeeded', { count: formatNumber(readiness.remainingSamples) })}
                            </span>
                          ) : (
                            <span className="ml-1.5 font-medium text-emerald-600 dark:text-emerald-400">
                              {t('shadow.targetMet')}
                            </span>
                          )}
                          {readiness.effectiveTps > 0 && (
                            <span className="ml-1.5 font-mono text-[10px] text-slate-400 dark:text-slate-500">
                              @ {readiness.effectiveTps.toFixed(1)} TPS
                            </span>
                          )}
                        </span>
                      </div>
                      <span className={`font-mono text-sm font-bold ${accuracyText}`}>
                        {totalSamples > 0
                          ? t('shadow.accuracyPct', { pct: accuracyPct.toFixed(1) })
                          : t('shadow.awaitingSamples')}
                      </span>
                    </div>

                    <div className="h-2.5 w-full overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800/90">
                      <div
                        className={`h-full rounded-full transition-all duration-500 ${barColor}`}
                        style={{ width: `${Math.max(totalSamples > 0 ? 2 : 0, Math.min(100, accuracyPct))}%` }}
                      />
                    </div>
                  </div>

                  {/* Policy Metadata */}
                  <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-slate-500 dark:text-slate-400">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="rounded border border-slate-200 bg-surface-850 px-2 py-0.5 font-mono text-slate-700 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-300">
                        TTL {formatDuration(rule.ttl_seconds)}
                      </span>
                      <span className="inline-flex items-center gap-1 rounded border border-slate-200 bg-surface-850 px-2 py-0.5 font-mono text-slate-700 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-300">
                        <RefreshCw className="h-3 w-3 text-sky-600 dark:text-sky-400" />
                        {rule.enable_background_refresh
                          ? `SWR ${formatDuration(rule.refresh_interval_seconds)}`
                          : t('shadow.swrOff')}
                      </span>
                      <span className="rounded border border-slate-200 bg-surface-850 px-2 py-0.5 font-mono text-slate-700 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-300">
                        {t('shadow.soakMeta', {
                          elapsed: formatDuration(readiness.elapsedSoakSeconds),
                          required: formatDuration(readiness.requiredSoakSeconds),
                        })}
                      </span>
                      <span className="rounded border border-slate-200 bg-surface-850 px-2 py-0.5 font-mono text-slate-700 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-300">
                        {t('shadow.canaryMeta', {
                          rate: formatRatePct(rule.canary_sample_rate),
                          max: formatRatePct(rule.max_drift_rate),
                        })}
                      </span>
                      <span className="rounded border border-slate-200 bg-surface-850 px-2 py-0.5 font-mono text-slate-500 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-400">
                        {t('shadow.patternMeta', { pattern: rule.path_pattern })}
                      </span>
                    </div>
                    <span>{t('common.updated', { time: formatRelativeTime(stats.updated_at || rule.updated_at, t) })}</span>
                  </div>
                </div>
              </div>
            );
          })}
            </ProxyGroupSection>
          ))}
        </div>
      )}

      <RuleEditorModal
        open={editingRule !== null}
        mode="edit"
        initialRule={editingRule}
        onClose={() => setEditingRule(null)}
        onSaved={() => {
          void onRefresh();
        }}
      />
    </div>
  );
}

function SummaryCard({
  label,
  value,
  sub,
  tone = 'slate',
}: {
  label: string;
  value: string;
  sub?: string;
  tone?: 'emerald' | 'amber' | 'rose' | 'sky' | 'slate';
}) {
  const color = {
    emerald: 'text-emerald-600 dark:text-emerald-300',
    amber: 'text-amber-600 dark:text-amber-300',
    rose: 'text-rose-600 dark:text-rose-300',
    sky: 'text-sky-600 dark:text-sky-300',
    slate: 'text-slate-900 dark:text-slate-100',
  }[tone];

  return (
    <div className="card-muted px-4 py-3">
      <p className="text-[11px] font-medium text-slate-500 dark:text-slate-400">{label}</p>
      <p className={`mt-1 font-mono text-lg font-bold ${color}`}>{value}</p>
      {sub && <p className="mt-0.5 text-[10px] text-slate-500">{sub}</p>}
    </div>
  );
}
