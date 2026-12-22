import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { useFlowStore } from '../store/flowStore';
import { widgetRegistry } from '../components/config/widgets';
import type { Property } from '../types/generated';
import type { Flow } from '../types/flow';

const fetchLinkTargets = vi.fn();
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), fetchLinkTargets: () => fetchLinkTargets(), fetchDashboards: async () => [{ id: 'home', name: 'Home' }] }));


const flow: Flow = {
  id: 'main',
  name: 'Main',
  description: '',
  nodes: {
    out: { id: 'out', type: 'link out', position: { x: 0, y: 0 }, config: {}, disabled: false },
    here: { id: 'here', type: 'link in', name: 'local entry', position: { x: 0, y: 0 }, config: {}, disabled: false },
  },
  connections: [],
  status: 'draft',
  config: { maxConcurrency: 1, environment: {} },
  createdAt: '',
  updatedAt: '',
};

function renderSelect(property: Partial<Property>, value: unknown, onChange = vi.fn()) {
  const NodeSelect = widgetRegistry.nodeSelect;
  render(
    <NodeSelect
      id="links"
      property={{ type: 'string', widget: 'nodeSelect', nodeTypes: ['link in'], ...property } as Property}
      value={value}
      onChange={onChange}
      setInvalid={() => {}}
      context={{ flow, nodeTypes: [{ type: 'link in', name: 'Link In' } as never], nodeId: 'out' }}
    />,
  );
  return onChange;
}

describe('NodeSelectWidget across flows', () => {
  beforeEach(() => {
    fetchLinkTargets.mockReset();
    fetchLinkTargets.mockResolvedValue([
      { flowId: 'main', flowName: 'Main', nodeId: 'here', name: 'local entry' },
      { flowId: 'lib', flowName: 'Library', nodeId: 'dbl', name: 'double' },
    ]);
  });

  it('offers the link in nodes of other flows as flowId:nodeId, grouped by flow', async () => {
    const onChange = renderSelect({ crossFlow: true }, '');
    const select = screen.getByTestId('node-select-links') as HTMLSelectElement;
    await waitFor(() => expect(select.querySelector('optgroup[label="Library"]')).not.toBeNull());
    const values = Array.from(select.querySelectorAll('option')).map((o) => o.value);
    expect(values).toEqual(['', 'here', 'lib:dbl']);
    fireEvent.change(select, { target: { value: 'lib:dbl' } });
    expect(onChange).toHaveBeenCalledWith('lib:dbl');
  });

  it('labels remote targets with their flow in a multiple selection and keeps unknown ones', async () => {
    const onChange = renderSelect({ crossFlow: true, multiple: true, type: 'array' }, ['gone:x']);
    const remote = await screen.findByLabelText('double (flow Library)');
    fireEvent.click(remote);
    expect(onChange).toHaveBeenCalledWith(['lib:dbl', 'gone:x']);
  });

  it('asks the server only when the property allows other flows', () => {
    renderSelect({}, '');
    expect(fetchLinkTargets).not.toHaveBeenCalled();
    expect(Array.from((screen.getByTestId('node-select-links') as HTMLSelectElement).options).map((o) => o.value)).toEqual(['', 'here']);
  });
});

describe('NodeSelectWidget for config nodes', () => {
  const render2 = (nodes: Flow['nodes'], required = true) => {
    const onChange = vi.fn();
    const NodeSelect = widgetRegistry.nodeSelect;
    const property = { type: 'string', widget: 'nodeSelect', nodeTypes: ['mqtt-broker'] } as unknown as Property;
    const context = { flow: { ...flow, nodes }, nodeTypes: [{ type: 'mqtt-broker', name: 'MQTT Broker', category: 'config' } as never], nodeId: 'out' };
    render(<NodeSelect id="broker" property={property} value="" onChange={onChange} setInvalid={() => {}} required={required} context={context} />);
    return onChange;
  };
  const broker = (id: string) => ({ [id]: { id, type: 'mqtt-broker', position: { x: 0, y: 0 }, config: {}, disabled: false } });

  it('adds the missing node instead of offering none', () => {
    const addNode = vi.fn(() => 'new');
    useFlowStore.setState({ addNode });
    const onChange = render2({ out: { ...flow.nodes.out, position: { x: 5, y: 10 } } });
    fireEvent.click(screen.getByRole('button', { name: '+ Add MQTT Broker' }));
    expect(addNode).toHaveBeenCalledWith('mqtt-broker', { x: 5, y: 90 });
    expect(onChange).toHaveBeenCalledWith('new');
  });

  it('chooses the only one for a required field, and nothing else', () => {
    expect(render2({ ...flow.nodes, ...broker('b1') })).toHaveBeenCalledWith('b1');
    expect(render2({ ...flow.nodes, ...broker('b1') }, false)).not.toHaveBeenCalled();
    expect(render2({ ...flow.nodes, ...broker('b1'), ...broker('b2') })).not.toHaveBeenCalled();
  });
});

describe('DashboardWidget', () => {
  it('offers the dashboards by name and keeps one that is gone', async () => {
    const onChange = vi.fn();
    const Dashboard = widgetRegistry.dashboard;
    render(<Dashboard id="dashboard" property={{ type: 'string' } as Property} value="old" onChange={onChange} setInvalid={() => {}} context={{ flow, nodeTypes: [] }} />);
    await screen.findByRole('option', { name: 'Home' });
    const select = screen.getByRole('combobox') as HTMLSelectElement;
    expect(select.value).toBe('old');
    expect(Array.from(select.options).map((o) => o.textContent)).toEqual(['All', 'old', 'Home']);
    fireEvent.change(select, { target: { value: '' } });
    expect(onChange).toHaveBeenCalledWith('');
  });
});
