import React, { useEffect, useState } from 'react';
import { Loader2, Save, X } from 'lucide-react';
import { api } from '../api/client';
import type { CacheRule, CreateRuleRequest, RulePhase, RuleWithStats, UpdateRuleRequest } from '../api/types';
import { useI18n } from '../context/I18nContext';
import { useToast } from '../context/ToastContext';

interface RuleEditorModalProps {
  open: boolean;
  mode: 'create' | 'edit';
  initialRule?: CacheRule | null;
  availableServices?: string[];
  onClose: () => void;
  onSaved: (saved: RuleWithStats) => void;
}

const EMPTY_SERVICES: string[] = [];

export function RuleEditorModal({
  open,
  mode,
  initialRule,
  availableServices = EMPTY_SERVICES,
  onClose,
  onSaved,
}: RuleEditorModalProps) {
  const { t } = useI18n();
  const { notify } = useToast();
  const [submitting, setSubmitting] = useState(false);

  const [serviceId, setServiceId] = useState('catalog-api');
  const [method, setMethod] = useState('GET');
  const [pathPattern, setPathPattern] = useState('/catalog/config');
  const [routeTemplate, setRouteTemplate] = useState('');
  const [phase, setPhase] = useState<RulePhase>('shadow');
  const [ttlSeconds, setTtlSeconds] = useState('30');
  const [enableSWR, setEnableSWR] = useState(true);
  const [refreshIntervalSeconds, setRefreshIntervalSeconds] = useState('24');
  const [staleIfErrorSeconds, setStaleIfErrorSeconds] = useState('60');
  const [canarySamplePct, setCanarySamplePct] = useState('5');
  const [maxDriftPct, setMaxDriftPct] = useState('5');
  const [cacheKeyHeadersRaw, setCacheKeyHeadersRaw] = useState('');
  const [includeRequestBody, setIncludeRequestBody] = useState(true);
  const [cacheKeyBodyFieldsRaw, setCacheKeyBodyFieldsRaw] = useState('');
  const [ignoredResponseHeadersRaw, setIgnoredResponseHeadersRaw] = useState('');

  const initialRuleId = initialRule?.rule_id ?? null;

  useEffect(() => {
    if (!open) return;
    if (mode === 'edit' && initialRule) {
      setServiceId(initialRule.service_id);
      setMethod(initialRule.method);
      setPathPattern(initialRule.path_pattern);
      setRouteTemplate(initialRule.route_template);
      setPhase(initialRule.phase);
      setTtlSeconds(String(initialRule.ttl_seconds));
      setEnableSWR(initialRule.enable_background_refresh);
      setRefreshIntervalSeconds(
        String(initialRule.refresh_interval_seconds || Math.max(1, Math.floor(initialRule.ttl_seconds * 0.8))),
      );
      setStaleIfErrorSeconds(String(initialRule.stale_if_error_seconds ?? 60));
      setCanarySamplePct(String(Number(((initialRule.canary_sample_rate ?? 0.05) * 100).toFixed(1))));
      setMaxDriftPct(String(Number(((initialRule.max_drift_rate ?? 0.05) * 100).toFixed(1))));
      setCacheKeyHeadersRaw((initialRule.cache_key_headers ?? []).join(', '));
      setIncludeRequestBody(initialRule.include_request_body !== false);
      setCacheKeyBodyFieldsRaw((initialRule.cache_key_body_fields ?? []).join(', '));
      setIgnoredResponseHeadersRaw((initialRule.ignored_response_headers ?? []).join(', '));
    } else {
      setServiceId(availableServices[0] ?? 'catalog-api');
      setMethod('GET');
      setPathPattern('');
      setRouteTemplate('');
      setPhase('shadow');
      setTtlSeconds('30');
      setEnableSWR(true);
      setRefreshIntervalSeconds('24');
      setStaleIfErrorSeconds('60');
      setCanarySamplePct('5');
      setMaxDriftPct('5');
      setCacheKeyHeadersRaw('');
      setIncludeRequestBody(true);
      setCacheKeyBodyFieldsRaw('');
      setIgnoredResponseHeadersRaw('');
    }
    // Intentionally initialize form state only when the modal opens or switches target rule/mode,
    // not when background polling refreshes props like availableServices or initialRule references.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, mode, initialRuleId]);

  if (!open) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const parsedTtl = Math.max(1, Math.round(Number(ttlSeconds) || 0));
    const parsedRefresh = enableSWR
      ? Math.max(1, Math.min(parsedTtl, Math.round(Number(refreshIntervalSeconds) || Math.floor(parsedTtl * 0.8))))
      : 0;
    const parsedStale = Math.max(0, Math.round(Number(staleIfErrorSeconds) || 0));
    const canaryRate = Math.max(0, Math.min(1, (Number(canarySamplePct) || 0) / 100));
    const maxDriftRate = Math.max(0.001, Math.min(1, (Number(maxDriftPct) || 5) / 100));
    const cacheKeyHeaders = cacheKeyHeadersRaw
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    const cacheKeyBodyFields = cacheKeyBodyFieldsRaw
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    const ignoredResponseHeaders = ignoredResponseHeadersRaw
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);

    setSubmitting(true);
    try {
      let saved: RuleWithStats;
      if (mode === 'create') {
        if (!serviceId.trim() || !pathPattern.trim()) {
          notify('error', t('ruleModal.errMissingTitle'), t('ruleModal.errMissingDesc'));
          setSubmitting(false);
          return;
        }
        const payload: CreateRuleRequest = {
          service_id: serviceId.trim(),
          method: method.trim().toUpperCase() || 'GET',
          path_pattern: pathPattern.trim(),
          route_template: routeTemplate.trim() || undefined,
          cache_key_headers: cacheKeyHeaders.length > 0 ? cacheKeyHeaders : undefined,
          include_request_body: includeRequestBody,
          cache_key_body_fields: includeRequestBody && cacheKeyBodyFields.length > 0 ? cacheKeyBodyFields : undefined,
          ignored_response_headers: ignoredResponseHeaders.length > 0 ? ignoredResponseHeaders : undefined,
          ttl_seconds: parsedTtl,
          enable_background_refresh: enableSWR,
          refresh_interval_seconds: parsedRefresh,
          stale_if_error_seconds: parsedStale,
          canary_sample_rate: canaryRate,
          max_drift_rate: maxDriftRate,
          phase,
        };
        saved = await api.createRule(payload);
        notify('success', t('ruleModal.toastCreated'), `${saved.rule.method} ${saved.rule.route_template || saved.rule.path_pattern} (${saved.rule.phase})`);
      } else {
        if (!initialRule) return;
        const payload: UpdateRuleRequest = {
          ttl_seconds: parsedTtl,
          enable_background_refresh: enableSWR,
          refresh_interval_seconds: parsedRefresh,
          stale_if_error_seconds: parsedStale,
          canary_sample_rate: canaryRate,
          max_drift_rate: maxDriftRate,
          cache_key_headers: cacheKeyHeaders,
          include_request_body: includeRequestBody,
          cache_key_body_fields: includeRequestBody ? cacheKeyBodyFields : [],
          ignored_response_headers: ignoredResponseHeaders,
        };
        saved = await api.updateRule(initialRule.rule_id, payload);
        notify(
          'success',
          t('ruleModal.toastUpdated'),
          t('ruleModal.toastUpdatedDesc', { version: saved.rule.version, ttl: saved.rule.ttl_seconds }),
        );
      }
      onSaved(saved);
      onClose();
    } catch (err) {
      notify(
        'error',
        mode === 'create' ? t('ruleModal.errCreate') : t('ruleModal.errUpdate'),
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/50 p-4 backdrop-blur-sm dark:bg-black/70">
      <div className="w-full max-w-lg rounded-2xl border border-slate-200 bg-surface-900 shadow-2xl dark:border-slate-700/90">
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-4 dark:border-slate-800">
          <div>
            <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">
              {mode === 'create' ? t('ruleModal.titleCreate') : t('ruleModal.titleEdit')}
            </h2>
            {mode === 'edit' && initialRule && (
              <p className="mt-0.5 font-mono text-xs text-slate-500 dark:text-slate-400">
                {initialRule.method} {initialRule.route_template || initialRule.path_pattern} · {initialRule.service_id}
              </p>
            )}
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-900 dark:hover:bg-slate-800 dark:hover:text-slate-100"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="space-y-4 px-5 py-4">
          {mode === 'create' && (
            <>
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                    {t('ruleModal.serviceIdLabel')}
                  </label>
                  <input
                    list="caas-services-datalist"
                    value={serviceId}
                    onChange={(e) => setServiceId(e.target.value)}
                    placeholder="catalog-api"
                    required
                    className="input-field w-full font-mono"
                  />
                  <datalist id="caas-services-datalist">
                    {availableServices.map((s) => (
                      <option key={s} value={s} />
                    ))}
                  </datalist>
                </div>
                <div>
                  <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                    {t('ruleModal.httpMethodLabel')}
                  </label>
                  <select value={method} onChange={(e) => setMethod(e.target.value)} className="input-field w-full font-mono">
                    <option value="GET">GET</option>
                    <option value="POST">POST</option>
                    <option value="HEAD">HEAD</option>
                    <option value="PUT">PUT</option>
                    <option value="PATCH">PATCH</option>
                    <option value="DELETE">DELETE</option>
                    <option value="QUERY">QUERY</option>
                  </select>
                </div>
              </div>

              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                    {t('ruleModal.pathPatternLabel')}{' '}
                    <span className="text-slate-400 dark:text-slate-500">{t('ruleModal.pathPatternHint')}</span>
                  </label>
                  <input
                    value={pathPattern}
                    onChange={(e) => setPathPattern(e.target.value)}
                    placeholder="/catalog/products/*"
                    required
                    className="input-field w-full font-mono"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                    {t('ruleModal.routeTemplateLabel')}{' '}
                    <span className="text-slate-400 dark:text-slate-500">({t('common.optional')})</span>
                  </label>
                  <input
                    value={routeTemplate}
                    onChange={(e) => setRouteTemplate(e.target.value)}
                    placeholder="/catalog/products/{id}"
                    className="input-field w-full font-mono"
                  />
                </div>
              </div>

              <div>
                <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                  {t('ruleModal.initialPhase')}
                </label>
                <div className="grid grid-cols-3 gap-2">
                  {(['shadow', 'live', 'paused'] as RulePhase[]).map((p) => (
                    <button
                      key={p}
                      type="button"
                      onClick={() => setPhase(p)}
                      className={`rounded-lg border px-3 py-1.5 text-xs font-medium uppercase tracking-wide transition ${
                        phase === p
                          ? p === 'live'
                            ? 'border-emerald-400 bg-emerald-50 text-emerald-700 dark:border-emerald-500/60 dark:bg-emerald-500/15 dark:text-emerald-300'
                            : p === 'shadow'
                              ? 'border-indigo-400 bg-indigo-50 text-indigo-700 dark:border-indigo-500/60 dark:bg-indigo-500/15 dark:text-indigo-300'
                              : 'border-slate-400 bg-slate-200 text-slate-900 dark:border-slate-500 dark:bg-slate-700/60 dark:text-slate-100'
                          : 'border-slate-200 bg-surface-850 text-slate-600 hover:border-slate-300 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-400 dark:hover:border-slate-700'
                      }`}
                    >
                      {t(`ruleModal.phase.${p}` as const)}
                    </button>
                  ))}
                </div>
              </div>
            </>
          )}

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                {t('ruleModal.ttlLabel')}
              </label>
              <input
                type="number"
                min={1}
                max={86400}
                value={ttlSeconds}
                onChange={(e) => {
                  const raw = e.target.value;
                  setTtlSeconds(raw);
                  const next = Number(raw);
                  if (enableSWR && raw !== '' && Number.isFinite(next) && next > 0) {
                    setRefreshIntervalSeconds(String(Math.max(1, Math.floor(next * 0.8))));
                  }
                }}
                className="input-field w-full font-mono"
              />
            </div>
            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                {t('ruleModal.staleIfErrorLabel')}
              </label>
              <input
                type="number"
                min={0}
                max={86400}
                value={staleIfErrorSeconds}
                onChange={(e) => setStaleIfErrorSeconds(e.target.value)}
                className="input-field w-full font-mono"
              />
            </div>
          </div>

          <div className="rounded-xl border border-slate-200 bg-surface-850/80 p-3 dark:border-slate-800 dark:bg-surface-950/70">
            <div className="flex items-center justify-between">
              <div>
                <p className="text-xs font-medium text-slate-900 dark:text-slate-200">{t('ruleModal.swrTitle')}</p>
                <p className="text-[11px] text-slate-500 dark:text-slate-400">{t('ruleModal.swrDesc')}</p>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={enableSWR}
                onClick={() => setEnableSWR((v) => !v)}
                className={`relative inline-flex h-5 w-9 items-center rounded-full transition-colors ${
                  enableSWR ? 'bg-sky-600 dark:bg-sky-500' : 'bg-slate-300 dark:bg-slate-700'
                }`}
              >
                <span
                  className={`inline-block h-3.5 w-3.5 transform rounded-full bg-white transition-transform ${
                    enableSWR ? 'translate-x-4' : 'translate-x-1'
                  }`}
                />
              </button>
            </div>
            {enableSWR && (
              <div className="mt-3 flex items-center gap-3">
                <label className="text-[11px] text-slate-600 dark:text-slate-400">
                  {t('ruleModal.refreshInterval')}
                </label>
                <input
                  type="number"
                  min={1}
                  max={Number(ttlSeconds) > 0 ? Number(ttlSeconds) : 86400}
                  value={refreshIntervalSeconds}
                  onChange={(e) => setRefreshIntervalSeconds(e.target.value)}
                  className="input-field w-24 font-mono"
                />
                <span className="text-[11px] text-slate-500">{t('ruleModal.refreshHint')}</span>
              </div>
            )}
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                {t('ruleModal.canaryRateLabel')}
              </label>
              <input
                type="number"
                step="0.5"
                min={0}
                max={100}
                value={canarySamplePct}
                onChange={(e) => setCanarySamplePct(e.target.value)}
                className="input-field w-full font-mono"
              />
            </div>
            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
                {t('ruleModal.maxDriftLabel')}
              </label>
              <input
                type="number"
                step="0.5"
                min={0.5}
                max={100}
                value={maxDriftPct}
                onChange={(e) => setMaxDriftPct(e.target.value)}
                className="input-field w-full font-mono"
              />
            </div>
          </div>

          <div>
            <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
              {t('ruleModal.varyHeadersLabel')}{' '}
              <span className="text-slate-400 dark:text-slate-500">{t('ruleModal.varyHeadersHint')}</span>
            </label>
            <input
              value={cacheKeyHeadersRaw}
              onChange={(e) => setCacheKeyHeadersRaw(e.target.value)}
              placeholder="Accept-Language, X-Currency"
              className="input-field w-full font-mono"
            />
            <p className="mt-1 text-[10px] text-slate-500">
              {t('ruleModal.varyHeadersNote')}
            </p>
          </div>

          <div className="rounded-xl border border-slate-200 bg-surface-850/80 p-3 dark:border-slate-800 dark:bg-surface-950/70">
            <div className="flex items-center justify-between">
              <div>
                <p className="text-xs font-medium text-slate-900 dark:text-slate-200">
                  {t('ruleModal.includeBodyTitle')}
                </p>
                <p className="text-[11px] text-slate-500 dark:text-slate-400">
                  {t('ruleModal.includeBodyDesc')}
                </p>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={includeRequestBody}
                onClick={() => setIncludeRequestBody((v) => !v)}
                className={`relative inline-flex h-5 w-9 items-center rounded-full transition-colors ${
                  includeRequestBody ? 'bg-sky-600 dark:bg-sky-500' : 'bg-slate-300 dark:bg-slate-700'
                }`}
              >
                <span
                  className={`inline-block h-3.5 w-3.5 transform rounded-full bg-white transition-transform ${
                    includeRequestBody ? 'translate-x-4' : 'translate-x-1'
                  }`}
                />
              </button>
            </div>
            {includeRequestBody && (
              <div className="mt-3">
                <label className="mb-1 block text-[11px] text-slate-600 dark:text-slate-400">
                  {t('ruleModal.bodyFieldsLabel')}{' '}
                  <span className="text-slate-400 dark:text-slate-500">{t('ruleModal.bodyFieldsHint')}</span>
                </label>
                <input
                  value={cacheKeyBodyFieldsRaw}
                  onChange={(e) => setCacheKeyBodyFieldsRaw(e.target.value)}
                  placeholder="$.category, $.query, $.filters.page"
                  className="input-field w-full font-mono"
                />
              </div>
            )}
          </div>

          <div>
            <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
              {t('ruleModal.ignoredRespHeadersLabel')}{' '}
              <span className="text-slate-400 dark:text-slate-500">{t('ruleModal.ignoredRespHeadersHint')}</span>
            </label>
            <input
              value={ignoredResponseHeadersRaw}
              onChange={(e) => setIgnoredResponseHeadersRaw(e.target.value)}
              placeholder="Date, X-Request-Id, X-Trace-Id"
              className="input-field w-full font-mono"
            />
            <p className="mt-1 text-[10px] text-slate-500">
              {t('ruleModal.ignoredRespHeadersNote')}
            </p>
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-slate-200 pt-3 dark:border-slate-800">
            <button type="button" onClick={onClose} className="btn-secondary">
              {t('common.cancel')}
            </button>
            <button type="submit" disabled={submitting} className="btn-primary">
              {submitting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
              {mode === 'create' ? t('ruleModal.createBtn') : t('common.saveChanges')}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
