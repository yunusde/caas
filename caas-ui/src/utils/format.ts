import { DEFAULT_LANGUAGE, translate, type TranslationKey, type TranslationParams } from '../i18n';

type Translator = (key: TranslationKey, params?: TranslationParams) => string;

const defaultT: Translator = (key, params) => translate(DEFAULT_LANGUAGE, key, params);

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

export function formatRelativeTime(
  iso: string | undefined | null,
  t: Translator = defaultT,
): string {
  if (!iso) return '—';
  const date = new Date(iso);
  if (Number.isNaN(date.getTime()) || date.getFullYear() < 2000) return '—';
  const diffSec = Math.floor((Date.now() - date.getTime()) / 1000);
  if (diffSec < 5) return t('time.justNow');
  if (diffSec < 60) return t('time.secondsAgo', { n: diffSec });
  if (diffSec < 3600) return t('time.minutesAgo', { n: Math.floor(diffSec / 60) });
  if (diffSec < 86400) return t('time.hoursAgo', { n: Math.floor(diffSec / 3600) });
  return t('time.daysAgo', { n: Math.floor(diffSec / 86400) });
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
  t: Translator = defaultT,
): StatusReasonDescription {
  const code = (reason ?? '').trim();
  switch (code) {
    case 'auto_demoted_drift': {
      const hasDrift = ctx?.driftRate !== undefined && ctx.driftRate > 0;
      const hasMax = ctx?.maxDriftRate !== undefined && ctx.maxDriftRate > 0;
      const hasSamples = ctx?.sampleCount !== undefined && ctx.sampleCount > 0;
      const samples = hasSamples
        ? t('statusReason.auto_demoted_drift.samplesSuffix', { count: ctx!.sampleCount! })
        : '';

      let detail: string;
      if (hasDrift && hasMax) {
        detail = t('statusReason.auto_demoted_drift.detailWithMax', {
          drift: formatRatePct(ctx!.driftRate),
          samples,
          max: formatRatePct(ctx!.maxDriftRate),
        });
      } else if (hasDrift) {
        detail = t('statusReason.auto_demoted_drift.detailNoMax', {
          drift: formatRatePct(ctx!.driftRate),
          samples,
        });
      } else {
        detail = t('statusReason.auto_demoted_drift.detailGeneric');
      }

      const ttlHint = ctx?.ttlSeconds
        ? t('statusReason.auto_demoted_drift.ttlHint', { ttl: formatDuration(ctx.ttlSeconds) })
        : '';
      return {
        title: t('statusReason.auto_demoted_drift.title'),
        detail,
        guidance: t('statusReason.auto_demoted_drift.guidance', { ttlHint }),
      };
    }
    case 'manual_demote_to_shadow':
      return {
        title: t('statusReason.manual_demote_to_shadow.title'),
        detail: t('statusReason.manual_demote_to_shadow.detail'),
      };
    case 'manual_demote_to_proxy':
      return {
        title: t('statusReason.manual_demote_to_proxy.title'),
        detail: t('statusReason.manual_demote_to_proxy.detail'),
      };
    case 'manual_rollback':
      return {
        title: t('statusReason.manual_rollback.title'),
        detail: t('statusReason.manual_rollback.detail'),
      };
    case 'emergency_pause_all':
      return {
        title: t('statusReason.emergency_pause_all.title'),
        detail: t('statusReason.emergency_pause_all.detail'),
      };
    case 'resume_shadow_validation':
      return {
        title: t('statusReason.resume_shadow_validation.title'),
        detail: t('statusReason.resume_shadow_validation.detail'),
      };
    case 'endpoint_hidden':
      return {
        title: t('statusReason.endpoint_hidden.title'),
        detail: t('statusReason.endpoint_hidden.detail'),
      };
    default:
      return {
        title: t('statusReason.default.title'),
        detail: code
          ? t('statusReason.default.detailWithCode', { code })
          : t('statusReason.default.detailGeneric'),
      };
  }
}
