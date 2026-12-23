import { afterEach, describe, expect, it } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import '../i18n';
import { EndpointLock } from '../components/EndpointLock';
import { useFlowStore } from '../store/flowStore';
import type { Flow, FlowNode } from '../types/flow';
import type { NodeMetadata } from '../types/node';

const endpoint = { configSchema: { properties: { auth: { type: 'string', nodeTypes: ['http-auth'] } } } } as unknown as NodeMetadata;
const node = (id: string, config: Record<string, unknown>, name = ''): FlowNode => ({ id, type: 'x', name, position: { x: 0, y: 0 }, config, disabled: false });

describe('EndpointLock', () => {
  afterEach(() => act(() => useFlowStore.setState({ flow: null })));

  const lockOf = (auth: string) => {
    const nodes = { p: node('p', { method: 'jwt' }, 'Plant login'), open: node('open', { method: 'none' }, 'Open') };
    useFlowStore.setState({ flow: { id: 'f', nodes } as unknown as Flow });
    render(<EndpointLock node={node('h', { auth })} metadata={endpoint} />);
    return screen.getByTestId('endpoint-lock');
  };

  it('is closed with a profile and names it', () => {
    const lock = lockOf('p');
    expect(lock).toHaveAttribute('data-guarded', 'true');
    expect(lock).toHaveAccessibleName('Access with Plant login');
  });

  it.each([['no profile', ''], ['a deleted profile', 'gone'], ['a profile that asks nothing', 'open']])('is open with %s', (_, auth) => {
    expect(lockOf(auth)).toHaveAttribute('data-guarded', 'false');
  });

  it('is only shown for endpoints', () => {
    const { container } = render(<EndpointLock node={node('h', {})} metadata={{ configSchema: { properties: {} } } as unknown as NodeMetadata} />);
    expect(container).toBeEmptyDOMElement();
  });
});
