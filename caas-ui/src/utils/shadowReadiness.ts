import { useEffect, useState } from 'react';
import type { CacheRule, RuleRuntimeStats } from '../api/types';
import { DEFAULT_LANGUAGE, translate, type TranslationKey, type TranslationParams } from '../i18n';
import { formatDuration } from './format';

type Translator = (key: TranslationKey, params?: TranslationParams) => string;
const defaultT: Translator = (key, params) => translate(DEFAULT_LANGUAGE, key, params);

export interface ShadowReadinessConfig {
  minSamples: number;
  maxSamples: number;
  tpsMultiplierSeconds: number;
  minAccuracyPct: number;
  minSoakSeconds: number;
  maxSoakSeconds: number;
  soakTtlMultiplier: number;
}

export const DEFAULT_SHADOW_READINESS_CONFIG: ShadowReadinessConfig = {
  minSamples: 100,
  maxSamples: 20000,
  tpsMultiplierSeconds: 300,
  minAccuracyPct: 95,
  minSoakSeconds: 30,
  maxSoakSeconds: 600,
  soakTtlMultiplier: 2,
};

const STORAGE_KEY = 'caas.shadowReadinessConfig.v1';
const CONFIG_EVENT = 'caas:shadow-readiness-config';

function clampNumber(val: unknown, fallback: number, min: number, max: number): number {
  const n = typeof val === 'number' ? val : Number(val);
  if (!Number.isFinite(n)) return fallback;
  return Math.min(max, Math.max(min, n));
}

export function sanitizeShadowReadinessConfig(
  raw: Partial<ShadowReadinessConfig> | null | undefined,
): ShadowReadinessConfig {
  const d = DEFAULT_SHADOW_READINESS_CONFIG;
  const minSamples = Math.round(clampNumber(raw?.minSamples, d.minSamples, 1, 100000));
  const maxSamples = Math.round(
    clampNumber(raw?.maxSamples, d.maxSamples, minSamples, 1000000),
  );
  const tpsMultiplierSeconds = Math.round(
    clampNumber(raw?.tpsMultiplierSeconds, d.tpsMultiplierSeconds, 0, 86400),
  );
  const minAccuracyPct = Number(
    clampNumber(raw?.minAccuracyPct, d.minAccuracyPct, 50, 100).toFixed(1),
  );
  const minSoakSeconds = Math.round(
    clampNumber(raw?.minSoakSeconds, d.minSoakSeconds, 0, 86400),
  );
  const maxSoakSeconds = Math.round(
    clampNumber(raw?.maxSoakSeconds, d.maxSoakSeconds, minSoakSeconds, 86400),
  );
  const soakTtlMultiplier = Number(
    clampNumber(raw?.soakTtlMultiplier, d.soakTtlMultiplier, 0, 20).toFixed(1),
  );

  return {
    minSamples,
    maxSamples,
    tpsMultiplierSeconds,
    minAccuracyPct,
    minSoakSeconds,
    maxSoakSeconds,
    soakTtlMultiplier,
  };
}

export function loadShadowReadinessConfig(): ShadowReadinessConfig {
  if (typeof window === 'undefined') return DEFAULT_SHADOW_READINESS_CONFIG;
  try {
    const stored = window.localStorage.getItem(STORAGE_KEY);
    if (!stored) return DEFAULT_SHADOW_READINESS_CONFIG;
    return sanitizeShadowReadinessConfig(JSON.parse(stored) as Partial<ShadowReadinessConfig>);
  } catch {
    return DEFAULT_SHADOW_READINESS_CONFIG;
  }
}

export function saveShadowReadinessConfig(
  patch: Partial<ShadowReadinessConfig>,
): ShadowReadinessConfig {
  const next = sanitizeShadowReadinessConfig({
    ...loadShadowReadinessConfig(),
    ...patch,
  });
  if (typeof window !== 'undefined') {
    try {
      window.localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
    } catch {
      // Ignore storage quota errors in restricted browsers.
    }
    window.dispatchEvent(new CustomEvent(CONFIG_EVENT, { detail: next }));
  }
  return next;
}

