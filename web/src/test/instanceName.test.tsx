import { afterEach, describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { Header } from '../components/Header';
import { useAccessStore } from '../lib/access';

afterEach(() => useAccessStore.setState({ access: null }));

describe('Header', () => {
  const header = () => render(<Header hasFlow hasChanges={false} canDeploy={false} canUndeploy={false} onDeploy={() => undefined} onUndeploy={() => undefined} {...({} as any)} />);

  it('names the instance if it has a name', () => {
    useAccessStore.setState({ access: { editor: true, edit: false, develop: { all: false }, deploy: { all: false }, dashboards: [], instance: { id: 'x', name: 'Press 1', labels: { line: '1' } } } });
    const { unmount } = header();
    expect(screen.getByTestId('instance-name')).toHaveTextContent('Press 1');
    expect(screen.getByTestId('instance-name')).toHaveAttribute('title', 'Press 1\nline: 1');
    expect(document.title).toBe('Press 1 – Go-RED');
    unmount();

    useAccessStore.setState({ access: { editor: true, edit: true, develop: { all: false }, deploy: { all: false }, dashboards: [], instance: { id: 'x' } } });
    header();
    expect(screen.queryByTestId('instance-name')).toBeNull();
  });
});
