import { useEffect, useMemo, useRef, useState } from 'react';
import { ExternalLink, Pause, Play, Radio, Workflow } from 'lucide-react';
import type { EndpointLookup } from '../App';
import type {
  CircuitBreakerEvent,
  EndpointProfile,
  OverviewStats,
  ProxyInfo,
  RuleWithStats,
  ServiceRoute,
} from '../api/types';
import type { NavTab } from '../pages/OverviewPage';
import { useTheme } from '../context/ThemeContext';
import { formatBytes, formatDuration, formatLatency, formatNumber, formatRatePct } from '../utils/format';

type FlowMode = 'live-data' | 'proxy' | 'discovery' | 'shadow' | 'live' | 'post';

interface LiveTrafficFlowCardProps {
  overview: OverviewStats;
  proxies: ProxyInfo[];
  services: ServiceRoute[];
  endpoints: EndpointProfile[];
  rules: RuleWithStats[];
  rulesetVersion: number;
  breakerEvents: CircuitBreakerEvent[];
  onNavigate: (tab: NavTab) => void;
  onInspectEndpoint: (target: EndpointLookup) => void;
}

interface WalkthroughStep {
  edge: string;
  from: string;
  to: string;
  tone: 'sky' | 'emerald' | 'amber' | 'indigo';
  label: string;
}

const WALKTHROUGH_SCENARIOS: Record<Exclude<FlowMode, 'live-data'>, { badge: string; steps: WalkthroughStep[] }> = {
  proxy: {
    badge: 'X-CaaS-Cache: PROXY-BYPASS',
    steps: [
      { edge: 'e-client-proxy', from: 'n-client', to: 'n-proxy', tone: 'sky', label: 'Client sends request (excluded route, no-store, or Proxy Bypass Mode active)' },
      { edge: 'e-proxy-upstream', from: 'n-proxy', to: 'n-upstream', tone: 'amber', label: 'caas-proxy skips L1/L2 cache reads & writes and forwards straight to Upstream' },
      { edge: 'e-upstream-proxy', from: 'n-upstream', to: 'n-proxy', tone: 'emerald', label: 'Upstream returns live response (e.g. Set-Cookie / Cache-Control: private, no-store)' },
      { edge: 'e-proxy-client', from: 'n-proxy', to: 'n-client', tone: 'emerald', label: 'Response returned untouched to Client (X-CaaS-Cache: PROXY-BYPASS / EXCLUDED)' },
    ],
  },
  discovery: {
    badge: 'X-CaaS-Cache: BYPASS',
    steps: [
      { edge: 'e-client-proxy', from: 'n-client', to: 'n-proxy', tone: 'sky', label: 'Client sends GET/POST request to caas-proxy' },
      { edge: 'e-proxy-upstream', from: 'n-proxy', to: 'n-upstream', tone: 'sky', label: 'No matching rule — proxy forwards directly to Upstream API' },
      { edge: 'e-upstream-proxy', from: 'n-upstream', to: 'n-proxy', tone: 'emerald', label: 'Upstream returns 200 OK; proxy hashes body & captures Vary header' },
      { edge: 'e-proxy-client', from: 'n-proxy', to: 'n-client', tone: 'emerald', label: 'Untouched response returned to Client (BYPASS)' },
      { edge: 'e-proxy-cp', from: 'n-proxy', to: 'n-cp', tone: 'indigo', label: 'Async TrafficEvent (hashes + auth fingerprint, no raw secrets) → Analyzer' },
      { edge: 'e-cp-ui', from: 'n-cp', to: 'n-ui', tone: 'indigo', label: 'Analyzer verifies Auth-Safety, detects Vary/body fields & surfaces Suggestion' },
    ],
  },
  shadow: {
    badge: 'X-CaaS-Cache: SHADOW',
    steps: [
      { edge: 'e-ui-cp', from: 'n-ui', to: 'n-cp', tone: 'indigo', label: 'Operator starts Shadow validation from Suggestions Inbox' },
      { edge: 'e-cp-proxy', from: 'n-cp', to: 'n-proxy', tone: 'indigo', label: 'caas-cp pushes Shadow rule to connected proxies via SSE' },
      { edge: 'e-client-proxy', from: 'n-client', to: 'n-proxy', tone: 'sky', label: 'Client request matches Shadow rule; proxy builds deterministic cache key' },
      { edge: 'e-proxy-cache', from: 'n-proxy', to: 'n-cache', tone: 'sky', label: 'Proxy checks Shadow cache entry while still calling Upstream' },
      { edge: 'e-proxy-upstream', from: 'n-proxy', to: 'n-upstream', tone: 'sky', label: 'Proxy fetches live response from Upstream (zero risk to client)' },
      { edge: 'e-upstream-proxy', from: 'n-upstream', to: 'n-proxy', tone: 'emerald', label: 'Upstream response returns to proxy; BodyHash compared against Shadow cache' },
      { edge: 'e-proxy-client', from: 'n-proxy', to: 'n-client', tone: 'emerald', label: 'Client receives untouched live Upstream response (X-CaaS-Cache: SHADOW)' },
      { edge: 'e-proxy-cp', from: 'n-proxy', to: 'n-cp', tone: 'emerald', label: 'Shadow match/mismatch telemetry converges accuracy in caas-cp' },
    ],
  },
  live: {
    badge: 'X-CaaS-Cache: HIT-L1',
    steps: [
      { edge: 'e-ui-cp', from: 'n-ui', to: 'n-cp', tone: 'emerald', label: 'Operator promotes validated rule to Live; ruleset version increments' },
      { edge: 'e-cp-proxy', from: 'n-cp', to: 'n-proxy', tone: 'emerald', label: 'SSE push activates Live caching rule on all connected proxies' },
      { edge: 'e-client-proxy', from: 'n-client', to: 'n-proxy', tone: 'sky', label: 'Client request arrives at caas-proxy and matches Live rule' },
      { edge: 'e-proxy-cache', from: 'n-proxy', to: 'n-cache', tone: 'emerald', label: 'Cache lookup hits L1 RAM (or L2 Redis) — Upstream bypassed!' },
      { edge: 'e-cache-proxy', from: 'n-cache', to: 'n-proxy', tone: 'emerald', label: 'Cached response returned in sub-millisecond time' },
      { edge: 'e-proxy-client', from: 'n-proxy', to: 'n-client', tone: 'emerald', label: 'Instant HIT-L1 served to Client' },
      { edge: 'e-proxy-upstream', from: 'n-proxy', to: 'n-upstream', tone: 'amber', label: 'Async SWR refresh & low-rate Canary probe verify upstream freshness' },
      { edge: 'e-proxy-cp', from: 'n-proxy', to: 'n-cp', tone: 'amber', label: 'Canary drift telemetry → caas-cp (auto-demotes on drift > threshold)' },
    ],
  },
  post: {
    badge: 'POST + Body Fields + Vary',
    steps: [
      { edge: 'e-client-proxy', from: 'n-client', to: 'n-proxy', tone: 'sky', label: 'POST request with JSON body + Accept-Language / X-Currency headers' },
      { edge: 'e-proxy-cp', from: 'n-proxy', to: 'n-cp', tone: 'indigo', label: 'Analyzer excludes volatile fields (request_id/timestamp) & detects Vary headers' },
      { edge: 'e-cp-proxy', from: 'n-cp', to: 'n-proxy', tone: 'indigo', label: 'Rule synced via SSE with cache_key_body_fields & non-auth cache_key_headers' },
      { edge: 'e-proxy-cache', from: 'n-proxy', to: 'n-cache', tone: 'emerald', label: 'Canonical JSON subset + Vary headers hash to identical cache key' },
      { edge: 'e-cache-proxy', from: 'n-cache', to: 'n-proxy', tone: 'emerald', label: 'L1/L2 HIT returned safely across verified shared_behind_auth users' },
      { edge: 'e-proxy-client', from: 'n-proxy', to: 'n-client', tone: 'emerald', label: 'Cached POST response served to Client (HIT-L1)' },
    ],
  },
};

