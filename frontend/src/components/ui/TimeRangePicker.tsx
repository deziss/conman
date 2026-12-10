import { useState } from 'react';
import { clsx } from 'clsx';
import { Popover, PopoverButton, PopoverPanel } from '@headlessui/react';
import {
  PRESET_RANGES,
  isoToLocalInput,
  localInputToIso,
  validateCustomRange,
  type PresetRange,
  type TimeRange,
} from '../../hooks/useTimeRange';
import { buttonVariants, controlBase, focusRing } from '../../lib/ui';

interface TimeRangePickerProps {
  value: TimeRange;
  onPresetChange: (preset: PresetRange) => void;
  onCustomApply: (fromIso: string, toIso: string) => void;
  className?: string;
}

const segment = (active: boolean) =>
  clsx(
    'px-2.5 py-1 text-xs font-medium rounded-md transition-colors duration-150',
    focusRing,
    active ? 'bg-ice-muted text-ice' : 'text-ink-muted hover:bg-elevated hover:text-ink',
  );

const customLabel = (value: TimeRange): string => {
  if (value.kind !== 'custom') return 'Custom';
  const fmt = (iso: string) => new Date(iso).toLocaleString(undefined, {
    month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit',
  });
  return `${fmt(value.from)} – ${fmt(value.to)}`;
};

/**
 * Preset window selector plus a Custom popover with two datetime-local inputs.
 * Active state and focus use ice (filters and focus); copper is reserved for
 * the Apply action.
 */
export const TimeRangePicker = ({ value, onPresetChange, onCustomApply, className }: TimeRangePickerProps) => {
  const activePreset = value.kind === 'preset' ? value.preset : null;

  return (
    <div className={clsx('flex flex-wrap items-center gap-2', className)}>
      <div role="group" aria-label="Time range" className="inline-flex items-center gap-0.5 rounded-ui border border-border-strong bg-surface p-0.5">
        {PRESET_RANGES.map(preset => (
          <button
            key={preset}
            type="button"
            aria-pressed={activePreset === preset}
            onClick={() => onPresetChange(preset)}
            className={segment(activePreset === preset)}
          >
            {preset}
          </button>
        ))}
      </div>

      <Popover className="relative">
        <PopoverButton
          aria-pressed={value.kind === 'custom'}
          className={clsx(
            'inline-flex items-center gap-1 rounded-ui border px-2.5 py-1 text-xs font-medium transition-colors',
            focusRing,
            value.kind === 'custom'
              ? 'border-ice/45 bg-ice-muted text-ice'
              : 'border-border-strong bg-surface text-ink-muted hover:text-ink hover:border-ice/60',
          )}
        >
          {customLabel(value)}
        </PopoverButton>
        <PopoverPanel
          anchor="bottom start"
          className="z-50 mt-2 w-72 rounded-ui border border-border bg-elevated p-4 shadow-xl"
        >
          {({ close }) => (
            <CustomRangeForm
              initialFrom={value.kind === 'custom' ? value.from : null}
              initialTo={value.kind === 'custom' ? value.to : null}
              onApply={(fromIso, toIso) => {
                onCustomApply(fromIso, toIso);
                close();
              }}
              onCancel={() => close()}
            />
          )}
        </PopoverPanel>
      </Popover>
    </div>
  );
};

interface CustomRangeFormProps {
  initialFrom: string | null;
  initialTo: string | null;
  onApply: (fromIso: string, toIso: string) => void;
  onCancel: () => void;
}

const CustomRangeForm = ({ initialFrom, initialTo, onApply, onCancel }: CustomRangeFormProps) => {
  // Defaults to the last 24 hours when no custom window is active yet.
  const [fromLocal, setFromLocal] = useState(() =>
    initialFrom ? isoToLocalInput(initialFrom) : isoToLocalInput(new Date(Date.now() - 24 * 3600 * 1000).toISOString()));
  const [toLocal, setToLocal] = useState(() =>
    initialTo ? isoToLocalInput(initialTo) : isoToLocalInput(new Date().toISOString()));
  const [error, setError] = useState<string | null>(null);

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    const fromIso = localInputToIso(fromLocal);
    const toIso = localInputToIso(toLocal);
    const problem = !fromIso || !toIso
      ? 'Enter a start and an end time.'
      : validateCustomRange(fromIso, toIso);
    if (problem) {
      setError(problem);
      return;
    }
    setError(null);
    onApply(fromIso, toIso);
  };

  return (
    <form onSubmit={submit} className="space-y-3" aria-label="Custom time range">
      <div className="space-y-1">
        <label htmlFor="time-range-from" className="text-xs font-medium text-ink-muted">Start</label>
        <input
          id="time-range-from"
          type="datetime-local"
          value={fromLocal}
          onChange={e => setFromLocal(e.target.value)}
          className={controlBase}
        />
      </div>
      <div className="space-y-1">
        <label htmlFor="time-range-to" className="text-xs font-medium text-ink-muted">End</label>
        <input
          id="time-range-to"
          type="datetime-local"
          value={toLocal}
          onChange={e => setToLocal(e.target.value)}
          className={controlBase}
        />
      </div>
      {error && (
        <p role="alert" className="text-xs text-critical">{error}</p>
      )}
      <div className="flex justify-end gap-2">
        <button type="button" onClick={onCancel} className={buttonVariants({ variant: 'ghost', size: 'sm' })}>
          Cancel
        </button>
        <button type="submit" className={buttonVariants({ variant: 'primary', size: 'sm' })}>
          Apply
        </button>
      </div>
    </form>
  );
};
