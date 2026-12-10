import { useMemo, useState } from 'react';
import {
  CheckCircle2,
  ChevronRight,
  Compass,
  Eye,
  EyeOff,
  Loader2,
  Search,
} from 'lucide-react';
import type { EndpointLookup } from '../App';
import { api } from '../api/client';
import type { AuthSafety, EndpointProfile, ProxyInfo } from '../api/types';
import {
  AuthSafetyBadge,
  BlockReasonBadge,
  MethodBadge,
  ServiceBadge,
} from '../components/Badges';
import { ProxyGroupSection } from '../components/ProxyGroupSection';
import { EmptyState, LoadingPanel, SectionHeader } from '../components/States';
import { useI18n } from '../context/I18nContext';
import { useToast } from '../context/ToastContext';
import { formatDuration, formatLatency, formatNumber } from '../utils/format';
import {
  buildProxyLookup,
  groupItemsByProxy,
  resolveProxyIdsForTarget,
  UNASSIGNED_PROXY_ID,
} from '../utils/proxyGrouping';
import { computeRequiredShadowSamples, useShadowReadinessConfig } from '../utils/shadowReadiness';

interface EndpointsPageProps {
  endpoints: EndpointProfile[];
  proxies: ProxyInfo[];
  loading: boolean;
  onRefresh: () => Promise<void>;
  onInspectEndpoint: (target: EndpointLookup) => void;
}

