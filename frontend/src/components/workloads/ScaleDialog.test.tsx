import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';
import { ScaleDialog } from './ScaleDialog';

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
});

describe('ScaleDialog bounds', () => {
  const renderDialog = (onSubmit = vi.fn().mockResolvedValue(undefined)) => {
    render(<ScaleDialog groupName="web" current={3} onClose={vi.fn()} onSubmit={onSubmit} />);
    return { onSubmit, input: screen.getByRole('spinbutton', { name: 'Replicas' }), submit: () => fireEvent.click(screen.getByRole('button', { name: 'Scale' })) };
  };

  it('prefills the current count and advertises the 0 to 100 range', () => {
    const { input } = renderDialog();
    expect(input).toHaveValue(3);
    expect(screen.getByText('Replicas (0 to 100)')).toBeInTheDocument();
  });

  it('rejects 101, negatives and fractions without calling onSubmit', () => {
    const { onSubmit, input, submit } = renderDialog();
    fireEvent.change(input, { target: { value: '101' } });
    submit();
    expect(screen.getByRole('alert')).toHaveTextContent('At most 100 replicas.');
    fireEvent.change(input, { target: { value: '-1' } });
    submit();
    expect(screen.getByRole('alert')).toHaveTextContent('whole number');
    fireEvent.change(input, { target: { value: '1.5' } });
    submit();
    expect(screen.getByRole('alert')).toHaveTextContent('whole number');
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('accepts the 0 and 100 edges', async () => {
    const { onSubmit, input, submit } = renderDialog();
    fireEvent.change(input, { target: { value: '0' } });
    submit();
    await waitFor(() => expect(onSubmit).toHaveBeenLastCalledWith(0));
    fireEvent.change(input, { target: { value: '100' } });
    submit();
    await waitFor(() => expect(onSubmit).toHaveBeenLastCalledWith(100));
  });

  it('keeps the dialog open and shows the failure message when onSubmit throws', async () => {
    const { input, submit } = renderDialog(vi.fn().mockRejectedValue(new Error('group is paused')));
    fireEvent.change(input, { target: { value: '5' } });
    submit();
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('group is paused'));
    expect(screen.getByRole('dialog')).toBeInTheDocument();
  });

  it('shows the field error from a 400 rather than the generic summary', async () => {
    const body = {
      error: 'invalid replica count',
      errors: [{ field: 'replicas', message: 'fixed host port 8080 (template.ports[0]) needs one host per replica: 5 replicas exceed the 2 hosts in placement' }],
    };
    const { input, submit } = renderDialog(vi.fn().mockRejectedValue({ response: { status: 400, data: body } }));
    fireEvent.change(input, { target: { value: '5' } });
    submit();
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('needs one host per replica'));
    expect(screen.getByRole('alert')).not.toHaveTextContent('invalid replica count');
  });
});
