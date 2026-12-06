export function formatRatePct(rate: number | undefined | null, decimals = 1): string {
  if (rate === undefined || rate === null || Number.isNaN(rate)) return '0.0%';
  const clamped = Math.max(0, Math.min(1, rate));
  return `${(clamped * 100).toFixed(decimals)}%`;
}

export function formatPctValue(pct: number | undefined | null, decimals = 1): string {
  if (pct === undefined || pct === null || Number.isNaN(pct)) return '0.0%';
  return `${pct.toFixed(decimals)}%`;
}

export function formatDuration(seconds: number | undefined | null): string {
  if (seconds === undefined || seconds === null || Number.isNaN(seconds) || seconds <= 0) {
    return '0s';
  }
  if (seconds < 1) {
    return `${Math.round(seconds * 1000)}ms`;
  }
  if (seconds < 60) {
    return `${Math.round(seconds)}s`;
  }
  if (seconds < 3600) {
    const mins = Math.floor(seconds / 60);
    const rem = Math.round(seconds % 60);
    return rem > 0 ? `${mins}m ${rem}s` : `${mins}m`;
  }
  const hrs = Math.floor(seconds / 3600);
  const mins = Math.floor((seconds % 3600) / 60);
  return mins > 0 ? `${hrs}h ${mins}m` : `${hrs}h`;
}

export function formatNumber(n: number | undefined | null): string {
  if (n === undefined || n === null || Number.isNaN(n)) return '0';
  if (Math.abs(n) >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (Math.abs(n) >= 10_000) return `${(n / 1_000).toFixed(1)}K`;
  return n.toLocaleString();
}

export function formatBytes(bytes: number | undefined | null): string {
  if (!bytes || bytes <= 0) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

export function formatTimeSaved(ms: number | undefined | null): string {
  if (ms === undefined || ms === null || Number.isNaN(ms) || ms <= 0) return '0ms';
  if (ms < 999.5) {
    if (ms < 1) return `${ms.toFixed(1)}ms`;
    return `${Math.round(ms)}ms`;
  }
  const seconds = ms / 1000;
  if (seconds < 59.95) {
    return `${seconds.toFixed(1)}s`;
  }
  const totalSeconds = Math.round(seconds);
  if (totalSeconds < 3600) {
    const mins = Math.floor(totalSeconds / 60);
    const remSec = totalSeconds % 60;
    return remSec > 0 ? `${mins}m ${remSec}s` : `${mins}m`;
  }
  const totalMinutes = Math.round(ms / 60_000);
  const hrs = Math.floor(totalMinutes / 60);
  const remMin = totalMinutes % 60;
  return remMin > 0 ? `${hrs}h ${remMin}m` : `${hrs}h`;
}

export function formatLatency(ms: number | undefined | null): string {
  if (ms === undefined || ms === null || Number.isNaN(ms)) return '0 ms';
  if (ms < 1 && ms > 0) return `${ms.toFixed(2)} ms`;
  if (ms < 100) return `${ms.toFixed(1)} ms`;
  return `${Math.round(ms)} ms`;
}

export function formatRelativeTime(iso: string | undefined | null): string {
  if (!iso) return '—';
  const date = new Date(iso);
  if (Number.isNaN(date.getTime()) || date.getFullYear() < 2000) return '—';
  const diffSec = Math.floor((Date.now() - date.getTime()) / 1000);
  if (diffSec < 5) return 'just now';
  if (diffSec < 60) return `${diffSec}s ago`;
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)}m ago`;
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)}h ago`;
  return `${Math.floor(diffSec / 86400)}d ago`;
}

export function formatClockTime(date: Date | string | null | undefined): string {
  if (!date) return '—';
  const d = typeof date === 'string' ? new Date(date) : date;
  if (Number.isNaN(d.getTime())) return '—';
  return d.toLocaleTimeString([], { hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

export interface StatusReasonDescription {
  title: string;
  detail: string;
  guidance?: string;
}

export function describeStatusReason(
  reason: string | undefined | null,
  ctx?: {
    driftRate?: number;
    maxDriftRate?: number;
    sampleCount?: number;
    ttlSeconds?: number;
  },
): StatusReasonDescription {
  const code = (reason ?? '').trim();
  switch (code) {
    case 'auto_demoted_drift': {
      const hasDrift = ctx?.driftRate !== undefined && ctx.driftRate > 0;
      const hasMax = ctx?.maxDriftRate !== undefined && ctx.maxDriftRate > 0;
      const hasSamples = ctx?.sampleCount !== undefined && ctx.sampleCount > 0;

      let detail: string;
      if (hasDrift && hasMax) {
        detail = `Cached responses stopped matching live upstream responses on ${formatRatePct(ctx.driftRate)} of canary checks${
          hasSamples ? ` (${ctx.sampleCount} samples)` : ''
        }, exceeding the ${formatRatePct(ctx.maxDriftRate)} drift limit. CaaS automatically moved this rule back to Shadow mode to avoid serving stale data.`;
      } else if (hasDrift) {
        detail = `Cached responses stopped matching live upstream responses on ${formatRatePct(ctx.driftRate)} of canary checks${
          hasSamples ? ` (${ctx.sampleCount} samples)` : ''
        }. CaaS automatically moved this rule back to Shadow mode to avoid serving stale data.`;
      } else {
        detail =
          'Cached responses started diverging from live upstream responses beyond the allowed drift limit, so CaaS automatically moved this rule back to Shadow mode to avoid serving stale data.';
      }

      const ttlHint = ctx?.ttlSeconds ? ` (currently ${formatDuration(ctx.ttlSeconds)})` : '';
      return {
        title: 'Auto-demoted due to response drift',
        detail,
        guidance: `Try shortening the TTL${ttlHint}, raising the Max Drift Threshold if periodic updates are expected, or waiting for upstream responses to stabilize before re-promoting.`,
      };
    }
    case 'manual_demote_to_shadow':
      return {
        title: 'Demoted to Shadow by operator',
        detail: 'Moved back to Shadow mode manually so it validates accuracy silently without serving cached responses.',
      };
    case 'manual_demote_to_proxy':
      return {
        title: 'Demoted to Proxy-only (Paused)',
        detail: 'Moved out of Shadow validation into Paused (proxy-only) mode. Requests are forwarded directly to upstream without caching or shadow checks.',
      };
    case 'manual_rollback':
      return {
        title: 'Rolled back by operator',
        detail: 'Manually removed from Live caching and returned to a non-serving phase.',
      };
    case 'emergency_pause_all':
      return {
        title: 'Paused by Emergency Kill-Switch',
        detail: 'All active rules were paused during an emergency stop. Proxies are bypassing cache and forwarding traffic directly to upstream.',
      };
    case 'resume_shadow_validation':
      return {
        title: 'Resumed in Shadow validation',
        detail: 'Moved from Paused into Shadow mode to re-verify cache accuracy before promoting to Live.',
      };
    default:
      return {
        title: 'Moved out of Live mode',
        detail: code ? `Operator note: ${code}` : 'This rule is not currently serving cached responses.',
      };
  }
}
