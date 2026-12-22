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

  it('counts the modified flows only when there are some, and closes with Escape', () => {
    renderHeader();
    fireEvent.click(screen.getByTestId('deploy-options'));
    expect(screen.getByRole('menuitem', { name: 'Deploy all modified flows' })).toBeDisabled();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
  });

  it('deploys every modified flow with the main button while a subflow is open', () => {
    const handlers = renderHeader({ hasFlow: false, inSubflow: true, modifiedFlows: 2 });
    const button = screen.getByTestId('deploy-button');
    expect(button).toHaveTextContent('Deploy all modified flows (2)');
    fireEvent.click(button);
    expect(handlers.onDeployAll).toHaveBeenCalled();
    expect(handlers.onDeploy).not.toHaveBeenCalled();
  });

  it('has nothing to deploy from a subflow without modified flows', () => {
    renderHeader({ hasFlow: false, inSubflow: true });
    expect(screen.getByTestId('deploy-button')).toBeDisabled();
  });

  it('cannot restart when no flow runs', () => {
    renderHeader({ runningFlows: 0 });
    fireEvent.click(screen.getByTestId('deploy-options'));
    expect(screen.getByRole('menuitem', { name: 'Restart all running flows' })).toBeDisabled();
  });
});