export function resetShadowReadinessConfig(): ShadowReadinessConfig {
  if (typeof window !== 'undefined') {
    try {
      window.localStorage.removeItem(STORAGE_KEY);
    } catch {
      // Ignore storage errors.
    }
    window.dispatchEvent(
      new CustomEvent(CONFIG_EVENT, { detail: DEFAULT_SHADOW_READINESS_CONFIG }),
    );
  }
  return DEFAULT_SHADOW_READINESS_CONFIG;
}

export function useShadowReadinessConfig(): {
  config: ShadowReadinessConfig;
  updateConfig: (patch: Partial<ShadowReadinessConfig>) => void;
  resetConfig: () => void;
} {
  const [config, setConfig] = useState<ShadowReadinessConfig>(() =>
    loadShadowReadinessConfig(),
  );

  useEffect(() => {
    const onCustom = (ev: Event) => {
      const detail = (ev as CustomEvent<ShadowReadinessConfig>).detail;
      setConfig(detail ? sanitizeShadowReadinessConfig(detail) : loadShadowReadinessConfig());
    };
    const onStorage = (ev: StorageEvent) => {
      if (ev.key === STORAGE_KEY) {
        setConfig(loadShadowReadinessConfig());
      }
    };
    window.addEventListener(CONFIG_EVENT, onCustom);
    window.addEventListener('storage', onStorage);
    return () => {
      window.removeEventListener(CONFIG_EVENT, onCustom);
      window.removeEventListener('storage', onStorage);
    };
  }, []);

  return {
    config,
    updateConfig: (patch) => setConfig(saveShadowReadinessConfig(patch)),
    resetConfig: () => setConfig(resetShadowReadinessConfig()),
  };
}

export interface ShadowReadiness {
  totalSamples: number;
  accuracyPct: number;
  minSamples: number;
  remainingSamples: number;
  minAccuracyPct: number;
  effectiveTps: number;
  elapsedSoakSeconds: number;
  requiredSoakSeconds: number;
  hasEnoughSamples: boolean;
  hasSoakedEnough: boolean;
  hasHighAccuracy: boolean;
  isReady: boolean;
  badgeText: string;
  notReadyReason: string;
}

export function computeRequiredShadowSamples(
  requestsPerMinute: number,
  ttlSeconds: number = 0,
  config?: ShadowReadinessConfig,
): { requiredSamples: number; requiredSoakSeconds: number; tps: number } {
  const cfg = config ?? loadShadowReadinessConfig();
  const ttl = Math.max(0, ttlSeconds || 0);
  const requiredSoakSeconds = Math.round(
    Math.min(cfg.maxSoakSeconds, Math.max(cfg.minSoakSeconds, ttl * cfg.soakTtlMultiplier)),
  );
  const tps = requestsPerMinute > 0 ? requestsPerMinute / 60 : 0;
  const sampleWindowSeconds = Math.max(cfg.tpsMultiplierSeconds, requiredSoakSeconds);
  const tpsScaledSamples =
    cfg.tpsMultiplierSeconds > 0 ? Math.ceil(tps * sampleWindowSeconds) : 0;
  const requiredSamples = Math.min(
    cfg.maxSamples,
    Math.max(cfg.minSamples, tpsScaledSamples),
  );
  return { requiredSamples, requiredSoakSeconds, tps };
}

