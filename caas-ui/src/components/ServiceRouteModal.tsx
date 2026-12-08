import { useEffect, useState } from 'react';
import { ChevronDown, ChevronRight, Globe, Loader2, Network, X } from 'lucide-react';
import { api } from '../api/client';
import type { ServiceRoute } from '../api/types';
import { useI18n } from '../context/I18nContext';
import { useToast } from '../context/ToastContext';

interface ServiceRouteModalProps {
  open: boolean;
  initial?: ServiceRoute | null;
  isOverride?: boolean;
  onClose: () => void;
  onSaved: () => Promise<void>;
}

export function ServiceRouteModal({
  open,
  initial,
  isOverride = false,
  onClose,
  onSaved,
}: ServiceRouteModalProps) {
  const { t } = useI18n();
  const { notify } = useToast();
  const [serviceId, setServiceId] = useState('');
  const [upstream, setUpstream] = useState('');
  const [pathPrefix, setPathPrefix] = useState('');
  const [host, setHost] = useState('');
  const [stripPrefix, setStripPrefix] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const isEditing = Boolean(initial?.service_id);

  useEffect(() => {
    if (!open) return;
    setServiceId(initial?.service_id ?? '');
    setUpstream(initial?.upstream ?? '');
    setPathPrefix(initial?.path_prefix ?? '');
    setHost(initial?.host ?? '');
    setStripPrefix(Boolean(initial?.strip_prefix));
    setShowAdvanced(Boolean(initial?.path_prefix || initial?.host || initial?.strip_prefix));
    setError(null);
  }, [open, initial]);

  if (!open) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const sid = serviceId.trim();
    const rawUp = upstream.trim();
    if (!sid) {
      setError(t('serviceModal.errServiceIdRequired'));
      return;
    }
    if (!rawUp) {
      setError(t('serviceModal.errUpstreamRequired'));
      return;
    }
    const normalizedUp = rawUp.includes('://') ? rawUp : rawUp.includes(':') ? `http://${rawUp}` : '';
    try {
      const parsed = new URL(normalizedUp);
      if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || !parsed.host) {
        setError(t('serviceModal.errUpstreamInvalid'));
        return;
      }
    } catch {
      setError(t('serviceModal.errUpstreamInvalid'));
      return;
    }

    setSubmitting(true);
    setError(null);
    try {
      await api.createService({
        service_id: sid,
        upstream: normalizedUp,
        host: host.trim() || undefined,
        path_prefix: pathPrefix.trim() || undefined,
        strip_prefix: stripPrefix,
      });
      notify(
        'success',
        isEditing ? t('serviceModal.toastUpdated') : t('serviceModal.toastCreated'),
        t('serviceModal.toastDesc', { serviceId: sid, upstream: normalizedUp }),
      );
      await onSaved();
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('serviceModal.errSaveFailed'));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/60 p-4 backdrop-blur-sm"
      role="dialog"
      aria-modal="true"
      aria-labelledby="service-route-modal-title"
    >
      <div className="card w-full max-w-lg overflow-hidden shadow-2xl">
        {/* Header */}
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-4 dark:border-slate-800">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-sky-100 text-sky-700 dark:bg-sky-500/20 dark:text-sky-300">
              <Network className="h-4 w-4" />
            </div>
            <div>
              <h2
                id="service-route-modal-title"
                className="text-sm font-semibold text-slate-900 dark:text-slate-100"
              >
                {isOverride
                  ? t('serviceModal.titleOverride', { serviceId: initial?.service_id ?? '' })
                  : isEditing
                    ? t('serviceModal.titleEdit')
                    : t('serviceModal.titleCreate')}
              </h2>
              <p className="text-[11px] text-slate-500 dark:text-slate-400">
                {t('serviceModal.subtitle')}
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-slate-800 dark:hover:text-slate-200"
            aria-label={t('common.closeModal')}
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Form */}
        <form onSubmit={(e) => void handleSubmit(e)} className="space-y-4 p-5">
          {error && (
            <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/40 dark:bg-rose-500/15 dark:text-rose-200">
              {error}
            </div>
          )}

          <div>
            <label className="mb-1 block text-xs font-medium text-slate-700 dark:text-slate-300">
              {t('serviceModal.serviceIdLabel')}
            </label>
            <input
              type="text"
              value={serviceId}
              disabled={isEditing}
              onChange={(e) => setServiceId(e.target.value)}
              placeholder={t('serviceModal.serviceIdPlaceholder')}
              className="input font-mono text-xs disabled:cursor-not-allowed disabled:opacity-60"
            />
            {isOverride && (
              <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
                {t('serviceModal.overrideHint', { serviceId: initial?.service_id ?? '' })}
              </p>
            )}
          </div>

          <div>
            <label className="mb-1 block text-xs font-medium text-slate-700 dark:text-slate-300">
              {t('serviceModal.upstreamLabel')}
            </label>
            <div className="relative">
              <Globe className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
              <input
                type="text"
                value={upstream}
                onChange={(e) => setUpstream(e.target.value)}
                placeholder={t('serviceModal.upstreamPlaceholder')}
                className="input pl-9 font-mono text-xs"
              />
            </div>
            <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
              {t('serviceModal.upstreamHint')}
            </p>
          </div>

          <div className="rounded-xl border border-slate-200 dark:border-slate-800">
            <button
              type="button"
              onClick={() => setShowAdvanced((v) => !v)}
              className="flex w-full items-center justify-between px-3.5 py-2.5 text-left text-xs font-medium text-slate-700 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800/40"
            >
              <span>
                {t('serviceModal.advancedTitle')}{' '}
                <span className="font-normal text-slate-400">{t('serviceModal.advancedHint')}</span>
              </span>
              {showAdvanced ? (
                <ChevronDown className="h-3.5 w-3.5 text-slate-400" />
              ) : (
                <ChevronRight className="h-3.5 w-3.5 text-slate-400" />
              )}
            </button>

            {showAdvanced && (
              <div className="space-y-3 border-t border-slate-200 p-3.5 dark:border-slate-800">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div>
                    <label className="mb-1 block text-xs font-medium text-slate-700 dark:text-slate-300">
                      {t('serviceModal.pathPrefix')}{' '}
                      <span className="font-normal text-slate-400">({t('common.optional')})</span>
                    </label>
                    <input
                      type="text"
                      value={pathPrefix}
                      onChange={(e) => setPathPrefix(e.target.value)}
                      placeholder="/catalog"
                      className="input font-mono text-xs"
                    />
                  </div>

                  <div>
                    <label className="mb-1 block text-xs font-medium text-slate-700 dark:text-slate-300">
                      {t('serviceModal.hostMatch')}{' '}
                      <span className="font-normal text-slate-400">({t('common.optional')})</span>
                    </label>
                    <input
                      type="text"
                      value={host}
                      onChange={(e) => setHost(e.target.value)}
                      placeholder="api.example.com"
                      className="input font-mono text-xs"
                    />
                  </div>
                </div>

                <label className="flex cursor-pointer items-center justify-between rounded-lg border border-slate-200 bg-surface-850/60 px-3 py-2 dark:border-slate-800 dark:bg-surface-950/50">
                  <div>
                    <div className="text-xs font-medium text-slate-800 dark:text-slate-200">
                      {t('serviceModal.stripPrefixTitle')}
                    </div>
                    <div className="text-[11px] text-slate-500 dark:text-slate-400">
                      {t('serviceModal.stripPrefixDesc')}
                    </div>
                  </div>
                  <input
                    type="checkbox"
                    checked={stripPrefix}
                    onChange={(e) => setStripPrefix(e.target.checked)}
                    className="h-4 w-4 rounded border-slate-300 text-sky-600 focus:ring-sky-500"
                  />
                </label>
              </div>
            )}
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-slate-200 pt-4 dark:border-slate-800">
            <button type="button" onClick={onClose} disabled={submitting} className="btn-secondary text-xs">
              {t('common.cancel')}
            </button>
            <button type="submit" disabled={submitting} className="btn-primary text-xs">
              {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {isEditing ? t('serviceModal.submitEdit') : t('serviceModal.submitCreate')}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
