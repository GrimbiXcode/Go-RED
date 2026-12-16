import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { Header, type HeaderProps } from '../components/Header';

function renderHeader(props: Partial<HeaderProps> = {}) {
  const handlers = {
    onDeploy: vi.fn(),
    onDeployAll: vi.fn(),
    onRestartAll: vi.fn(),
    onDeployModeChange: vi.fn(),
    onUndeploy: vi.fn(),
    onUndo: vi.fn(),
    onRedo: vi.fn(),
    onExport: vi.fn(),
    onImport: vi.fn(),
  };
  render(
    <Header hasFlow hasChanges={false} canDeploy={false} canUndeploy canUndo={false} canRedo={false} runningFlows={2} deployMode="full" {...handlers} {...props} />,
  );
  return handlers;
}

describe('Deploy menu', () => {
  it('opens without changes to restart every flow or switch the deploy mode', () => {
    const handlers = renderHeader();
    fireEvent.click(screen.getByTestId('deploy-options'));
    expect(screen.getByRole('menuitemradio', { name: /Restart every node/ })).toHaveAttribute('aria-checked', 'true');

    fireEvent.click(screen.getByTestId('deploy-mode-nodes'));
    expect(handlers.onDeployModeChange).toHaveBeenCalledWith('nodes');

    fireEvent.click(screen.getByRole('menuitem', { name: 'Restart all running flows' }));
    expect(handlers.onRestartAll).toHaveBeenCalled();
  });

  it('cannot restart when no flow runs', () => {
    renderHeader({ runningFlows: 0 });
    fireEvent.click(screen.getByTestId('deploy-options'));
    expect(screen.getByRole('menuitem', { name: 'Restart all running flows' })).toBeDisabled();
  });
});
