import React, { useState } from 'react';
import { Loader2, RotateCcw, X } from 'lucide-react';
import { api } from '../api/client';
import type { CacheRule, RuleWithStats } from '../api/types';
import { useToast } from '../context/ToastContext';

interface RollbackModalProps {
  rule: CacheRule | null;
  onClose: () => void;
  onRolledBack: (updated: RuleWithStats) => void;
}

export function RollbackModal({ rule, onClose, onRolledBack }: RollbackModalProps) {
  const { notify } = useToast();
  const [targetPhase, setTargetPhase] = useState<'shadow' | 'paused'>('shadow');
  const [reason, setReason] = useState('');
  const [submitting, setSubmitting] = useState(false);

  if (!rule) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    try {
      const updated = await api.rollbackRule(rule.rule_id, {
        target_phase: targetPhase,
        reason: reason.trim() || undefined,
      });
      notify(
        'info',
        `Rule rolled back to ${targetPhase}`,
        `${rule.method} ${rule.route_template || rule.path_pattern} is no longer serving cached responses.`,
      );
      onRolledBack(updated);
      onClose();
    } catch (err) {
      notify('error', 'Rollback failed', err instanceof Error ? err.message : undefined);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4 backdrop-blur-sm">
      <div className="w-full max-w-md rounded-2xl border border-slate-700/90 bg-surface-900 shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 px-5 py-4">
          <div className="flex items-center gap-2">
            <RotateCcw className="h-4 w-4 text-amber-400" />
            <h2 className="text-sm font-semibold text-slate-100">Rollback Live Cache Rule</h2>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="space-y-4 px-5 py-4">
          <div className="rounded-lg border border-slate-800 bg-surface-950 px-3 py-2 font-mono text-xs text-slate-300">
            <span className="text-sky-400">{rule.method}</span> {rule.route_template || rule.path_pattern}{' '}
            <span className="text-slate-500">({rule.service_id})</span>
          </div>

          <div>
            <label className="mb-1.5 block text-[11px] font-medium text-slate-300">Target Phase</label>
            <div className="grid grid-cols-2 gap-2">
              <button
                type="button"
                onClick={() => setTargetPhase('shadow')}
                className={`rounded-lg border px-3 py-2 text-left transition ${
                  targetPhase === 'shadow'
                    ? 'border-indigo-500/60 bg-indigo-500/15 text-indigo-200'
                    : 'border-slate-800 bg-surface-950 text-slate-400 hover:border-slate-700'
                }`}
              >
                <p className="text-xs font-semibold">Shadow Mode</p>
                <p className="mt-0.5 text-[10px] opacity-80">Keep validating accuracy silently</p>
              </button>
              <button
                type="button"
                onClick={() => setTargetPhase('paused')}
                className={`rounded-lg border px-3 py-2 text-left transition ${
                  targetPhase === 'paused'
                    ? 'border-amber-500/60 bg-amber-500/15 text-amber-200'
                    : 'border-slate-800 bg-surface-950 text-slate-400 hover:border-slate-700'
                }`}
              >
                <p className="text-xs font-semibold">Paused</p>
                <p className="mt-0.5 text-[10px] opacity-80">Disable caching completely</p>
              </button>
            </div>
          </div>

          <div>
            <label className="mb-1 block text-[11px] font-medium text-slate-300">
              Reason <span className="text-slate-500">(optional audit note)</span>
            </label>
            <input
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder="e.g. investigating upstream response drift"
              className="input-field w-full"
            />
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-slate-800 pt-3">
            <button type="button" onClick={onClose} className="btn-secondary">
              Cancel
            </button>
            <button type="submit" disabled={submitting} className="btn-amber">
              {submitting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCcw className="h-3.5 w-3.5" />}
              Confirm Rollback
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
