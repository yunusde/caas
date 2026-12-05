import { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  Box,
  Compass,
  FlaskConical,
  LayoutDashboard,
  Pause,
  Play,
  Radio,
  RefreshCw,
  ShieldAlert,
  Sparkles,
  Wifi,
  WifiOff,
} from 'lucide-react';
import { api } from './api/client';
import type {
  CircuitBreakerEvent,
  EndpointProfile,
  OverviewStats,
  RuleWithStats,
  ServiceRoute,
  Suggestion,
} from './api/types';
import { ErrorBanner } from './components/States';
import { ToastProvider } from './context/ToastContext';
import { usePolling } from './hooks/usePolling';
import { EndpointsPage } from './pages/EndpointsPage';
import { LiveRulesPage } from './pages/LiveRulesPage';
import { OverviewPage, type NavTab, type OverviewTrendPoint } from './pages/OverviewPage';
import { ShadowPage } from './pages/ShadowPage';
import { SuggestionsPage } from './pages/SuggestionsPage';
import { formatClockTime } from './utils/format';

interface DashboardSnapshot {
  overview: OverviewStats;
  services: ServiceRoute[];
  endpoints: EndpointProfile[];
  suggestions: Suggestion[];
  rules: RuleWithStats[];
  rulesetVersion: number;
  breakerEvents: CircuitBreakerEvent[];
}

