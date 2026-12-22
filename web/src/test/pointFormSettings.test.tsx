import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import '../i18n';
import { PointControlSettings } from '../components/PointControlSettings';
import type { PointDefinition } from '../types/generated';

describe('a form control', () => {
  it('is put together from fields', () => {
    const seen = vi.fn();
    function Host() {
      const [point, setPoint] = useState<PointDefinition>({ path: 'p', kind: 'auto', limits: {} });
      seen(point);
      return <PointControlSettings point={point} listening onEdit={setPoint} />;
    }
    render(<Host />);
    fireEvent.change(screen.getByLabelText('Operation'), { target: { value: 'form' } });
    fireEvent.change(screen.getByLabelText('Name in the message 1'), { target: { value: 'size' } });
    fireEvent.change(screen.getByLabelText('Kind 1'), { target: { value: 'select' } });
    fireEvent.change(screen.getByLabelText('One option per line 1'), { target: { value: 'S\nM' } });
    fireEvent.click(screen.getByLabelText('Required'));
    expect(seen.mock.lastCall![0].control).toMatchObject({ kind: 'form', fields: [{ name: 'size', kind: 'select', options: ['S', 'M'], required: true }] });
    expect(screen.queryByLabelText('Protection against accidents')).toBeNull();
  });
});
