import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import '@testing-library/jest-dom/vitest';

// Headless UI's popover observes its panel; the shared setup mock is a plain
// function, which cannot be constructed.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver = ResizeObserverStub as unknown as typeof ResizeObserver;
import { TimeRangePicker } from './TimeRangePicker';

describe('TimeRangePicker', () => {
  // The custom windows below are dated 2026-12-01 and the picker rejects an
  // end time in the future, so pin "now" (Date only; timers stay real).
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date('2026-12-10T12:00:00Z'));
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('marks the active preset and reports a preset change', () => {
    const onPreset = vi.fn();
    render(
      <TimeRangePicker
        value={{ kind: 'preset', preset: '24h' }}
        onPresetChange={onPreset}
        onCustomApply={vi.fn()}
      />,
    );
    expect(screen.getByRole('button', { name: '24h' })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByRole('button', { name: '1h' })).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(screen.getByRole('button', { name: '7d' }));
    expect(onPreset).toHaveBeenCalledWith('7d');
  });

  it('shows a validation error for a custom window that ends before it starts', () => {
    const onCustom = vi.fn();
    render(
      <TimeRangePicker
        value={{ kind: 'preset', preset: '24h' }}
        onPresetChange={vi.fn()}
        onCustomApply={onCustom}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Custom' }));
    fireEvent.change(screen.getByLabelText('Start'), { target: { value: '2026-12-01T10:00' } });
    fireEvent.change(screen.getByLabelText('End'), { target: { value: '2026-12-01T09:00' } });
    fireEvent.click(screen.getByRole('button', { name: 'Apply' }));
    expect(screen.getByRole('alert')).toHaveTextContent('after the start');
    expect(onCustom).not.toHaveBeenCalled();
  });

  it('applies a valid custom window as ISO instants', () => {
    const onCustom = vi.fn();
    render(
      <TimeRangePicker
        value={{ kind: 'preset', preset: '24h' }}
        onPresetChange={vi.fn()}
        onCustomApply={onCustom}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Custom' }));
    fireEvent.change(screen.getByLabelText('Start'), { target: { value: '2026-12-01T08:00' } });
    fireEvent.change(screen.getByLabelText('End'), { target: { value: '2026-12-01T20:00' } });
    fireEvent.click(screen.getByRole('button', { name: 'Apply' }));
    expect(onCustom).toHaveBeenCalledTimes(1);
    const [from, to] = onCustom.mock.calls[0];
    expect(Date.parse(to) - Date.parse(from)).toBe(12 * 3600 * 1000);
  });
});
