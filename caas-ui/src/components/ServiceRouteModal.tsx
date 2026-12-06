import { useEffect, useState } from 'react';
import { Globe, Loader2, Network, X } from 'lucide-react';
import { api } from '../api/client';
import type { ServiceRoute } from '../api/types';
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
  const { notify } = useToast();
  const [serviceId, setServiceId] = useState('');
  const [upstream, setUpstream] = useState('');
  const [pathPrefix, setPathPrefix] = useState('');
  const [host, setHost] = useState('');
  const [stripPrefix, setStripPrefix] = useState(false);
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
    setError(null);
  }, [open, initial]);

  if (!open) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const sid = serviceId.trim();
    const up = upstream.trim();
    if (!sid) {
      setError('Service ID is required (e.g. catalog-api).');
      return;
    }
    if (!up || (!up.startsWith('http://') && !up.startsWith('https://'))) {
      setError('Upstream URL must start with http:// or https://.');
      return;
    }

    setSubmitting(true);
    setError(null);
    try {
      await api.createService({
        service_id: sid,
        upstream: up,
        host: host.trim() || undefined,
        path_prefix: pathPrefix.trim() || undefined,
        strip_prefix: stripPrefix,
      });
      notify(
        'success',
        isEditing ? 'Upstream route updated' : 'Upstream route created',
        `${sid} → ${up} pushed live to connected proxies.`,
      );
      await onSaved();
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save upstream route');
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
                  ? `Override Upstream for ${initial?.service_id}`
                  : isEditing
                    ? `Edit Upstream Route`
                    : 'Add Upstream Route'}
              </h2>
              <p className="text-[11px] text-slate-500 dark:text-slate-400">
                Pushed immediately to all connected proxies via SSE ruleset sync.
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-slate-800 dark:hover:text-slate-200"
            aria-label="Close modal"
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
              Service ID
            </label>
            <input
              type="text"
              value={serviceId}
              disabled={isEditing}
              onChange={(e) => setServiceId(e.target.value)}
              placeholder="e.g. catalog-api"
              className="input font-mono text-xs disabled:cursor-not-allowed disabled:opacity-60"
            />
            {isOverride && (
              <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
                Saving creates a Control Plane route that overrides this proxy&apos;s static YAML config for{' '}
                <code className="font-mono">{initial?.service_id}</code>.
              </p>
            )}
          </div>

          <div>
            <label className="mb-1 block text-xs font-medium text-slate-700 dark:text-slate-300">
              Upstream URL
            </label>
            <div className="relative">
              <Globe className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
              <input
                type="text"
                value={upstream}
                onChange={(e) => setUpstream(e.target.value)}
                placeholder="http://demo-upstream:3000"
                className="input pl-9 font-mono text-xs"
              />
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-700 dark:text-slate-300">
                Path Prefix <span className="font-normal text-slate-400">(optional)</span>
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
                Host Match <span className="font-normal text-slate-400">(optional)</span>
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

          <label className="flex cursor-pointer items-center justify-between rounded-xl border border-slate-200 bg-surface-850/60 px-3.5 py-2.5 dark:border-slate-800 dark:bg-surface-950/50">
            <div>
              <div className="text-xs font-medium text-slate-800 dark:text-slate-200">Strip Path Prefix</div>
              <div className="text-[11px] text-slate-500 dark:text-slate-400">
                Remove the matched path prefix before forwarding to the upstream server.
              </div>
            </div>
            <input
              type="checkbox"
              checked={stripPrefix}
              onChange={(e) => setStripPrefix(e.target.checked)}
              className="h-4 w-4 rounded border-slate-300 text-sky-600 focus:ring-sky-500"
            />
          </label>

          <div className="flex items-center justify-end gap-2 border-t border-slate-200 pt-4 dark:border-slate-800">
            <button type="button" onClick={onClose} disabled={submitting} className="btn-secondary text-xs">
              Cancel
            </button>
            <button type="submit" disabled={submitting} className="btn-primary text-xs">
              {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {isEditing ? 'Save & Push to Proxies' : 'Add & Push to Proxies'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