function DashboardShell() {
  const [activeTab, setActiveTab] = useState<NavTab>('overview');
  const [pollingEnabled, setPollingEnabled] = useState(true);
  const [trendHistory, setTrendHistory] = useState<OverviewTrendPoint[]>([]);

  const fetchSnapshot = useCallback(async (): Promise<DashboardSnapshot> => {
    const [overview, services, endpoints, suggestions, rulesRes, breakerEvents] = await Promise.all([
      api.getOverview(),
      api.getServices(),
      api.getEndpoints(),
      api.getSuggestions(),
      api.getRules(),
      api.getBreakerEvents(),
    ]);

    return {
      overview,
      services,
      endpoints,
      suggestions,
      rules: rulesRes.rules,
      rulesetVersion: rulesRes.ruleset_version,
      breakerEvents,
    };
  }, []);

  const { data, error, loading, refreshing, lastUpdated, refresh } = usePolling(
    fetchSnapshot,
    3000,
    pollingEnabled,
  );

  // Append rolling trend point whenever fresh overview telemetry arrives
  useEffect(() => {
    if (!data?.overview || !lastUpdated) return;
    const ov = data.overview;
    const point: OverviewTrendPoint = {
      time: formatClockTime(lastUpdated),
      hitRatePct: Number((ov.overall_hit_rate * 100).toFixed(1)),
      hits: ov.total_cache_hits,
      misses: ov.total_cache_misses,
      savedReqMin: Number(ov.estimated_saved_req_per_min.toFixed(1)),
    };
    setTrendHistory((prev) => {
      if (prev.length > 0 && prev[prev.length - 1].time === point.time) {
        return prev;
      }
      return [...prev.slice(-29), point];
    });
  }, [data?.overview, lastUpdated]);

  const overview = data?.overview ?? null;
  const services = data?.services ?? [];
  const endpoints = data?.endpoints ?? [];
  const suggestions = data?.suggestions ?? [];
  const rules = data?.rules ?? [];
  const rulesetVersion = data?.rulesetVersion ?? 0;
  const breakerEvents = data?.breakerEvents ?? [];

  const pendingCount = overview?.pending_suggestions ?? suggestions.filter((s) => s.status === 'pending').length;
  const shadowCount = overview?.shadow_rules_count ?? rules.filter((r) => r.rule.phase === 'shadow').length;
  const liveCount = overview?.live_rules_count ?? rules.filter((r) => r.rule.phase === 'live').length;
  const breakerCount = Math.max(breakerEvents.length, overview?.recent_breaker_events.length ?? 0);

  const navItems: {
    id: NavTab;
    label: string;
    icon: typeof LayoutDashboard;
    badge?: number;
    badgeTone?: 'sky' | 'indigo' | 'emerald' | 'slate';
  }[] = [
    { id: 'overview', label: 'Overview', icon: LayoutDashboard },
    { id: 'suggestions', label: 'Suggestions Inbox', icon: Sparkles, badge: pendingCount, badgeTone: 'sky' },
    { id: 'shadow', label: 'Shadow Validation', icon: FlaskConical, badge: shadowCount, badgeTone: 'indigo' },
    { id: 'live', label: 'Live Rules', icon: Radio, badge: liveCount, badgeTone: 'emerald' },
    { id: 'endpoints', label: 'Endpoints Explorer', icon: Compass, badge: endpoints.length, badgeTone: 'slate' },
  ];

  const isConnected = error === null && (data !== null || loading);

  return (
    <div className="flex min-h-screen bg-surface-950 text-slate-100">
      {/* Sidebar */}
      <aside className="sticky top-0 hidden h-screen w-64 shrink-0 flex-col border-r border-slate-800/90 bg-surface-900/95 lg:flex">
        {/* Brand */}
        <div className="flex items-center gap-3 border-b border-slate-800/80 px-5 py-4">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-gradient-to-br from-sky-400 to-cyan-600 text-slate-950 shadow-lg shadow-sky-500/20">
            <Box className="h-5 w-5 stroke-[2.25]" />
          </div>
          <div>
            <div className="flex items-center gap-1.5">
              <span className="text-sm font-bold tracking-tight text-slate-100">CaaS</span>
              <span className="rounded bg-sky-500/15 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-sky-300">
                v1
              </span>
            </div>
            <p className="text-[11px] text-slate-400">Adaptive Cache Control Plane</p>
          </div>
        </div>

        {/* Navigation */}
        <nav className="flex-1 space-y-1 px-3 py-4">
          {navItems.map((item) => {
            const Icon = item.icon;
            const active = activeTab === item.id;
            const badgeClass = {
              sky: 'bg-sky-500/20 text-sky-300 border-sky-500/30',
              indigo: 'bg-indigo-500/20 text-indigo-300 border-indigo-500/30',
              emerald: 'bg-emerald-500/20 text-emerald-300 border-emerald-500/30',
              slate: 'bg-slate-800 text-slate-300 border-slate-700',
            }[item.badgeTone ?? 'slate'];

            return (
              <button
                key={item.id}
                type="button"
                onClick={() => setActiveTab(item.id)}
                className={`flex w-full items-center justify-between rounded-xl px-3 py-2.5 text-left text-xs font-medium transition ${
                  active
                    ? 'bg-sky-500/15 text-sky-200 ring-1 ring-sky-500/35'
                    : 'text-slate-400 hover:bg-slate-800/70 hover:text-slate-100'
                }`}
              >
                <span className="flex items-center gap-2.5">
                  <Icon className={`h-4 w-4 ${active ? 'text-sky-400' : 'text-slate-500'}`} />
                  {item.label}
                </span>
                {item.badge !== undefined && item.badge > 0 && (
                  <span
                    className={`rounded-full border px-2 py-0.5 font-mono text-[10px] font-semibold ${badgeClass}`}
                  >
                    {item.badge}
                  </span>
                )}
              </button>
            );
          })}
        </nav>

        {/* Breaker Alert Indicator */}
        {breakerCount > 0 && (
          <div className="mx-3 mb-3 rounded-xl border border-rose-500/35 bg-rose-950/30 p-3">
            <div className="flex items-center gap-2 text-xs font-semibold text-rose-300">
              <ShieldAlert className="h-4 w-4 shrink-0" />
              <span>{breakerCount} Circuit-Breaker Alert{breakerCount > 1 ? 's' : ''}</span>
            </div>
            <p className="mt-1 text-[11px] text-rose-200/80">
              Live rule drift triggered auto-demotion.
            </p>
            <button
              type="button"
              onClick={() => setActiveTab('overview')}
              className="mt-2 text-[11px] font-semibold text-rose-300 underline-offset-2 hover:underline"
            >
              Inspect alerts →
            </button>
          </div>
        )}

        {/* Sidebar Footer */}
        <div className="border-t border-slate-800/80 px-4 py-3 text-[11px] text-slate-400">
          <div className="flex items-center justify-between">
            <span className="flex items-center gap-1.5">
              <Activity className="h-3.5 w-3.5 text-sky-400" />
              Ruleset Version
            </span>
            <span className="font-mono font-semibold text-slate-200">v{rulesetVersion}</span>
          </div>
          <div className="mt-1.5 flex items-center justify-between">
            <span>Connected Proxies</span>
            <span className="font-mono font-semibold text-emerald-300">
              {overview?.connected_proxies ?? 0}
            </span>
          </div>
        </div>
      </aside>

      {/* Main Content Area */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Top Bar */}
        <header className="sticky top-0 z-30 border-b border-slate-800/90 bg-surface-900/90 px-4 py-3 backdrop-blur lg:px-8">
          <div className="flex flex-wrap items-center justify-between gap-3">
            {/* Mobile Brand + Nav */}
            <div className="flex items-center gap-3 lg:hidden">
              <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-sky-500 text-slate-950">
                <Box className="h-4 w-4" />
              </div>
              <span className="text-sm font-bold text-slate-100">CaaS</span>
            </div>

            {/* Connection & Status */}
            <div className="flex flex-wrap items-center gap-2.5 text-xs">
              <span
                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-medium ${
                  isConnected
                    ? 'border-emerald-500/35 bg-emerald-500/10 text-emerald-300'
                    : 'border-rose-500/40 bg-rose-500/15 text-rose-300'
                }`}
              >
                {isConnected ? <Wifi className="h-3 w-3" /> : <WifiOff className="h-3 w-3" />}
                {isConnected ? 'Control Plane Online' : 'Disconnected'}
              </span>

              <span className="hidden rounded-full border border-slate-800 bg-surface-950 px-2.5 py-1 font-mono text-[11px] text-slate-400 sm:inline-flex">
                Ruleset v{rulesetVersion}
              </span>

              {lastUpdated && (
                <span className="hidden text-[11px] text-slate-500 md:inline">
                  Updated {formatClockTime(lastUpdated)}
                </span>
              )}
            </div>

            {/* Polling & Refresh Controls */}
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => setPollingEnabled((v) => !v)}
                className={`btn !py-1.5 text-[11px] ${
                  pollingEnabled
                    ? 'border border-emerald-500/35 bg-emerald-500/15 text-emerald-300 hover:bg-emerald-500/25'
                    : 'border border-amber-500/40 bg-amber-500/15 text-amber-300 hover:bg-amber-500/25'
                }`}
                title={pollingEnabled ? 'Pause 3s live polling' : 'Resume 3s live polling'}
              >
                {pollingEnabled ? (
                  <>
                    <Pause className="h-3 w-3" />
                    Live 3s
                  </>
                ) : (
                  <>
                    <Play className="h-3 w-3" />
                    Paused
                  </>
                )}
              </button>

              <button
                type="button"
                onClick={() => void refresh()}
                disabled={refreshing}
                className="btn-secondary !py-1.5 text-[11px]"
                title="Refresh now"
              >
                <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin text-sky-400' : ''}`} />
                Refresh
              </button>
            </div>
          </div>

          {/* Mobile Tab Strip */}
          <div className="mt-3 flex gap-1.5 overflow-x-auto pb-1 lg:hidden">
            {navItems.map((item) => {
              const active = activeTab === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setActiveTab(item.id)}
                  className={`shrink-0 rounded-lg px-2.5 py-1.5 text-xs font-medium transition ${
                    active
                      ? 'bg-sky-500/20 text-sky-200 ring-1 ring-sky-500/40'
                      : 'bg-surface-950 text-slate-400'
                  }`}
                >
                  {item.label}
                  {item.badge !== undefined && item.badge > 0 ? ` (${item.badge})` : ''}
                </button>
              );
            })}
          </div>
        </header>

        {/* Page Content */}
        <main className="mx-auto w-full max-w-7xl flex-1 space-y-5 px-4 py-6 lg:px-8">
          {error && <ErrorBanner message={error} onRetry={() => void refresh()} />}

          {activeTab === 'overview' && (
            <OverviewPage
              overview={overview}
              rules={rules}
              endpoints={endpoints}
              breakerEvents={breakerEvents}
              trendHistory={trendHistory}
              loading={loading}
              onNavigate={setActiveTab}
            />
          )}

          {activeTab === 'suggestions' && (
            <SuggestionsPage
              suggestions={suggestions}
              endpoints={endpoints}
              loading={loading}
              onRefresh={refresh}
              onNavigateToShadow={() => setActiveTab('shadow')}
            />
          )}

          {activeTab === 'shadow' && (
            <ShadowPage
              rules={rules}
              loading={loading}
              onRefresh={refresh}
              onNavigateToSuggestions={() => setActiveTab('suggestions')}
            />
          )}

          {activeTab === 'live' && (
            <LiveRulesPage
              rules={rules}
              rulesetVersion={rulesetVersion}
              services={services}
              loading={loading}
              onRefresh={refresh}
            />
          )}

          {activeTab === 'endpoints' && (
            <EndpointsPage endpoints={endpoints} loading={loading} onRefresh={refresh} />
          )}
        </main>
      </div>
    </div>
  );
}

export default function App() {
  return (
    <ToastProvider>
      <DashboardShell />
    </ToastProvider>
  );
}
