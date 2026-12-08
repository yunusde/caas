import { useMemo, useState } from 'react';
import { CheckCircle2, ChevronRight, Compass, Search } from 'lucide-react';
import type { EndpointLookup } from '../App';
import type { AuthSafety, EndpointProfile } from '../api/types';
import {
  AuthSafetyBadge,
  BlockReasonBadge,
  MethodBadge,
  ServiceBadge,
} from '../components/Badges';
import { EmptyState, LoadingPanel, SectionHeader } from '../components/States';
import { formatDuration, formatLatency, formatNumber } from '../utils/format';
import { computeRequiredShadowSamples, useShadowReadinessConfig } from '../utils/shadowReadiness';

interface EndpointsPageProps {
  endpoints: EndpointProfile[];
  loading: boolean;
  onInspectEndpoint: (target: EndpointLookup) => void;
}

export function EndpointsPage({ endpoints, loading, onInspectEndpoint }: EndpointsPageProps) {
  const [search, setSearch] = useState('');
  const [serviceFilter, setServiceFilter] = useState('');
  const [safetyFilter, setSafetyFilter] = useState<AuthSafety | ''>('');
  const [eligibilityFilter, setEligibilityFilter] = useState<'all' | 'eligible' | 'blocked'>('all');
  const { config: readinessConfig } = useShadowReadinessConfig();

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
    for (const ep of endpoints) {
      if (isBlocked(ep)) blocked += 1;
    }
    return {
      all: endpoints.length,
      blocked,
      eligible: endpoints.length - blocked,
    };
  }, [endpoints]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return endpoints
      .filter((ep) => {
        if (serviceFilter && ep.service_id !== serviceFilter) return false;
        if (safetyFilter && ep.auth_safety !== safetyFilter) return false;
        if (eligibilityFilter === 'blocked' && !isBlocked(ep)) return false;
        if (eligibilityFilter === 'eligible' && isBlocked(ep)) return false;
        if (q) {
          const hay = `${ep.method} ${ep.route_template} ${ep.service_id} ${ep.auth_safety} ${ep.block_reason ?? ''}`.toLowerCase();
          if (!hay.includes(q)) return false;
        }
        return true;
      })
      .sort((a, b) => b.total_requests - a.total_requests);
  }, [endpoints, serviceFilter, safetyFilter, eligibilityFilter, search]);

  if (loading && endpoints.length === 0) {
    return <LoadingPanel label="Loading discovered endpoints…" />;
  }

  return (
    <div className="space-y-5">
      <SectionHeader
        title="Discovered Endpoints Explorer"
        subtitle="Every normalized route observed by caas-proxy — including personalized, explicit no-cache, and volatile endpoints with diagnostic block reasons."
      />

      {/* Filter Bar */}
      <div className="card flex flex-wrap items-center justify-between gap-3 p-3">
        <div className="flex flex-wrap items-center gap-1.5">
          {[
            { id: 'all' as const, label: 'All Observed', count: counts.all },
            { id: 'eligible' as const, label: 'Eligible / Observing', count: counts.eligible },
            { id: 'blocked' as const, label: 'Blocked / Unsafe', count: counts.blocked },
          ].map((tab) => (
            <button
              key={tab.id}
              type="button"
              onClick={() => setEligibilityFilter(tab.id)}
              className={`rounded-lg px-2.5 py-1 text-xs font-medium transition ${
                eligibilityFilter === tab.id
                  ? tab.id === 'blocked'
                    ? 'bg-rose-50 text-rose-700 ring-1 ring-rose-200 dark:bg-rose-500/20 dark:text-rose-300 dark:ring-rose-500/40'
                    : 'bg-sky-50 text-sky-700 ring-1 ring-sky-200 dark:bg-sky-500/20 dark:text-sky-300 dark:ring-sky-500/40'
                  : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-200'
              }`}
            >
              {tab.label}
              <span className="ml-1.5 rounded bg-slate-200/80 px-1.5 py-0.5 font-mono text-[10px] text-slate-700 dark:bg-slate-950/70 dark:text-slate-300">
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
              placeholder="Search routes or block reasons…"
              className="input-field w-56 pl-8"
            />
          </div>

          <select
            value={safetyFilter}
            onChange={(e) => setSafetyFilter(e.target.value as AuthSafety | '')}
            className="input-field"
          >
            <option value="">All Auth Safety</option>
            <option value="public">Public</option>
            <option value="shared_behind_auth">Shared behind Auth</option>
            <option value="personalized_private">Personalized</option>
            <option value="unverified_auth">Unverified Auth</option>
            <option value="explicit_no_cache">Explicit No-Cache</option>
          </select>

          {services.length > 0 && (
            <select
              value={serviceFilter}
              onChange={(e) => setServiceFilter(e.target.value)}
              className="input-field font-mono"
            >
              <option value="">All Services</option>
              {services.map((s) => (
                <option key={s} value={s}>
                  {s}
                </option>
              ))}
            </select>
          )}
        </div>
      </div>

      {/* Table */}
      {filtered.length === 0 ? (
        <EmptyState
          title="No Discovered Endpoints Found"
          description="Send API requests through caas-proxy to automatically parameterize routes, classify auth safety, and track response hash stability."
          icon={Compass}
        />
      ) : (
        <div className="card overflow-hidden">
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead>
                <tr className="border-b border-slate-200 bg-surface-850/80 text-[10px] font-semibold uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-surface-850/70 dark:text-slate-400">
                  <th className="px-4 py-3">Endpoint</th>
                  <th className="px-3 py-3">Auth Safety</th>
                  <th className="px-3 py-3">Policy / Block Reason</th>
                  <th className="px-3 py-3 text-right">Requests</th>
                  <th className="px-3 py-3 text-right">Keys / Auth</th>
                  <th className="px-3 py-3 text-right">Stability p10 / p50</th>
                  <th className="px-3 py-3 text-right">Latency p50 / p95</th>
                  <th className="px-3 py-3 text-right">Changes</th>
                  <th className="px-3 py-3" />
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-200 dark:divide-slate-800/70">
                {filtered.map((ep) => {
                  const blocked = isBlocked(ep);
                  return (
                    <tr
                      key={ep.id}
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
                            {ep.requests_per_minute.toFixed(1)} req/min
                          </span>
                        </div>
                      </td>

                      <td className="px-3 py-3">
                        <AuthSafetyBadge safety={ep.auth_safety} note={ep.auth_safety_note} compact />
                      </td>

                      <td className="px-3 py-3">
                        {ep.block_reason ? (
                          <BlockReasonBadge reason={ep.block_reason} />
                        ) : blocked ? (
                          <BlockReasonBadge
                            reason={
                              ep.auth_safety === 'personalized_private'
                                ? 'User-specific response detected'
                                : 'Explicit no-cache / Set-Cookie'
                            }
                          />
                        ) : (() => {
                          const req = computeRequiredShadowSamples(ep.requests_per_minute, 0, readinessConfig);
                          return (
                            <div className="space-y-0.5">
                              <span className="inline-flex items-center gap-1 text-[11px] text-emerald-700 dark:text-emerald-300/90">
                                <CheckCircle2 className="h-3.5 w-3.5" />
                                Cache-eligible
                              </span>
                              <div className="font-mono text-[10px] text-slate-500 dark:text-slate-400">
                                Promote target: ≥{formatNumber(req.requiredSamples)} samples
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
                        <span className="inline-flex items-center gap-0.5 text-[11px] font-medium text-sky-600 dark:text-sky-400">
                          Inspect
                          <ChevronRight className="h-3.5 w-3.5" />
                        </span>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
}
