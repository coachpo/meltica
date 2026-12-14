import { act, fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { CopyButton, Digest } from './feedback';
import { Facts } from './records';

it('does not attribute a pending or completed clipboard write to another target', async () => {
  let finish!: () => void;
  const first = new Promise<void>((resolve) => {
    finish = resolve;
  });
  const writeText = vi.fn().mockReturnValueOnce(first).mockResolvedValue(undefined);
  const old = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
  try {
    const { rerender } = render(<CopyButton value="hash-A" />);
    const copy = screen.getByRole('button', { name: 'Copy value' });
    copy.focus();
    fireEvent.click(copy);
    rerender(<CopyButton value="hash-B" />);
    await act(async () => finish());
    expect(screen.getByRole('status')).toBeEmptyDOMElement();
    expect(copy).toHaveFocus();
    await act(async () => {
      fireEvent.click(copy);
    });
    expect(screen.getByRole('status')).toHaveTextContent('Copied');
    expect(writeText.mock.calls).toEqual([['hash-A'], ['hash-B']]);
    rerender(<CopyButton value="hash-C" />);
    expect(screen.getByRole('status')).toBeEmptyDOMElement();
  } finally {
    if (old) Object.defineProperty(navigator, 'clipboard', old);
    else Reflect.deleteProperty(navigator, 'clipboard');
  }
});

it('offers the full digest on failure and clears the fallback when the target changes', async () => {
  const writeText = vi.fn().mockRejectedValueOnce(new Error('Denied')).mockResolvedValue(undefined);
  const old = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
  try {
    const first = 'sha256:' + '1'.repeat(64),
      next = first.slice(0, -1) + '2';
    const show = (term: string, value: string) => (
      <Facts rows={[[term, <Digest key="digest" value={value} />]]} />
    );
    const { rerender } = render(show('Revision', first));
    const copy = screen.getByRole('button', { name: 'Copy hash' });
    copy.focus();
    await act(async () => {
      fireEvent.click(copy);
    });
    expect(copy).toHaveFocus();
    expect(copy).toHaveAccessibleDescription(first.slice(7, 19));
    expect(screen.getByRole('textbox', { name: 'Value to copy manually' })).toHaveValue(first);
    rerender(show('版本', first));
    expect(screen.getByRole('textbox')).toHaveValue(first);
    rerender(show('版本', next));
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
    await act(async () => {
      fireEvent.click(copy);
    });
    expect(writeText.mock.calls).toEqual([[first], [next]]);
    expect(screen.getByRole('status')).toHaveTextContent('Copied');
    expect(copy).toHaveFocus();
  } finally {
    if (old) Object.defineProperty(navigator, 'clipboard', old);
    else Reflect.deleteProperty(navigator, 'clipboard');
  }
});
