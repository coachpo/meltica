import { useState } from 'react';
import { createRoot } from 'react-dom/client';
import { act, fireEvent, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { CodeEditor } from './code-editor';

vi.mock('./enhanced', () => ({
  Enhanced: () => {
    throw new Error('editor extension failed to initialize');
  },
}));

function Draft() {
  const [value, setValue] = useState('{"keep": 0}');
  return <CodeEditor label="Draft" language="json" value={value} onChange={setValue} />;
}

it('keeps the plain editor and working draft available when an extension fails during render', async () => {
  const caught = vi.fn();
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host, { onCaughtError: caught });
  const screen = within(host);
  try {
    await act(async () => root.render(<Draft />));
    await screen.findByText('Code highlighting unavailable. Plain text is still available.');
    expect(caught).toHaveBeenCalledWith(
      expect.objectContaining({ message: 'editor extension failed to initialize' }),
      expect.anything(),
    );
    const input = screen.getByRole('textbox', { name: 'Draft' });
    expect(input).toHaveValue('{"keep": 0}');
    fireEvent.change(input, { target: { value: '{"keep": 1}' } });
    expect(input).toHaveValue('{"keep": 1}');
    expect(screen.queryByRole('button', { name: 'Use code editor' })).toBeNull();
  } finally {
    await act(async () => root.unmount());
    host.remove();
  }
});
