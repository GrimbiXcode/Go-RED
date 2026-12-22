import { afterEach, expect, it, vi } from 'vitest';
import { wsClient, type ConnectionState } from '../lib/wsClient';
import { bindServerEvents } from '../store/bindServerEvents';
import { useFlowStore } from '../store/flowStore';

afterEach(() => {
  vi.restoreAllMocks();
});

it('saves again when the connection is back and the last save had failed', () => {
  let changed: (state: ConnectionState) => void = () => undefined;
  vi.spyOn(wsClient, 'connect').mockImplementation(() => undefined);
  vi.spyOn(wsClient, 'send').mockResolvedValue(undefined);
  vi.spyOn(wsClient, 'onStateChange').mockImplementation((listener) => {
    changed = listener;
    return () => undefined;
  });
  const flushSave = vi.fn(async () => undefined);
  const before = useFlowStore.getState();
  useFlowStore.setState({ flushSave, saveState: 'idle' });
  const stop = bindServerEvents();
  const state = (connected: boolean): ConnectionState => ({ connected, connecting: false, error: null, attempts: 0 });

  changed(state(true));
  expect(flushSave).not.toHaveBeenCalled();
  changed(state(false));
  useFlowStore.setState({ saveState: 'error' });
  changed(state(true));
  expect(flushSave).toHaveBeenCalledTimes(1);

  stop();
  useFlowStore.setState(before, true);
});