export function EndpointsPage({
  endpoints,
  proxies,
  loading,
  onRefresh,
  onInspectEndpoint,
}: EndpointsPageProps) {
  const { t } = useI18n();
  const { notify } = useToast();
  const [search, setSearch] = useState('');
  const [serviceFilter, setServiceFilter] = useState('');
  const [safetyFilter, setSafetyFilter] = useState<AuthSafety | ''>('');
  const [eligibilityFilter, setEligibilityFilter] = useState<'all' | 'eligible' | 'blocked' | 'hidden'>('all');
  const [collapsedProxies, setCollapsedProxies] = useState<Record<string, boolean>>({});
  const [busyId, setBusyId] = useState<string | null>(null);
  const { config: readinessConfig } = useShadowReadinessConfig();

  const proxyLookup = useMemo(() => buildProxyLookup(proxies, endpoints), [proxies, endpoints]);

  const toggleGroupCollapsed = (groupId: string) => {
    setCollapsedProxies((prev) => ({ ...prev, [groupId]: !prev[groupId] }));
  };

  const services = useMemo(
    () => Array.from(new Set(endpoints.map((e) => e.service_id))).sort(),
    [endpoints],
  );

  const isBlocked = (ep: EndpointProfile) =>
    Boolean(ep.block_reason) ||
    ep.auth_safety === 'personalized_private' ||
    ep.auth_safety === 'explicit_no_cache';

  const counts = useMemo(() => {
    let blocked = 0;
    let hidden = 0;
    let visible = 0;
    for (const ep of endpoints) {
      if (ep.hidden) {
        hidden += 1;
        continue;
      }
      visible += 1;
      if (isBlocked(ep)) blocked += 1;
    }
    return {
      all: visible,
      blocked,
      eligible: visible - blocked,
      hidden,
    };
  }, [endpoints]);

  const handleToggleHidden = async (ep: EndpointProfile, nextHidden: boolean) => {
    setBusyId(ep.id);
    try {
      await api.updateEndpoint(ep.id, { hidden: nextHidden });
      notify(
        'info',
        nextHidden ? t('endpoints.toastHiddenTitle') : t('endpoints.toastUnhiddenTitle'),
        t(nextHidden ? 'endpoints.toastHiddenDesc' : 'endpoints.toastUnhiddenDesc', {
          method: ep.method,
          route: ep.route_template,
        }),
      );
      await onRefresh();
    } catch (err) {
      notify('error', t('endpoints.toastUpdateFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyId(null);
    }
  };

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return endpoints
      .filter((ep) => {
        if (eligibilityFilter === 'hidden') {
          if (!ep.hidden) return false;
        } else {
          if (ep.hidden) return false;
          if (eligibilityFilter === 'blocked' && !isBlocked(ep)) return false;
          if (eligibilityFilter === 'eligible' && isBlocked(ep)) return false;
        }
        if (serviceFilter && ep.service_id !== serviceFilter) return false;
        if (safetyFilter && ep.auth_safety !== safetyFilter) return false;
        if (q) {
          const epProxyIds = resolveProxyIdsForTarget(proxyLookup, {
            serviceId: ep.service_id,
            proxyIds: ep.proxy_ids,
            endpointId: ep.id,
          })
            .filter((id) => id !== UNASSIGNED_PROXY_ID)
            .join(' ');
          const hay = `${ep.method} ${ep.route_template} ${ep.service_id} ${epProxyIds} ${ep.auth_safety} ${ep.block_reason ?? ''}`.toLowerCase();
          if (!hay.includes(q)) return false;
        }
        return true;
      })
      .sort((a, b) => b.total_requests - a.total_requests);
  }, [endpoints, serviceFilter, safetyFilter, eligibilityFilter, search, proxyLookup]);

  const proxyGroups = useMemo(
    () =>
      groupItemsByProxy(filtered, proxyLookup, (ep) => ({
        serviceId: ep.service_id,
        proxyIds: ep.proxy_ids,
        endpointId: ep.id,
        weight: ep.total_requests,
      })),
    [filtered, proxyLookup],
  );

  if (loading && endpoints.length === 0) {
    return <LoadingPanel label={t('endpoints.loading')} />;
  }

  return (
    <div className="space-y-5">
      <SectionHeader
        title={t('endpoints.title')}
        subtitle={t('endpoints.subtitle')}
      />

      {/* Filter Bar */}
      <div className="card flex flex-wrap items-center justify-between gap-3 p-3">
        <div className="flex flex-wrap items-center gap-1.5">
          {[
            { id: 'all' as const, label: t('endpoints.filter.all'), count: counts.all },
            { id: 'eligible' as const, label: t('endpoints.filter.eligible'), count: counts.eligible },
            { id: 'blocked' as const, label: t('endpoints.filter.blocked'), count: counts.blocked },
            { id: 'hidden' as const, label: t('endpoints.filter.hidden'), count: counts.hidden },
          ].map((tab) => (
            <button
              key={tab.id}
              type="button"
              onClick={() => setEligibilityFilter(tab.id)}
              className={`inline-flex items-center gap-1 rounded-lg px-2.5 py-1 text-xs font-medium transition ${
                eligibilityFilter === tab.id
                  ? tab.id === 'blocked'
                    ? 'bg-rose-50 text-rose-700 ring-1 ring-rose-200 dark:bg-rose-500/20 dark:text-rose-300 dark:ring-rose-500/40'
                    : tab.id === 'hidden'
                      ? 'bg-slate-200 text-slate-900 ring-1 ring-slate-300 dark:bg-slate-700/80 dark:text-slate-100 dark:ring-slate-600'
                      : 'bg-sky-50 text-sky-700 ring-1 ring-sky-200 dark:bg-sky-500/20 dark:text-sky-300 dark:ring-sky-500/40'
                  : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-200'
              }`}
            >
              {tab.id === 'hidden' && <EyeOff className="h-3 w-3 opacity-80" />}
              {tab.label}
              <span className="ml-0.5 rounded bg-slate-200/80 px-1.5 py-0.5 font-mono text-[10px] text-slate-700 dark:bg-slate-950/70 dark:text-slate-300">
                {tab.count}
              </span>
            </button>
          ))}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400 dark:text-slate-500" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t('endpoints.searchPlaceholder')}
              className="input-field w-56 pl-8"
            />
          </div>

          <select
            value={safetyFilter}
            onChange={(e) => setSafetyFilter(e.target.value as AuthSafety | '')}
            className="input-field"
          >
            <option value="">{t('endpoints.allAuthSafety')}</option>
            <option value="public">{t('badge.auth.public')}</option>
            <option value="shared_behind_auth">{t('badge.auth.shared_behind_auth')}</option>
            <option value="personalized_private">{t('badge.auth.personalized_private')}</option>
            <option value="unverified_auth">{t('endpoints.unverifiedAuth')}</option>
            <option value="explicit_no_cache">{t('badge.auth.explicit_no_cache')}</option>
          </select>

          {services.length > 0 && (
            <select
              value={serviceFilter}
              onChange={(e) => setServiceFilter(e.target.value)}
              className="input-field font-mono"
            >
              <option value="">{t('common.allServices')}</option>
              {services.map((s) => (
                <option key={s} value={s}>
                  {s}
                </option>
              ))}
            </select>
          )}
        </div>
      </div>

      {/* Grouped Tables by Proxy */}
      {filtered.length === 0 ? (
        <EmptyState
          title={eligibilityFilter === 'hidden' ? t('endpoints.emptyHiddenTitle') : t('endpoints.emptyTitle')}
          description={eligibilityFilter === 'hidden' ? t('endpoints.emptyHiddenDesc') : t('endpoints.emptyDesc')}
          icon={eligibilityFilter === 'hidden' ? EyeOff : Compass}
        />
      ) : (
        <div className="space-y-4">
          {proxyGroups.map((group) => {
            const totalRpm = group.items.reduce((acc, ep) => acc + ep.requests_per_minute, 0);

            return (
              <ProxyGroupSection
                key={group.id}
                groupId={group.id}
                proxy={group.proxy}
                services={group.services}
                count={group.items.length}
                collapsed={Boolean(collapsedProxies[group.id])}
                onToggle={() => toggleGroupCollapsed(group.id)}
                rightMeta={
                  <span className="font-mono">
                    {totalRpm.toFixed(1)} {t('overview.kpi.reqPerMin')}
                  </span>
                }
              >
                <div className="overflow-x-auto">
                  <table className="w-full border-collapse text-left text-xs">
                    <thead>
                      <tr className="border-b border-slate-200 bg-surface-850/80 text-[10px] font-semibold uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-surface-850/70 dark:text-slate-400">
                        <th className="px-4 py-3">{t('endpoints.col.endpoint')}</th>
                        <th className="px-3 py-3">{t('endpoints.col.authSafety')}</th>
                        <th className="px-3 py-3">{t('endpoints.col.policyBlock')}</th>
                        <th className="px-3 py-3 text-right">{t('endpoints.col.requests')}</th>
                        <th className="px-3 py-3 text-right">{t('endpoints.col.keysAuth')}</th>
                        <th className="px-3 py-3 text-right">{t('endpoints.col.stability')}</th>
                        <th className="px-3 py-3 text-right">{t('endpoints.col.latency')}</th>
                        <th className="px-3 py-3 text-right">{t('endpoints.col.changes')}</th>
                        <th className="px-3 py-3" />
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-slate-200 dark:divide-slate-800/70">
                      {group.items.map((ep) => {
                          const blocked = isBlocked(ep);
                          return (
                            <tr
                              key={`${group.id}:${ep.id}`}
                              onClick={() => onInspectEndpoint({ endpointId: ep.id })}
                              className={`cursor-pointer transition ${
                                blocked
                                  ? 'bg-rose-50/50 hover:bg-rose-50 dark:bg-rose-950/10 dark:hover:bg-rose-950/25'
                                  : 'hover:bg-slate-50 dark:hover:bg-slate-800/40'
                              }`}
                            >
                              <td className="px-4 py-3">
                                <div className="flex items-center gap-2">
                                  <MethodBadge method={ep.method} />
                                  <button
                                    type="button"
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      onInspectEndpoint({ endpointId: ep.id });
                                    }}
                                    className="text-left font-mono text-xs font-semibold text-slate-900 underline-offset-2 transition hover:text-sky-600 hover:underline dark:text-slate-100 dark:hover:text-sky-300"
                                  >
                                    {ep.route_template}
                                  </button>
                                </div>
                                <div className="mt-1 flex items-center gap-2">
                                  <ServiceBadge serviceId={ep.service_id} />
                                  <span className="text-[10px] text-slate-500">
                                    {ep.requests_per_minute.toFixed(1)} {t('overview.kpi.reqPerMin')}
                                  </span>
                                </div>
                              </td>

                              <td className="px-3 py-3">
                                <AuthSafetyBadge safety={ep.auth_safety} note={ep.auth_safety_note} compact />
                              </td>

                              <td className="px-3 py-3">
                                {ep.hidden ? (
                                  <span className="inline-flex items-center gap-1 rounded-full border border-slate-300 bg-slate-100 px-2 py-0.5 text-[11px] font-medium text-slate-700 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-300">
                                    <EyeOff className="h-3 w-3" />
                                    {t('endpoints.hiddenBadge')}
                                  </span>
                                ) : ep.block_reason ? (
                                  <BlockReasonBadge reason={ep.block_reason} />
                                ) : blocked ? (
                                  <BlockReasonBadge
                                    reason={
                                      ep.auth_safety === 'personalized_private'
                                        ? t('endpoints.block.personalized')
                                        : t('endpoints.block.noCache')
                                    }
                                  />
                                ) : (() => {
                                  const req = computeRequiredShadowSamples(ep.requests_per_minute, 0, readinessConfig);
                                  return (
                                    <div className="space-y-0.5">
                                      <span className="inline-flex items-center gap-1 text-[11px] text-emerald-700 dark:text-emerald-300/90">
                                        <CheckCircle2 className="h-3.5 w-3.5" />
                                        {t('endpoints.cacheEligible')}
                                      </span>
                                      <div className="font-mono text-[10px] text-slate-500 dark:text-slate-400">
                                        {t('endpoints.promoteTarget', { count: formatNumber(req.requiredSamples) })}
                                      </div>
                                    </div>
                                  );
                                })()}
                              </td>

                              <td className="px-3 py-3 text-right font-mono text-slate-800 dark:text-slate-200">
                                {formatNumber(ep.total_requests)}
                              </td>

                              <td className="px-3 py-3 text-right font-mono text-slate-700 dark:text-slate-300">
                                {ep.distinct_keys}{' '}
                                <span className="text-slate-400 dark:text-slate-500">/ {ep.distinct_auth_identities}</span>
                              </td>

                              <td className="px-3 py-3 text-right font-mono text-slate-800 dark:text-slate-200">
                                {formatDuration(ep.stability_p10_seconds)}{' '}
                                <span className="text-slate-400 dark:text-slate-500">/ {formatDuration(ep.stability_p50_seconds)}</span>
                              </td>

                              <td className="px-3 py-3 text-right font-mono text-slate-700 dark:text-slate-300">
                                {formatLatency(ep.latency_p50_ms)}{' '}
                                <span className="text-slate-400 dark:text-slate-500">/ {formatLatency(ep.latency_p95_ms)}</span>
                              </td>

                              <td className="px-3 py-3 text-right font-mono text-slate-700 dark:text-slate-300">
                                {formatNumber(ep.hash_changes_observed)}
                              </td>

                              <td className="px-3 py-3 text-right">
                                <div className="inline-flex items-center gap-1.5">
                                  <button
                                    type="button"
                                    disabled={busyId === ep.id}
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      void handleToggleHidden(ep, !ep.hidden);
                                    }}
                                    className={
                                      ep.hidden
                                        ? 'btn-secondary !px-2 !py-1 text-[11px]'
                                        : 'btn-ghost !px-2 !py-1 text-[11px] text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100'
                                    }
                                    title={ep.hidden ? t('endpoints.unhideTitle') : t('endpoints.hideTitle')}
                                  >
                                    {busyId === ep.id ? (
                                      <Loader2 className="h-3 w-3 animate-spin" />
                                    ) : ep.hidden ? (
                                      <Eye className="h-3 w-3 text-sky-600 dark:text-sky-400" />
                                    ) : (
                                      <EyeOff className="h-3 w-3" />
                                    )}
                                    <span className="hidden xl:inline">
                                      {ep.hidden ? t('endpoints.unhideAction') : t('endpoints.hideAction')}
                                    </span>
                                  </button>
                                  <span className="inline-flex items-center gap-0.5 text-[11px] font-medium text-sky-600 dark:text-sky-400">
                                    {t('common.inspect')}
                                    <ChevronRight className="h-3.5 w-3.5" />
                                  </span>
                                </div>
                              </td>
                            </tr>
                          );
                        })}
                    </tbody>
                  </table>
                </div>
              </ProxyGroupSection>
            );
          })}
        </div>
      )}
    </div>
  );
}
