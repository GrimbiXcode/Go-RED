import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { TypedInputWidget } from '../components/config/TypedInputWidget';
import type { Property } from '../types/generated';

function renderWidget(value: unknown, types: string[], onChange = vi.fn()) {
  const property = { widget: 'typedInput', typedInput: { types, default: types[0] } } as unknown as Property;
  render(
    <TypedInputWidget
      id="value"
      property={property}
      value={value}
      onChange={onChange}
      setInvalid={() => {}}
      context={{ flow: null, nodeTypes: [] }}
    />,
  );
  return onChange;
}

describe('TypedInputWidget', () => {
  it('offers the expression, timestamp and buffer types', () => {
    renderWidget({ type: 'str', value: '' }, ['str', 'jsonata', 'date', 'bin', 're']);
    const options = Array.from(screen.getByLabelText('Value type').querySelectorAll('option')).map((o) => o.value);
    expect(options).toEqual(['str', 'jsonata', 'date', 'bin', 're']);
  });

  it('edits a JSONata expression in a text area and stores it as a value', () => {
    const onChange = renderWidget({ type: 'jsonata', value: 'payload' }, ['str', 'jsonata']);
    const area = screen.getByDisplayValue('payload');
    expect(area.tagName).toBe('TEXTAREA');
    fireEvent.change(area, { target: { value: '$sum(payload.items.price)' } });
    expect(onChange).toHaveBeenCalledWith({ type: 'jsonata', value: '$sum(payload.items.price)' });
  });

  it('picks a timestamp format from a list', () => {
    const onChange = renderWidget({ type: 'date', value: '' }, ['date']);
    const select = screen.getByDisplayValue('milliseconds since 1970');
    fireEvent.change(select, { target: { value: 'iso' } });
    expect(onChange).toHaveBeenCalledWith({ type: 'date', value: 'iso' });
  });

  it('keeps the text when switching from a reference to an expression', () => {
    const onChange = renderWidget({ type: 'msg', path: 'payload.a' }, ['msg', 'jsonata']);
    fireEvent.change(screen.getByLabelText('Value type'), { target: { value: 'jsonata' } });
    expect(onChange).toHaveBeenCalledWith({ type: 'jsonata', value: 'payload.a' });
  });

  it('offers no value where the property does', () => {
    const onChange = renderWidget({}, ['', 'str', 'bool', 'date']);
    const type = screen.getByLabelText('Value type') as HTMLSelectElement;
    expect(type.value).toBe('');
    expect(type.options[0].textContent).toBe('nothing');
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
    // What the control shows is what is stored.
    fireEvent.change(type, { target: { value: 'bool' } });
    expect(onChange).toHaveBeenLastCalledWith({ type: 'bool', value: 'false' });
  });

  it('goes back from a text to nothing', () => {
    const onChange = renderWidget({ type: 'str', value: 'x' }, ['', 'str']);
    fireEvent.change(screen.getByLabelText('Value type'), { target: { value: '' } });
    expect(onChange).toHaveBeenLastCalledWith({ type: '', value: '' });
  });
});
