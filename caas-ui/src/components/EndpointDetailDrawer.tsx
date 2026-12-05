import { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  AlertTriangle,
  Bot,
  Clock,
  FlaskConical,
  KeyRound,
  Layers,
  Loader2,
  Route,
  Sparkles,
  X,
} from 'lucide-react';
import {
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import { api } from '../api/client';
import type { EndpointDetailResponse } from '../api/types';
import { useTheme } from '../context/ThemeContext';
import { useToast } from '../context/ToastContext';
import {
  formatBytes,
  formatClockTime,
  formatDuration,
  formatLatency,
  formatNumber,
  formatPctValue,
  formatRatePct,
  formatRelativeTime,
} from '../utils/format';
import {
  AuthSafetyBadge,
  BlockReasonBadge,
  ConfidenceBadge,
  MethodBadge,
  PhaseBadge,
  ServiceBadge,
  SuggestionStatusBadge,
} from './Badges';

interface EndpointDetailDrawerProps {
  endpointId: string | null;
  onClose: () => void;
  onActionComplete?: () => void;
}

export function EndpointDetailDrawer({
  endpointId,
  onClose,
  onActionComplete,
}: EndpointDetailDrawerProps) {
  const { isDark } = useTheme();
  const { notify } = useToast();
  const [detail, setDetail] = useState<EndpointDetailResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busyAction, setBusyAction] = useState<string | null>(null);

  const loadDetail = useCallback(async (id: string) => {
    setLoading(true);
    setError(null);
    try {
      const data = await api.getEndpointDetail(id);
      setDetail(data);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load endpoint detail');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!endpointId) {
      setDetail(null);
      return;
    }
    void loadDetail(endpointId);
  }, [endpointId, loadDetail]);

  if (!endpointId) return null;

  const ep = detail?.endpoint;
  const suggestion = detail?.suggestion;
  const ruleWithStats = detail?.rule;
  const samples = detail?.stability_samples ?? [];

  const gridColor = isDark ? '#1e293b' : '#e2e8f0';
  const axisStroke = isDark ? '#334155' : '#cbd5e1';
  const tickColor = isDark ? '#94a3b8' : '#64748b';

  const chartData = samples.slice(-24).map((s, idx) => ({
    idx: `#${idx + 1}`,
    time: formatClockTime(s.observed_at),
    stableSeconds: Number(s.stable_seconds.toFixed(1)),
    hitCount: s.hit_count,
    hashChanged: s.hash_changed,
    concreteKey: s.concrete_key,
  }));

  const handleTestShadow = async () => {
    if (!suggestion) return;
    setBusyAction('shadow');
    try {
      await api.shadowSuggestion(suggestion.id, {
        ttl_seconds: suggestion.suggested_ttl_seconds,
        enable_background_refresh: suggestion.enable_background_refresh,
        refresh_interval_seconds: suggestion.refresh_interval_seconds,
      });
      notify('success', 'Rule entered Shadow Mode', `${suggestion.method} ${suggestion.route_template}`);
      await loadDetail(endpointId);
      onActionComplete?.();
    } catch (err) {
      notify('error', 'Failed to enter Shadow mode', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  const handleAdvise = async () => {
    if (!suggestion) return;
    setBusyAction('advise');
    try {
      await api.adviseSuggestion(suggestion.id);
      notify('info', 'AI Advisor completed', 'Updated rationale and risk notes.');
      await loadDetail(endpointId);
      onActionComplete?.();
    } catch (err) {
      notify('error', 'AI Advisor request failed', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  return (
    <div className="fixed inset-0 z-40 flex justify-end bg-slate-950/45 backdrop-blur-sm dark:bg-black/60">
      <div className="flex h-full w-full max-w-2xl flex-col border-l border-slate-200 bg-surface-950 shadow-2xl dark:border-slate-800">
        {/* Header */}
        <div className="flex items-start justify-between gap-3 border-b border-slate-200 bg-surface-900 px-6 py-4 dark:border-slate-800 dark:bg-surface-900/90">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              {ep && <MethodBadge method={ep.method} />}
              {ep && <ServiceBadge serviceId={ep.service_id} />}
              {ep && <AuthSafetyBadge safety={ep.auth_safety} note={ep.auth_safety_note} />}
            </div>
            <h2 className="mt-2 truncate font-mono text-sm font-semibold text-slate-900 dark:text-slate-100">
              {ep ? ep.route_template : 'Inspecting Endpoint…'}
            </h2>
            {ep && (
              <p className="mt-0.5 text-[11px] text-slate-500 dark:text-slate-400">
                First seen {formatRelativeTime(ep.first_seen)} · Last seen {formatRelativeTime(ep.last_seen)}
              </p>
            )}
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1.5 text-slate-400 transition hover:bg-slate-100 hover:text-slate-900 dark:hover:bg-slate-800 dark:hover:text-slate-100"
            aria-label="Close drawer"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Body */}
        <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
          {loading && !detail && (
            <div className="flex flex-col items-center justify-center gap-2 py-20 text-slate-500 dark:text-slate-400">
              <Loader2 className="h-6 w-6 animate-spin text-sky-500 dark:text-sky-400" />
              <span className="text-xs">Loading stability samples & profile…</span>
            </div>
          )}

          {error && (
            <div className="rounded-xl border border-rose-300 bg-rose-50 p-4 text-xs text-rose-800 dark:border-rose-500/40 dark:bg-rose-950/35 dark:text-rose-200">
              {error}
            </div>
          )}

          {ep && (
            <>
              {/* Block / Auth Safety Callout */}
              {(ep.block_reason || ep.auth_safety_note) && (
                <div
                  className={`rounded-xl border p-3.5 ${
                    ep.block_reason
                      ? 'border-rose-200 bg-rose-50 dark:border-rose-500/35 dark:bg-rose-950/25'
                      : 'border-cyan-200 bg-cyan-50 dark:border-cyan-500/30 dark:bg-cyan-950/20'
                  }`}
                >
                  <div className="flex items-start gap-2.5">
                    {ep.block_reason ? (
                      <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-rose-600 dark:text-rose-400" />
                    ) : (
                      <KeyRound className="mt-0.5 h-4 w-4 shrink-0 text-cyan-600 dark:text-cyan-400" />
                    )}
                    <div className="space-y-1 text-xs">
                      {ep.block_reason && (
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-semibold text-rose-900 dark:text-rose-200">Blocked from Shared Cache:</span>
                          <BlockReasonBadge reason={ep.block_reason} />
                        </div>
                      )}
                      {ep.auth_safety_note && (
                        <p className="text-slate-700 dark:text-slate-300">{ep.auth_safety_note}</p>
                      )}
                    </div>
                  </div>
                </div>
              )}

              {/* Metrics Grid */}
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                <MetricTile label="Total Requests" value={formatNumber(ep.total_requests)} sub={`${ep.requests_per_minute.toFixed(1)} req/min`} />
                <MetricTile label="Distinct Keys" value={formatNumber(ep.distinct_keys)} sub={`${ep.distinct_auth_identities} auth IDs`} />
                <MetricTile
                  label="Stability p10 / p50"
                  value={`${formatDuration(ep.stability_p10_seconds)} / ${formatDuration(ep.stability_p50_seconds)}`}
                  sub={`p90: ${formatDuration(ep.stability_p90_seconds)}`}
                />
                <MetricTile
                  label="Latency p50 / p95"
                  value={`${formatLatency(ep.latency_p50_ms)} / ${formatLatency(ep.latency_p95_ms)}`}
                  sub={`Avg ${formatBytes(ep.avg_response_bytes)}`}
                />
              </div>

              <div className="grid grid-cols-3 gap-3">
                <MetricTile label="Hash Changes" value={formatNumber(ep.hash_changes_observed)} />
                <MetricTile label="Cacheable 2xx Ratio" value={formatRatePct(ep.cacheable_status_ratio)} />
                <MetricTile label="Error Rate" value={formatRatePct(ep.error_rate)} />
              </div>

              {/* Stability Samples Chart */}
              <div className="card p-4">
                <div className="mb-3 flex items-center justify-between">
                  <div className="flex items-center gap-2">
                    <Clock className="h-4 w-4 text-sky-600 dark:text-sky-400" />
                    <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">Stability Observations</h3>
                  </div>
                  <div className="flex items-center gap-3 text-[10px] text-slate-500 dark:text-slate-400">
                    <span className="inline-flex items-center gap-1">
                      <span className="h-2 w-2 rounded-full bg-emerald-500 dark:bg-emerald-400" /> Unchanged Run
                    </span>
                    <span className="inline-flex items-center gap-1">
                      <span className="h-2 w-2 rounded-full bg-amber-500 dark:bg-amber-400" /> Hash Changed
                    </span>
                  </div>
                </div>

                {chartData.length === 0 ? (
                  <p className="py-8 text-center text-xs text-slate-500">
                    No stability window samples recorded yet. Continue sending traffic to observe response hash durations.
                  </p>
                ) : (
                  <div className="h-48 w-full">
                    <ResponsiveContainer width="100%" height="100%">
                      <BarChart data={chartData} margin={{ top: 6, right: 8, left: -12, bottom: 0 }}>
                        <CartesianGrid strokeDasharray="3 3" stroke={gridColor} vertical={false} />
                        <XAxis dataKey="time" tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} />
                        <YAxis
                          tick={{ fill: tickColor, fontSize: 10 }}
                          stroke={axisStroke}
                          unit="s"
                        />
                        <Tooltip
                          cursor={{ fill: isDark ? 'rgba(148, 163, 184, 0.08)' : 'rgba(15, 23, 42, 0.05)' }}
                          content={({ active, payload }) => {
                            if (!active || !payload || !payload.length) return null;
                            const d = payload[0].payload as (typeof chartData)[number];
                            return (
                              <div className="rounded-lg border border-slate-200 bg-white/95 px-3 py-2 text-[11px] shadow-xl dark:border-slate-700 dark:bg-surface-900/95">
                                <p className="font-mono font-semibold text-slate-900 dark:text-slate-200">{d.concreteKey}</p>
                                <p className="mt-1 text-slate-600 dark:text-slate-300">
                                  Stable window: <span className="font-mono text-sky-600 dark:text-sky-300">{formatDuration(d.stableSeconds)}</span>
                                </p>
                                <p className="text-slate-600 dark:text-slate-300">
                                  Consecutive hits: <span className="font-mono text-slate-900 dark:text-slate-100">{d.hitCount}</span>
                                </p>
                                <p className={d.hashChanged ? 'text-amber-600 dark:text-amber-300' : 'text-emerald-600 dark:text-emerald-300'}>
                                  {d.hashChanged ? 'Ended by response hash change' : 'Right-censored unchanged checkpoint'}
                                </p>
                              </div>
                            );
                          }}
                        />
                        <Bar dataKey="stableSeconds" radius={[4, 4, 0, 0]}>
                          {chartData.map((entry, idx) => (
                            <Cell
                              key={`cell-${idx}`}
                              fill={entry.hashChanged ? '#f59e0b' : '#10b981'}
                            />
                          ))}
                        </Bar>
                      </BarChart>
                    </ResponsiveContainer>
                  </div>
                )}
              </div>

              {/* Concrete Sample Paths */}
              <div className="card p-4">
                <div className="mb-2.5 flex items-center gap-2">
                  <Route className="h-4 w-4 text-sky-600 dark:text-sky-400" />
                  <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                    Concrete Sample Paths ({ep.sample_paths?.length ?? 0})
                  </h3>
                </div>
                {ep.sample_paths && ep.sample_paths.length > 0 ? (
                  <div className="flex flex-wrap gap-1.5">
                    {ep.sample_paths.map((path) => (
                      <span
                        key={path}
                        className="rounded-md border border-slate-200 bg-surface-850 px-2 py-1 font-mono text-[11px] text-slate-700 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-300"
                      >
                        {path}
                      </span>
                    ))}
                  </div>
                ) : (
                  <p className="text-xs text-slate-500">No concrete sample paths recorded yet.</p>
                )}
              </div>

              {/* Linked Suggestion */}
              {suggestion && (
                <div className="card p-4">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <Sparkles className="h-4 w-4 text-sky-600 dark:text-sky-400" />
                      <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">Generated Cache Suggestion</h3>
                      <SuggestionStatusBadge status={suggestion.status} />
                    </div>
                    <ConfidenceBadge score={suggestion.confidence_score} />
                  </div>
                  <p className="mt-2 text-xs leading-relaxed text-slate-700 dark:text-slate-300">{suggestion.rationale}</p>
                  <div className="mt-3 grid grid-cols-4 gap-2 text-center">
                    <div className="card-muted p-2">
                      <p className="text-[10px] text-slate-500 dark:text-slate-400">Suggested TTL</p>
                      <p className="font-mono text-xs font-semibold text-sky-600 dark:text-sky-300">
                        {formatDuration(suggestion.suggested_ttl_seconds)}
                      </p>
                    </div>
                    <div className="card-muted p-2">
                      <p className="text-[10px] text-slate-500 dark:text-slate-400">Sim. Hit Rate</p>
                      <p className="font-mono text-xs font-semibold text-emerald-600 dark:text-emerald-300">
                        {formatRatePct(suggestion.simulated_hit_rate)}
                      </p>
                    </div>
                    <div className="card-muted p-2">
                      <p className="text-[10px] text-slate-500 dark:text-slate-400">Load Saved</p>
                      <p className="font-mono text-xs font-semibold text-cyan-600 dark:text-cyan-300">
                        {formatPctValue(suggestion.estimated_load_reduction_pct)}
                      </p>
                    </div>
                    <div className="card-muted p-2">
                      <p className="text-[10px] text-slate-500 dark:text-slate-400">Latency Saved</p>
                      <p className="font-mono text-xs font-semibold text-slate-900 dark:text-slate-100">
                        {formatLatency(suggestion.estimated_latency_saved_ms)}
                      </p>
                    </div>
                  </div>
                  {suggestion.advice && (
                    <div className="mt-3 rounded-lg border border-violet-200 bg-violet-50 p-3 text-xs dark:border-violet-500/30 dark:bg-violet-950/20">
                      <div className="flex items-center gap-1.5 font-semibold text-violet-700 dark:text-violet-300">
                        <Bot className="h-3.5 w-3.5" />
                        AI Advisor ({suggestion.advice.provider})
                      </div>
                      <p className="mt-1 text-slate-700 dark:text-slate-300">{suggestion.advice.rationale}</p>
                    </div>
                  )}
                  {suggestion.status === 'pending' && (
                    <div className="mt-3 flex flex-wrap items-center gap-2">
                      <button
                        type="button"
                        disabled={busyAction !== null}
                        onClick={handleTestShadow}
                        className="btn-primary"
                      >
                        {busyAction === 'shadow' ? (
                          <Loader2 className="h-3.5 w-3.5 animate-spin" />
                        ) : (
                          <FlaskConical className="h-3.5 w-3.5" />
                        )}
                        Test in Shadow
                      </button>
                      <button
                        type="button"
                        disabled={busyAction !== null}
                        onClick={handleAdvise}
                        className="btn-secondary"
                      >
                        {busyAction === 'advise' ? (
                          <Loader2 className="h-3.5 w-3.5 animate-spin" />
                        ) : (
                          <Bot className="h-3.5 w-3.5" />
                        )}
                        Ask AI Advisor
                      </button>
                    </div>
                  )}
                </div>
              )}

              {/* Linked Active Rule */}
              {ruleWithStats && (
                <div className="card p-4">
                  <div className="flex items-center justify-between">
                    <div className="flex items-center gap-2">
                      <Layers className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
                      <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">Active Cache Rule</h3>
                    </div>
                    <PhaseBadge phase={ruleWithStats.rule.phase} />
                  </div>
                  <div className="mt-3 grid grid-cols-3 gap-2">
                    <MetricTile label="TTL / SWR" value={`${ruleWithStats.rule.ttl_seconds}s`} sub={ruleWithStats.rule.enable_background_refresh ? `SWR ${ruleWithStats.rule.refresh_interval_seconds}s` : 'SWR Off'} />
                    <MetricTile label="Shadow Accuracy" value={formatRatePct(ruleWithStats.stats.shadow_accuracy)} sub={`${ruleWithStats.stats.shadow_match}✓ / ${ruleWithStats.stats.shadow_mismatch}✗`} />
                    <MetricTile label="Live Hit Rate" value={formatRatePct(ruleWithStats.stats.hit_rate)} sub={`Drift ${formatRatePct(ruleWithStats.stats.canary_drift)}`} />
                  </div>
                </div>
              )}
            </>
          )}
        </div>

        {/* Footer */}
        <div className="flex items-center justify-between border-t border-slate-200 bg-surface-900 px-6 py-3 dark:border-slate-800 dark:bg-surface-900/70">
          <span className="flex items-center gap-1.5 text-[11px] text-slate-500">
            <Activity className="h-3.5 w-3.5" />
            Profile ID: <span className="font-mono text-slate-700 dark:text-slate-400">{endpointId}</span>
          </span>
          <button type="button" onClick={onClose} className="btn-secondary">
            Close
          </button>
        </div>
      </div>
    </div>
  );
}

function MetricTile({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="card-muted px-3 py-2.5">
      <p className="text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">{label}</p>
      <p className="mt-1 font-mono text-xs font-semibold text-slate-900 dark:text-slate-100">{value}</p>
      {sub && <p className="mt-0.5 text-[10px] text-slate-500">{sub}</p>}
    </div>
  );
}