export function evaluateShadowReadiness(
  rule: CacheRule,
  stats: RuleRuntimeStats,
  options?: {
    requestsPerMinute?: number;
    nowMs?: number;
    config?: ShadowReadinessConfig;
    t?: Translator;
  },
): ShadowReadiness {
  const cfg = options?.config ?? loadShadowReadinessConfig();
  const t = options?.t ?? defaultT;
  const nowMs = options?.nowMs ?? Date.now();
  const totalSamples = stats.shadow_match + stats.shadow_mismatch;
  const accuracyPct = totalSamples > 0 ? stats.shadow_accuracy * 100 : 0;

  const ttl = Math.max(0, rule.ttl_seconds || 0);
  const requiredSoakSeconds = Math.round(
    Math.min(cfg.maxSoakSeconds, Math.max(cfg.minSoakSeconds, ttl * cfg.soakTtlMultiplier)),
  );

  const startedAtMs = Date.parse(rule.updated_at || rule.created_at);
  const elapsedSoakSeconds = Number.isFinite(startedAtMs)
    ? Math.max(0, Math.floor((nowMs - startedAtMs) / 1000))
    : 0;

  const profileTps =
    options?.requestsPerMinute && options.requestsPerMinute > 0
      ? options.requestsPerMinute / 60
      : 0;
  const observedTps = elapsedSoakSeconds > 0 ? totalSamples / elapsedSoakSeconds : 0;
  const effectiveTps = Math.max(profileTps, observedTps);

  const sampleWindowSeconds = Math.max(cfg.tpsMultiplierSeconds, requiredSoakSeconds);
  const tpsScaledSamples =
    cfg.tpsMultiplierSeconds > 0 ? Math.ceil(effectiveTps * sampleWindowSeconds) : 0;
  const minSamples = Math.min(
    cfg.maxSamples,
    Math.max(cfg.minSamples, tpsScaledSamples),
  );

  const minAccuracyRatio = cfg.minAccuracyPct / 100;
  const hasEnoughSamples = totalSamples >= minSamples;
  const hasSoakedEnough = elapsedSoakSeconds >= requiredSoakSeconds;
  const hasHighAccuracy = totalSamples > 0 && stats.shadow_accuracy >= minAccuracyRatio;
  const isReady = hasEnoughSamples && hasSoakedEnough && hasHighAccuracy;

  let badgeText = t('readiness.ready');
  if (!isReady) {
    if (!hasEnoughSamples) {
      badgeText = t('readiness.samplesBadge', { current: totalSamples, min: minSamples });
    } else if (!hasSoakedEnough) {
      badgeText = t('readiness.soakBadge', {
        elapsed: formatDuration(elapsedSoakSeconds),
        required: formatDuration(requiredSoakSeconds),
      });
    } else {
      badgeText = `${accuracyPct.toFixed(1)}% < ${cfg.minAccuracyPct}%`;
    }
  }

  const reasons: string[] = [];
  if (!hasEnoughSamples) {
    const tpsNote =
      minSamples > cfg.minSamples ? t('readiness.tpsNote', { tps: effectiveTps.toFixed(1) }) : '';
    reasons.push(
      t('readiness.reasonSamples', {
        min: minSamples,
        tpsNote,
        current: totalSamples,
      }),
    );
  }
  if (!hasSoakedEnough) {
    reasons.push(
      t('readiness.reasonSoak', {
        required: formatDuration(requiredSoakSeconds),
        elapsed: formatDuration(elapsedSoakSeconds),
      }),
    );
  }
  if (totalSamples > 0 && !hasHighAccuracy) {
    reasons.push(
      t('readiness.reasonAccuracy', {
        accuracy: accuracyPct.toFixed(1),
        min: cfg.minAccuracyPct,
      }),
    );
  }

  const remainingSamples = Math.max(0, minSamples - totalSamples);

  return {
    totalSamples,
    accuracyPct,
    minSamples,
    remainingSamples,
    minAccuracyPct: cfg.minAccuracyPct,
    effectiveTps,
    elapsedSoakSeconds,
    requiredSoakSeconds,
    hasEnoughSamples,
    hasSoakedEnough,
    hasHighAccuracy,
    isReady,
    badgeText,
    notReadyReason: reasons.length > 0 ? t('readiness.notReadyPrefix', { reasons: reasons.join('; ') }) : '',
  };
}