interface LivePacketSpec {
  id: string;
  edge: string;
  tone: 'sky' | 'emerald' | 'amber' | 'indigo';
  speed: number;
  offset: number;
}

export function LiveTrafficFlowCard({
  overview,
  proxies,
  services,
  endpoints,
  rules,
  rulesetVersion,
  breakerEvents,
  onNavigate,
  onInspectEndpoint,
}: LiveTrafficFlowCardProps) {
  const { isDark } = useTheme();
  const [mode, setMode] = useState<FlowMode>('live-data');
  const [selectedEndpointId, setSelectedEndpointId] = useState<string>('all');
  const [playing, setPlaying] = useState(true);
  const [stepIdx, setStepIdx] = useState(0);

  const svgRef = useRef<SVGSVGElement | null>(null);
  const dotRefs = useRef<Record<string, SVGCircleElement | null>>({});
  const livePacketsRef = useRef<LivePacketSpec[]>([]);
  const stepIdxRef = useRef(0);
  const stepProgressRef = useRef(0);
  const elapsedSecRef = useRef(0);

  const sortedEndpoints = useMemo(
    () =>
      [...endpoints].sort((a, b) => {
        if (b.requests_per_minute !== a.requests_per_minute) {
          return b.requests_per_minute - a.requests_per_minute;
        }
        return `${a.method} ${a.route_template}`.localeCompare(`${b.method} ${b.route_template}`);
      }),
    [endpoints],
  );

  const selectedEndpoint = useMemo(
    () => (selectedEndpointId === 'all' ? null : endpoints.find((ep) => ep.id === selectedEndpointId) ?? null),
    [endpoints, selectedEndpointId],
  );

  const selectedRule = useMemo(() => {
    if (!selectedEndpoint) return null;
    return (
      rules.find(
        (r) =>
          r.rule.service_id === selectedEndpoint.service_id &&
          r.rule.method.toUpperCase() === selectedEndpoint.method.toUpperCase() &&
          r.rule.route_template === selectedEndpoint.route_template,
      ) ?? null
    );
  }, [rules, selectedEndpoint]);

  // Derive live telemetry (either cluster-wide or filtered to selectedEndpoint)
  const live = useMemo(() => {
    const onlineProxies = proxies.filter((p) => p.status === 'online').length;
    const sseProxies = proxies.filter((p) => p.sse_connected).length;
    const anyBypassed = proxies.some((p) => p.caching_disabled);
    const l1Items = proxies.reduce((sum, p) => sum + (p.cache_l1_items || 0), 0);
    const l1Bytes = proxies.reduce((sum, p) => sum + (p.cache_l1_bytes || 0), 0);
    const l2Enabled = proxies.some((p) => p.cache_l2_enabled);

    if (selectedEndpoint) {
      const st = selectedRule?.stats;
      const rl = selectedRule?.rule;
      const hitL1 = st?.hit_l1 ?? 0;
      const hitL2 = st?.hit_l2 ?? 0;
      const stale = st?.stale ?? 0;
      const miss = st?.miss ?? 0;
      const totalHits = hitL1 + hitL2;
      const hitRate = st?.hit_rate ?? 0;
      const shadowTotal = (st?.shadow_match ?? 0) + (st?.shadow_mismatch ?? 0);
      const shadowAccuracy = st?.shadow_accuracy ?? 0;
      const canaryTotal = (st?.canary_match ?? 0) + (st?.canary_mismatch ?? 0) + (st?.canary_error ?? 0);
      const canaryMismatch = st?.canary_mismatch ?? 0;
      const totalObserved = selectedEndpoint.total_requests;
      const callsAvoided = st?.requests_saved ?? 0;
      const trafficReductionPct = totalObserved > 0 ? Math.min(100, (callsAvoided / totalObserved) * 100) : 0;
      const baselineLatencyMS = st?.baseline_upstream_ms || selectedEndpoint.latency_p50_ms || 0;
      const servedLatencyMS = st?.avg_latency_ms || selectedEndpoint.latency_p50_ms || 0;
      const proxyOverheadMS = selectedEndpoint.proxy_overhead_p50_ms ?? 0;
      const bandwidthSavedBytes = st?.bytes_saved ?? 0;
      const activeBreakers = rl && rl.phase !== 'live' && Boolean(rl.status_reason) ? 1 : 0;
      const varyHeaders = rl?.cache_key_headers?.length
        ? rl.cache_key_headers
        : selectedEndpoint.detected_vary_headers ?? [];
      const bodyFields = rl?.cache_key_body_fields ?? [];

      return {
        filtered: true,
        totalRpm: selectedEndpoint.requests_per_minute || 0,
        bodyEndpoints: selectedEndpoint.has_request_body ? 1 : 0,
        varyEndpoints: varyHeaders.length > 0 ? 1 : 0,
        varyHeaders,
        bodyFields,
        onlineProxies,
        totalProxies: proxies.length || overview.connected_proxies,
        sseProxies,
        anyBypassed,
        l1Items,
        l1Bytes,
        l2Enabled,
        hitL1,
        hitL2,
        stale,
        miss,
        totalHits,
        hitRate,
        shadowTotal,
        shadowAccuracy,
        canaryTotal,
        canaryMismatch,
        totalObserved,
        callsAvoided,
        trafficReductionPct,
        baselineLatencyMS,
        servedLatencyMS,
        proxyOverheadMS,
        bandwidthSavedBytes,
        hasTraffic: selectedEndpoint.requests_per_minute > 0 || totalObserved > 0,
        activeBreakers,
        phase: rl?.phase ?? 'listen',
        ruleVersion: rl?.version ?? 0,
        ttlSeconds: rl?.ttl_seconds ?? 0,
        isLiveRule: rl?.phase === 'live',
        isShadowRule: rl?.phase === 'shadow',
        recentBreakerCount: breakerEvents.filter((b) => rl && b.rule_id === rl.rule_id).length,
      };
    }

    const totalRpm = endpoints.reduce((sum, ep) => sum + (ep.requests_per_minute || 0), 0);
    const bodyEndpoints = endpoints.filter((ep) => ep.has_request_body).length;
    const varyEndpoints = endpoints.filter((ep) => (ep.detected_vary_headers?.length ?? 0) > 0).length;

    let hitL1 = 0;
    let hitL2 = 0;
    let stale = 0;
    let miss = 0;
    let shadowTotal = 0;
    let canaryTotal = 0;
    let canaryMismatch = 0;
    for (const r of rules) {
      hitL1 += r.stats.hit_l1;
      hitL2 += r.stats.hit_l2;
      stale += r.stats.stale;
      miss += r.stats.miss;
      shadowTotal += r.stats.shadow_match + r.stats.shadow_mismatch;
      canaryTotal += r.stats.canary_match + r.stats.canary_mismatch + r.stats.canary_error;
      canaryMismatch += r.stats.canary_mismatch;
    }

    const totalHits = overview.total_cache_hits || hitL1 + hitL2;
    const totalObserved = overview.benefits?.total_requests_observed ?? 0;
    const hasTraffic = totalRpm > 0 || totalObserved > 0 || totalHits + miss > 0;
    const activeBreakers = rules.filter((r) => r.rule.phase !== 'live' && Boolean(r.rule.status_reason)).length;

    return {
      filtered: false,
      totalRpm,
      bodyEndpoints,
      varyEndpoints,
      varyHeaders: [] as string[],
      bodyFields: [] as string[],
      onlineProxies,
      totalProxies: proxies.length || overview.connected_proxies,
      sseProxies,
      anyBypassed,
      l1Items,
      l1Bytes,
      l2Enabled,
      hitL1,
      hitL2,
      stale,
      miss,
      totalHits,
      hitRate: overview.overall_hit_rate,
      shadowTotal,
      shadowAccuracy: overview.avg_shadow_accuracy,
      canaryTotal,
      canaryMismatch,
      totalObserved,
      callsAvoided: overview.benefits.upstream_requests_avoided,
      trafficReductionPct: overview.benefits.traffic_reduction_pct,
      baselineLatencyMS: overview.benefits.avg_baseline_latency_ms,
      servedLatencyMS: overview.benefits.avg_served_latency_ms,
      proxyOverheadMS: overview.benefits.avg_proxy_overhead_ms,
      bandwidthSavedBytes: overview.benefits.bandwidth_saved_bytes,
      hasTraffic,
      activeBreakers,
      phase: 'all',
      ruleVersion: rulesetVersion,
      ttlSeconds: 0,
      isLiveRule: overview.live_rules_count > 0,
      isShadowRule: overview.shadow_rules_count > 0,
      recentBreakerCount: breakerEvents.length,
    };
  }, [overview, proxies, endpoints, rules, breakerEvents, selectedEndpoint, selectedRule, rulesetVersion]);

  // Active live-telemetry packets based on real system state (cluster or single endpoint)
  const livePackets = useMemo<LivePacketSpec[]>(() => {
    const pkts: LivePacketSpec[] = [];
    if (live.hasTraffic) {
      pkts.push({ id: 'p-in', edge: 'e-client-proxy', tone: 'sky', speed: 0.62, offset: 0 });
      pkts.push({ id: 'p-ev', edge: 'e-proxy-cp', tone: 'indigo', speed: 0.36, offset: 0.25 });
    }
    if ((live.totalHits > 0 || live.isShadowRule) && !live.anyBypassed) {
      const cacheTone = live.totalHits > 0 ? 'emerald' : 'indigo';
      pkts.push({ id: 'p-c-req', edge: 'e-proxy-cache', tone: cacheTone, speed: 0.75, offset: 0.15 });
      if (live.totalHits > 0) {
        pkts.push({ id: 'p-c-res', edge: 'e-cache-proxy', tone: 'emerald', speed: 0.75, offset: 0.55 });
        pkts.push({ id: 'p-out-hit', edge: 'e-proxy-client', tone: 'emerald', speed: 0.72, offset: 0.8 });
      }
    }
    if (live.hasTraffic && (live.miss > 0 || live.shadowTotal > 0 || live.isShadowRule || live.totalHits === 0 || live.anyBypassed)) {
      pkts.push({ id: 'p-up-req', edge: 'e-proxy-upstream', tone: 'sky', speed: 0.48, offset: 0.1 });
      pkts.push({ id: 'p-up-res', edge: 'e-upstream-proxy', tone: 'sky', speed: 0.48, offset: 0.6 });
      if (live.totalHits === 0 || live.anyBypassed || live.isShadowRule) {
        pkts.push({ id: 'p-out-miss', edge: 'e-proxy-client', tone: 'sky', speed: 0.55, offset: 0.85 });
      }
    }
    if (live.canaryTotal > 0 || live.isLiveRule) {
      pkts.push({ id: 'p-canary', edge: 'e-proxy-upstream', tone: 'amber', speed: 0.28, offset: 0.45 });
    }
    if (live.sseProxies > 0 && (live.filtered ? Boolean(selectedRule) : rulesetVersion > 0)) {
      pkts.push({ id: 'p-sse', edge: 'e-cp-proxy', tone: 'emerald', speed: 0.3, offset: 0.5 });
    }
    if (live.filtered ? Boolean(selectedEndpoint) : overview.pending_suggestions > 0 || overview.discovered_endpoints > 0) {
      pkts.push({ id: 'p-ui', edge: 'e-cp-ui', tone: 'indigo', speed: 0.26, offset: 0.35 });
    }
    return pkts;
  }, [live, selectedRule, selectedEndpoint, overview.pending_suggestions, overview.discovered_endpoints, rulesetVersion]);

  const toneColor = (tone: 'sky' | 'emerald' | 'amber' | 'indigo') => {
    if (isDark) {
      switch (tone) {
        case 'emerald':
          return '#34d399';
        case 'amber':
          return '#fbbf24';
        case 'indigo':
          return '#818cf8';
        default:
          return '#38bdf8';
      }
    }
    switch (tone) {
      case 'emerald':
        return '#059669';
      case 'amber':
        return '#d97706';
      case 'indigo':
        return '#4f46e5';
      default:
        return '#0284c7';
    }
  };

  useEffect(() => {
    livePacketsRef.current = livePackets;
  }, [livePackets]);

  // Reset step index and progress only when switching mode
  useEffect(() => {
    stepIdxRef.current = 0;
    stepProgressRef.current = 0;
    setStepIdx(0);
  }, [mode]);

  // Animation loop for both Live Telemetry mode and Walkthrough modes
  useEffect(() => {
    let rafId = 0;
    let lastTs: number | null = null;
    const STEP_SEC = 1.65;

    const tick = (ts: number) => {
      if (lastTs === null) lastTs = ts;
      const dt = Math.min(0.1, (ts - lastTs) / 1000);
      lastTs = ts;

      const svg = svgRef.current;
      if (svg) {
        if (mode === 'live-data') {
          if (playing) elapsedSecRef.current += dt;
          for (const pkt of livePacketsRef.current) {
            const pathEl = svg.querySelector<SVGPathElement>(`#${pkt.edge}`);
            const dotEl = dotRefs.current[pkt.id];
            if (!pathEl || !dotEl) continue;
            const len = pathEl.getTotalLength();
            const t = (elapsedSecRef.current * pkt.speed + pkt.offset) % 1;
            const pt = pathEl.getPointAtLength(len * t);
            dotEl.setAttribute('cx', pt.x.toFixed(1));
            dotEl.setAttribute('cy', pt.y.toFixed(1));
          }
        } else {
          const steps = WALKTHROUGH_SCENARIOS[mode].steps;
          if (playing) {
            stepProgressRef.current += dt / STEP_SEC;
            if (stepProgressRef.current >= 1) {
              stepProgressRef.current = stepProgressRef.current % 1;
              stepIdxRef.current = (stepIdxRef.current + 1) % steps.length;
              setStepIdx(stepIdxRef.current);
            }
          }
          const activeStep = steps[stepIdxRef.current % steps.length];
          const pathEl = svg.querySelector<SVGPathElement>(`#${activeStep.edge}`);
          const dotEl = dotRefs.current['walkthrough-dot'];
          if (pathEl && dotEl) {
            const len = pathEl.getTotalLength();
            const pt = pathEl.getPointAtLength(len * Math.min(1, Math.max(0, stepProgressRef.current)));
            dotEl.setAttribute('cx', pt.x.toFixed(1));
            dotEl.setAttribute('cy', pt.y.toFixed(1));
          }
        }
      }

      rafId = window.requestAnimationFrame(tick);
    };

    rafId = window.requestAnimationFrame(tick);
    return () => window.cancelAnimationFrame(rafId);
  }, [mode, playing]);

  const activeWalkthroughStep =
    mode === 'live-data' ? null : WALKTHROUGH_SCENARIOS[mode].steps[stepIdx % WALKTHROUGH_SCENARIOS[mode].steps.length];

  const isEdgeHighlighted = (edgeId: string): 'sky' | 'emerald' | 'amber' | 'indigo' | null => {
    if (activeWalkthroughStep) {
      return activeWalkthroughStep.edge === edgeId ? activeWalkthroughStep.tone : null;
    }
    const found = livePackets.find((p) => p.edge === edgeId);
    return found ? found.tone : null;
  };

  const isNodeHighlighted = (nodeId: string): boolean => {
    if (activeWalkthroughStep) {
      return activeWalkthroughStep.from === nodeId || activeWalkthroughStep.to === nodeId;
    }
    return false;
  };

  const mutedStroke = isDark ? '#475569' : '#94a3b8';
  const cardFill = isDark ? '#0f172a' : '#ffffff';
  const cardStroke = isDark ? '#1e293b' : '#cbd5e1';
  const fgText = isDark ? '#f1f5f9' : '#0f172a';
  const mutedText = isDark ? '#94a3b8' : '#64748b';
  const dividerStroke = isDark ? '#1e293b' : '#e2e8f0';

  const edgeStrokeProps = (edgeId: string) => {
    const tone = isEdgeHighlighted(edgeId);
    if (!tone) {
      return {
        stroke: mutedStroke,
        strokeOpacity: 0.35,
        strokeWidth: 1.7,
        markerEnd: 'url(#caas-arr-muted)',
      };
    }
    return {
      stroke: toneColor(tone),
      strokeOpacity: activeWalkthroughStep ? 0.95 : 0.72,
      strokeWidth: activeWalkthroughStep ? 2.5 : 2,
      markerEnd: `url(#caas-arr-${tone})`,
    };
  };

  const modes: { id: FlowMode; label: string }[] = [
    { id: 'live-data', label: 'Live Telemetry' },
    { id: 'proxy', label: 'Proxy' },
    { id: 'discovery', label: 'Discovery' },
    { id: 'shadow', label: 'Shadow' },
    { id: 'live', label: 'Live + Canary' },
    { id: 'post', label: 'POST Body/Headers' },
  ];

  return (
    <section className="card p-5">
      {/* Header + Mode Switcher */}
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <div className="flex h-8 w-8 items-center justify-center rounded-lg border border-sky-200 bg-sky-50 text-sky-600 dark:border-sky-500/30 dark:bg-sky-500/10 dark:text-sky-400">
            <Workflow className="h-4 w-4" />
          </div>
          <div>
            <div className="flex items-center gap-2">
              <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">
                Live Traffic &amp; Control Flow
              </h2>
              <span
                className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 font-mono text-[10px] font-semibold ${
                  live.hasTraffic
                    ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-300'
                    : 'border-slate-200 bg-slate-100 text-slate-500 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-400'
                }`}
              >
                <Radio className={`h-2.5 w-2.5 ${live.hasTraffic ? 'animate-pulse' : ''}`} />
                {live.hasTraffic ? `${live.totalRpm.toFixed(1)} req/m` : 'Idle'}
              </span>
            </div>
            <p className="text-[11px] text-slate-500 dark:text-slate-400">
              Real-time data-plane caching path, async analyzer ingestion, and SSE ruleset push (click any node to open)
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          {mode === 'live-data' && (
            <div className="flex items-center gap-1.5">
              <select
                value={selectedEndpointId}
                onChange={(e) => setSelectedEndpointId(e.target.value)}
                aria-label="Filter live telemetry by endpoint"
                className="input-field max-w-[260px] truncate py-1 font-mono text-[11px]"
              >
                <option value="all">All Endpoints ({endpoints.length})</option>
                {sortedEndpoints.map((ep) => (
                  <option key={ep.id} value={ep.id}>
                    {ep.method} {ep.route_template} ({ep.service_id})
                  </option>
                ))}
              </select>
              {selectedEndpoint && (
                <button
                  type="button"
                  onClick={() => onInspectEndpoint({ endpointId: selectedEndpoint.id })}
                  className="btn-secondary !px-2 !py-1.5 text-[11px]"
                  title="Inspect endpoint diagnostics"
                >
                  <ExternalLink className="h-3 w-3" />
                  Inspect
                </button>
              )}
            </div>
          )}

          <div className="flex items-center gap-1 overflow-x-auto rounded-lg border border-slate-200 bg-surface-850 p-0.5 dark:border-slate-800 dark:bg-surface-950">
            {modes.map((m) => (
              <button
                key={m.id}
                type="button"
                onClick={() => setMode(m.id)}
                className={`whitespace-nowrap rounded-md px-2.5 py-1 text-[11px] font-medium transition ${
                  mode === m.id
                    ? 'bg-sky-600 text-white shadow-sm dark:bg-sky-500 dark:text-slate-950'
                    : 'text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200'
                }`}
              >
                {m.label}
              </button>
            ))}
          </div>

          <button
            type="button"
            onClick={() => setPlaying((p) => !p)}
            className="btn-secondary !px-2.5 !py-1.5 text-[11px]"
            title={playing ? 'Pause animation' : 'Resume animation'}
          >
            {playing ? <Pause className="h-3 w-3" /> : <Play className="h-3 w-3" />}
            {playing ? 'Pause' : 'Play'}
          </button>
        </div>
      </div>

      {/* Interactive SVG Flow Diagram */}
      <div className="w-full overflow-x-auto">
        <svg
          ref={svgRef}
          viewBox="0 0 860 310"
          className="block h-auto w-full min-w-[720px] select-none"
          role="img"
          aria-label="Live CaaS traffic flow diagram"
        >
          <defs>
            <marker id="caas-arr-muted" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
              <path d="M 1 2 L 8 5 L 1 8 z" fill={mutedStroke} fillOpacity="0.55" />
            </marker>
            <marker id="caas-arr-sky" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
              <path d="M 1 2 L 8 5 L 1 8 z" fill={toneColor('sky')} />
            </marker>
            <marker id="caas-arr-emerald" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
              <path d="M 1 2 L 8 5 L 1 8 z" fill={toneColor('emerald')} />
            </marker>
            <marker id="caas-arr-amber" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
              <path d="M 1 2 L 8 5 L 1 8 z" fill={toneColor('amber')} />
            </marker>
            <marker id="caas-arr-indigo" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
              <path d="M 1 2 L 8 5 L 1 8 z" fill={toneColor('indigo')} />
            </marker>
          </defs>

          {/* Data Plane / Control Plane Divider */}
          <line x1="12" y1="184" x2="848" y2="184" stroke={dividerStroke} strokeDasharray="5 4" strokeWidth="1" />
          <text x="16" y="176" fontSize="11" fontWeight="600" fill={mutedText}>
            DATA PLANE · HOT PATH
          </text>
          <text x="16" y="200" fontSize="11" fontWeight="600" fill={mutedText}>
            CONTROL PLANE · ASYNC ANALYSIS &amp; SSE SYNC
          </text>

          {/* Edges */}
          <g fill="none" strokeLinecap="round">
            <path id="e-client-proxy" d="M 168 68 L 266 68" {...edgeStrokeProps('e-client-proxy')} />
            <path id="e-proxy-client" d="M 266 100 L 168 100" {...edgeStrokeProps('e-proxy-client')} />

            <path id="e-proxy-cache" d="M 454 56 L 558 44" {...edgeStrokeProps('e-proxy-cache')} />
            <path id="e-cache-proxy" d="M 558 66 L 454 76" {...edgeStrokeProps('e-cache-proxy')} />

            <path id="e-proxy-upstream" d="M 454 102 L 558 124" {...edgeStrokeProps('e-proxy-upstream')} />
            <path id="e-upstream-proxy" d="M 558 144 L 454 120" {...edgeStrokeProps('e-upstream-proxy')} />

            <path id="e-proxy-cp" d="M 332 142 L 332 214" strokeDasharray="5 4" {...edgeStrokeProps('e-proxy-cp')} />
            <path id="e-cp-proxy" d="M 388 214 L 388 142" strokeDasharray="5 4" {...edgeStrokeProps('e-cp-proxy')} />

            <path id="e-cp-ui" d="M 520 246 L 610 246" {...edgeStrokeProps('e-cp-ui')} />
            <path id="e-ui-cp" d="M 610 272 L 520 272" {...edgeStrokeProps('e-ui-cp')} />
          </g>

          {/* Live Edge Labels */}
          <g fontSize="11" fontFamily="ui-monospace, SFMono-Regular, Menlo, monospace" fill={mutedText}>
            <text x="217" y="58" textAnchor="middle">
              {live.totalRpm > 0 ? `${live.totalRpm.toFixed(0)} req/m` : 'HTTP'}
            </text>
            <text x="217" y="116" textAnchor="middle" fill={live.totalHits > 0 ? toneColor('emerald') : mutedText}>
              {live.totalHits > 0
                ? `Hit ${formatRatePct(live.hitRate)}`
                : live.isShadowRule
                  ? 'SHADOW'
                  : live.filtered
                    ? 'BYPASS'
                    : 'Response'}
            </text>
            <text x="506" y="38" textAnchor="middle" fill={live.totalHits > 0 ? toneColor('emerald') : mutedText}>
              {live.totalHits > 0 ? `${formatNumber(live.totalHits)} hits` : live.isShadowRule ? 'Shadow cache' : 'L1/L2'}
            </text>
            <text x="506" y="156" textAnchor="middle">
              {live.baselineLatencyMS > 0 ? formatLatency(live.baselineLatencyMS) : 'Upstream'}
            </text>
            <text x="322" y="176" textAnchor="end">
              Events
            </text>
            <text x="398" y="176" textAnchor="start" fill={live.sseProxies > 0 ? toneColor('emerald') : mutedText}>
              {live.filtered && selectedRule ? `Rule v${live.ruleVersion}` : `SSE v${rulesetVersion}`}
            </text>
            <text x="565" y="238" textAnchor="middle">
              REST API
            </text>
          </g>

          {/* 1. Client Node */}
          <g transform="translate(14, 42)">
            <rect
              width="150"
              height="84"
              rx="12"
              fill={cardFill}
              stroke={isNodeHighlighted('n-client') ? toneColor('sky') : cardStroke}
              strokeWidth={isNodeHighlighted('n-client') ? 2.2 : 1.4}
            />
            <text x="75" y="26" textAnchor="middle" fontSize="13" fontWeight="600" fill={fgText}>
              {selectedEndpoint ? `${selectedEndpoint.method} Client` : 'Clients'}
            </text>
            <text x="75" y="47" textAnchor="middle" fontSize="12" fontFamily="ui-monospace, monospace" fill={toneColor('sky')}>
              {formatNumber(live.totalObserved)} reqs
            </text>
            <text x="75" y="68" textAnchor="middle" fontSize="11" fill={mutedText}>
              {selectedEndpoint
                ? `${selectedEndpoint.distinct_keys} keys · ${selectedEndpoint.requests_per_minute.toFixed(1)}/m`
                : live.bodyEndpoints > 0
                  ? `${live.bodyEndpoints} POST/body · ${live.varyEndpoints} Vary`
                  : 'GET / POST API traffic'}
            </text>
          </g>

          {/* 2. caas-proxy Node */}
          <g transform="translate(270, 32)" className="cursor-pointer" onClick={() => onNavigate('proxies')}>
            <rect
              width="180"
              height="108"
              rx="12"
              fill={cardFill}
              stroke={
                isNodeHighlighted('n-proxy')
                  ? toneColor('sky')
                  : live.anyBypassed
                    ? toneColor('amber')
                    : toneColor('sky')
              }
              strokeWidth={isNodeHighlighted('n-proxy') ? 2.4 : 1.6}
            />
            <text x="90" y="26" textAnchor="middle" fontSize="13" fontWeight="600" fill={fgText}>
              caas-proxy
            </text>
            <text x="90" y="47" textAnchor="middle" fontSize="12" fontFamily="ui-monospace, monospace" fill={live.onlineProxies > 0 ? toneColor('emerald') : mutedText}>
              {selectedEndpoint
                ? `Phase: ${live.phase.toUpperCase()}`
                : `${live.onlineProxies}/${live.totalProxies} online · ${live.sseProxies} SSE`}
            </text>
            <text x="90" y="68" textAnchor="middle" fontSize="11" fill={mutedText}>
              {selectedEndpoint
                ? live.bodyFields.length > 0
                  ? `Key: Body(${live.bodyFields.length}) + Vary(${live.varyHeaders.length})`
                  : selectedEndpoint.has_request_body
                    ? `Key: Body Hash + Vary(${live.varyHeaders.length})`
                    : live.varyHeaders.length > 0
                      ? `Key: Path + Vary(${live.varyHeaders.length})`
                      : 'Key: Method + Path + Query'
                : 'Key: Method + Path + Vary + Body'}
            </text>
            <text x="90" y="89" textAnchor="middle" fontSize="11" fontFamily="ui-monospace, monospace" fill={mutedText}>
              {live.anyBypassed
                ? 'Bypass Mode Active'
                : `Overhead ${formatLatency(live.proxyOverheadMS)}`}
            </text>
          </g>

          {/* 3. Cache (L1/L2) Node */}
          <g
            transform="translate(562, 12)"
            className="cursor-pointer"
            onClick={() =>
              selectedEndpoint
                ? onInspectEndpoint({ endpointId: selectedEndpoint.id })
                : onNavigate('live')
            }
          >
            <rect
              width="278"
              height="74"
              rx="12"
              fill={cardFill}
              stroke={isNodeHighlighted('n-cache') ? toneColor('emerald') : live.totalHits > 0 ? toneColor('emerald') : cardStroke}
              strokeWidth={isNodeHighlighted('n-cache') ? 2.2 : 1.4}
            />
            <text x="139" y="25" textAnchor="middle" fontSize="13" fontWeight="600" fill={fgText}>
              {selectedEndpoint
                ? selectedRule
                  ? `Cache Rule (TTL ${formatDuration(live.ttlSeconds)})`
                  : 'Cache Tier (Unmatched / Bypass)'
                : `Cache Tier (${live.l2Enabled ? 'L1 RAM + L2 Redis' : 'L1 In-Memory LRU'})`}
            </text>
            <text x="139" y="45" textAnchor="middle" fontSize="12" fontFamily="ui-monospace, monospace" fill={live.totalHits > 0 ? toneColor('emerald') : mutedText}>
              {selectedEndpoint
                ? selectedRule
                  ? `${formatRatePct(live.hitRate)} hit · ${formatBytes(live.bandwidthSavedBytes)} saved`
                  : 'No active cache rule for endpoint'
                : `${formatNumber(live.l1Items)} items · ${formatBytes(live.l1Bytes)} · ${formatRatePct(live.hitRate)} hit`}
            </text>
            <text x="139" y="63" textAnchor="middle" fontSize="11" fill={mutedText}>
              L1: {formatNumber(live.hitL1)} · L2: {formatNumber(live.hitL2)} · Stale: {formatNumber(live.stale)}
            </text>
          </g>

          {/* 4. Upstream API Node */}
          <g transform="translate(562, 98)" className="cursor-pointer" onClick={() => onNavigate('proxies')}>
            <rect
              width="278"
              height="74"
              rx="12"
              fill={cardFill}
              stroke={isNodeHighlighted('n-upstream') ? toneColor('amber') : cardStroke}
              strokeWidth={isNodeHighlighted('n-upstream') ? 2.2 : 1.4}
            />
            <text x="139" y="25" textAnchor="middle" fontSize="13" fontWeight="600" fill={fgText}>
              {selectedEndpoint
                ? `Upstream · ${selectedEndpoint.service_id}`
                : `Upstream APIs (${services.length || overview.services_count} services)`}
            </text>
            <text x="139" y="45" textAnchor="middle" fontSize="12" fontFamily="ui-monospace, monospace" fill={toneColor('sky')}>
              {formatNumber(live.callsAvoided)} calls avoided (-{live.trafficReductionPct.toFixed(1)}%)
            </text>
            <text x="139" y="63" textAnchor="middle" fontSize="11" fill={mutedText}>
              {selectedEndpoint
                ? `p50 ${formatLatency(selectedEndpoint.latency_p50_ms)} · p95 ${formatLatency(selectedEndpoint.latency_p95_ms)} · Canary ${formatNumber(live.canaryTotal)}`
                : `Misses: ${formatNumber(live.miss)} · Canary checks: ${formatNumber(live.canaryTotal)}`}
            </text>
          </g>

          {/* 5. Control Plane (Analyzer + Lifecycle) Node */}
          <g
            transform="translate(200, 218)"
            className="cursor-pointer"
            onClick={() =>
              selectedEndpoint
                ? onInspectEndpoint({ endpointId: selectedEndpoint.id })
                : onNavigate('endpoints')
            }
          >
            <rect
              width="316"
              height="80"
              rx="12"
              fill={cardFill}
              stroke={isNodeHighlighted('n-cp') ? toneColor('indigo') : cardStroke}
              strokeWidth={isNodeHighlighted('n-cp') ? 2.2 : 1.4}
            />
            <text x="158" y="25" textAnchor="middle" fontSize="13" fontWeight="600" fill={fgText}>
              caas-cp (Analyzer &amp; Lifecycle)
            </text>
            <text x="158" y="46" textAnchor="middle" fontSize="12" fontFamily="ui-monospace, monospace" fill={toneColor('indigo')}>
              {selectedEndpoint
                ? `Auth: ${selectedEndpoint.auth_safety}`
                : `${overview.discovered_endpoints} endpoints · ${overview.pending_suggestions} suggestions`}
            </text>
            <text x="158" y="66" textAnchor="middle" fontSize="11" fill={mutedText}>
              {selectedEndpoint
                ? `Stability p10 ${formatDuration(selectedEndpoint.stability_p10_seconds)} / p50 ${formatDuration(selectedEndpoint.stability_p50_seconds)} · ${selectedEndpoint.hash_changes_observed} chg`
                : `Shadow acc ${formatRatePct(live.shadowAccuracy)} · Ruleset v${rulesetVersion}`}
            </text>
          </g>

          {/* 6. Dashboard UI Node */}
          <g
            transform="translate(614, 218)"
            className="cursor-pointer"
            onClick={() =>
              selectedEndpoint
                ? onInspectEndpoint({ endpointId: selectedEndpoint.id })
                : onNavigate('suggestions')
            }
          >
            <rect
              width="226"
              height="80"
              rx="12"
              fill={cardFill}
              stroke={isNodeHighlighted('n-ui') ? toneColor('indigo') : live.activeBreakers > 0 ? toneColor('amber') : cardStroke}
              strokeWidth={isNodeHighlighted('n-ui') ? 2.2 : 1.4}
            />
            <text x="113" y="25" textAnchor="middle" fontSize="13" fontWeight="600" fill={fgText}>
              caas-ui Operator
            </text>
            <text x="113" y="46" textAnchor="middle" fontSize="12" fontFamily="ui-monospace, monospace" fill={toneColor('emerald')}>
              {selectedEndpoint
                ? selectedRule
                  ? `${selectedRule.rule.phase.toUpperCase()} · Shadow ${formatRatePct(live.shadowAccuracy)}`
                  : selectedEndpoint.block_reason
                    ? 'Blocked from caching'
                    : 'Awaiting Shadow / Rule'
                : `${overview.live_rules_count} Live · ${overview.shadow_rules_count} Shadow`}
            </text>
            <text x="113" y="66" textAnchor="middle" fontSize="11" fill={live.activeBreakers > 0 ? toneColor('amber') : mutedText}>
              {live.activeBreakers > 0
                ? `${live.activeBreakers} circuit-breaker alert${live.activeBreakers > 1 ? 's' : ''}`
                : selectedEndpoint?.block_reason
                  ? selectedEndpoint.block_reason.slice(0, 32)
                  : 'Auth-Safety & Drift Guardrails OK'}
            </text>
          </g>

          {/* Animated Packets */}
          <g>
            {mode === 'live-data'
              ? livePackets.map((pkt) => (
                  <circle
                    key={pkt.id}
                    ref={(el) => {
                      dotRefs.current[pkt.id] = el;
                    }}
                    r="5"
                    fill={toneColor(pkt.tone)}
                    cx="-20"
                    cy="-20"
                    style={{ filter: `drop-shadow(0 0 4px ${toneColor(pkt.tone)})` }}
                  />
                ))
              : activeWalkthroughStep && (
                  <circle
                    ref={(el) => {
                      dotRefs.current['walkthrough-dot'] = el;
                    }}
                    r="5.5"
                    fill={toneColor(activeWalkthroughStep.tone)}
                    cx="-20"
                    cy="-20"
                    style={{ filter: `drop-shadow(0 0 5px ${toneColor(activeWalkthroughStep.tone)})` }}
                  />
                )}
          </g>
        </svg>
      </div>

      {/* Footer Status Strip */}
      <div className="mt-3 flex flex-wrap items-center justify-between gap-2 border-t border-slate-200/80 pt-3 text-xs dark:border-slate-800/80">
        {mode === 'live-data' ? (
          <>
            <div className="flex flex-wrap items-center gap-3 text-[11px] text-slate-600 dark:text-slate-400">
              <span className="inline-flex items-center gap-1.5">
                <span className="h-2 w-2 rounded-full bg-emerald-500" />
                Cache Hit / SSE Sync
              </span>
              <span className="inline-flex items-center gap-1.5">
                <span className="h-2 w-2 rounded-full bg-sky-500" />
                Client / Upstream Miss
              </span>
              <span className="inline-flex items-center gap-1.5">
                <span className="h-2 w-2 rounded-full bg-indigo-500" />
                Async Analyzer Events
              </span>
              <span className="inline-flex items-center gap-1.5">
                <span className="h-2 w-2 rounded-full bg-amber-500" />
                Canary / SWR Probes
              </span>
            </div>
            <span className="font-mono text-[11px] text-slate-500 dark:text-slate-400">
              Saved {formatBytes(live.bandwidthSavedBytes)} bandwidth · Avg served{' '}
              {formatLatency(live.servedLatencyMS)}
            </span>
          </>
        ) : (
          activeWalkthroughStep && (
            <>
              <div className="flex items-center gap-2 min-w-0">
                <span className="shrink-0 rounded border border-slate-200 bg-surface-850 px-2 py-0.5 font-mono text-[11px] font-semibold text-slate-700 dark:border-slate-700 dark:bg-surface-950 dark:text-slate-200">
                  {stepIdx + 1}/{WALKTHROUGH_SCENARIOS[mode].steps.length}
                </span>
                <span className="truncate text-xs text-slate-700 dark:text-slate-200">
                  {activeWalkthroughStep.label}
                </span>
              </div>
              <span className="shrink-0 font-mono text-[11px] text-slate-500 dark:text-slate-400">
                {WALKTHROUGH_SCENARIOS[mode].badge}
              </span>
            </>
          )
        )}
      </div>
    </section>
  );
}
