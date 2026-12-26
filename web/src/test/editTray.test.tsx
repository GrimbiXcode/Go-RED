import { describe, it, expect, beforeEach, vi } from 'vitest';
import * as api from '../utils/api';
import { render, screen, fireEvent, within } from '@testing-library/react';
import { NodeEditTray } from '../components/NodeEditTray';
import { useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import type { NodeMetadata, Property } from '../types/generated';
import type { Flow, FlowNode } from '../types/flow';

function prop(overrides: Partial<Property>): Property {
  return { type: 'string', description: '', default: undefined, enum: [], pattern: '', ...overrides };
}

const switchType: NodeMetadata = {
  id: 'switch',
  type: 'switch',
  name: 'Switch',
  description: 'Routes',
  category: 'function',
  inputs: [{ id: 'input', name: 'Input', description: '', required: true }],
  outputs: [],
  configSchema: {
    properties: {
      checkAll: prop({ type: 'boolean', default: true, label: 'Check all rules', order: 3, widget: 'boolean', description: 'Stop after the first match when off' }),
      property: prop({ type: 'object', default: { type: 'msg', path: 'payload' }, label: 'Property', order: 1, widget: 'typedInput', typedInput: { types: ['msg', 'flow', 'global'], default: 'msg' } }),
      rules: prop({
        type: 'array',
        default: [],
        label: 'Rules',
        order: 2,
        widget: 'list',
        items: {
          properties: {
            operator: prop({ default: 'eq', label: 'Operator', order: 1, widget: 'select', options: [{ value: 'eq', label: '==' }, { value: 'btwn', label: 'is between' }, { value: 'else', label: 'otherwise' }] }),
            value: prop({ type: 'object', default: { type: 'str', value: '' }, label: 'Value', order: 2, widget: 'typedInput', typedInput: { types: ['str', 'num'], default: 'str' }, visibleWhen: { property: 'operator', values: ['eq', 'btwn'] } }),
            value2: prop({ type: 'object', default: { type: 'str', value: '' }, label: 'and', order: 3, widget: 'typedInput', typedInput: { types: ['str', 'num'], default: 'str' }, visibleWhen: { property: 'operator', values: ['btwn'] } }),
          },
          required: ['operator', 'value'],
        },
      }),
    },
    required: [],
  },
  icon: '',
  tags: [],
  help: '**Routes messages** by rules.',
  outputsFrom: { property: 'rules', label: '{{operator}} {{value.value}}' },
};

const httpInType: NodeMetadata = {
  id: 'http in',
  type: 'http in',
  name: 'HTTP In',
  description: '',
  category: 'network',
  inputs: [],
  outputs: [{ id: 'output', name: 'Output', description: '', required: true }],
  configSchema: {
    properties: {
      method: prop({ enum: ['GET', 'POST'], default: 'GET', label: 'Method', order: 1, widget: 'select' }),
      path: prop({ label: 'Path', order: 2, widget: 'text', placeholder: '/hook' }),
      responseTimeoutMs: prop({ type: 'number', default: 30000, label: 'Response timeout', order: 3, widget: 'duration', unit: 'ms' }),
      broker: prop({ label: 'Broker', order: 4, widget: 'nodeSelect', nodeTypes: ['mqtt-broker'] }),
    },
    required: ['path'],
  },
  icon: '',
  tags: [],
};

const functionType: NodeMetadata = {
  id: 'function',
  type: 'function',
  name: 'Function',
  description: '',
  category: 'function',
  inputs: [{ id: 'input', name: 'Input', description: '', required: true }],
  outputs: [{ id: 'output', name: 'Output', description: '', required: true }],
  configSchema: {
    properties: {
      code: prop({ default: 'return input;', label: 'Function', order: 1, widget: 'code', language: 'javascript' }),
      useMsg: prop({ type: 'boolean', default: false, label: 'Expose the message as msg', order: 2, widget: 'boolean' }),
    },
    required: ['code'],
  },
  icon: '',
  tags: [],
};

const flow: Flow = {
  id: 'f',
  name: 'F',
  description: '',
  nodes: {
    sw: { id: 'sw', type: 'switch', position: { x: 0, y: 0 }, config: {}, disabled: false },
    b1: { id: 'b1', type: 'mqtt-broker', name: 'Local broker', position: { x: 0, y: 0 }, config: {}, disabled: false },
    h1: { id: 'h1', type: 'http in', position: { x: 0, y: 0 }, config: { method: 'POST', path: '' }, disabled: false },
    fn: { id: 'fn', type: 'function', position: { x: 0, y: 0 }, config: { code: 'return input;' }, disabled: false },
  },
  connections: [],
  status: 'draft',
  config: { maxConcurrency: 1, environment: {} },
  createdAt: '',
  updatedAt: '',
};

function renderTray(node: FlowNode) {
  const onSave = vi.fn();
  const onClose = vi.fn();
  render(<NodeEditTray node={node} onSave={onSave} onClose={onClose} />);
  return { onSave, onClose };
}

describe('NodeEditTray', () => {
  beforeEach(() => {
    useFlowStore.setState({ flow });
    useNodeTypesStore.setState({ nodeTypes: [switchType, httpInType, functionType] });
  });

  it('renders schema fields in order, with the name on top and rules editable in a list', () => {
    const { onSave } = renderTray(flow.nodes.sw);
    const tray = screen.getByTestId('node-config');
    expect(within(tray).getByLabelText('Name')).toBeInTheDocument();

    const fields = within(tray).getAllByTestId(/^field-/).map((el) => el.getAttribute('data-testid'));
    expect(fields).toEqual(['field-property', 'field-rules', 'field-checkAll']);
    expect(within(tray).getByText('Stop after the first match when off')).toBeInTheDocument();

    // A new rule shows operator and value, but not the second value.
    fireEvent.click(screen.getByTestId('list-add-rules'));
    const item = screen.getByTestId('list-item-rules-0');
    expect(within(item).getByText('Output 1')).toBeInTheDocument();
    expect(within(item).getByTestId('field-rules.0.operator')).toBeInTheDocument();
    expect(within(item).getByTestId('field-rules.0.value')).toBeInTheDocument();
    expect(within(item).queryByTestId('field-rules.0.value2')).not.toBeInTheDocument();

    // The empty value is required, so Done is blocked with an inline error.
    const done = screen.getByTestId('config-done');
    expect(done).toBeDisabled();
    fireEvent.blur(within(item).getByRole('textbox'));
    expect(within(item).getByTestId('field-error')).toHaveTextContent('Required');

    fireEvent.change(within(item).getByRole('textbox'), { target: { value: 'on' } });
    expect(done).toBeEnabled();

    // "is between" reveals the second value; "otherwise" needs no value.
    fireEvent.change(within(item).getAllByRole('combobox')[0], { target: { value: 'btwn' } });
    expect(within(item).getByTestId('field-rules.0.value2')).toBeInTheDocument();
    fireEvent.change(within(item).getAllByRole('combobox')[0], { target: { value: 'else' } });
    expect(within(item).queryByTestId('field-rules.0.value')).not.toBeInTheDocument();

    fireEvent.click(done);
    expect(onSave).toHaveBeenCalledTimes(1);
    const patch = onSave.mock.calls[0][0];
    expect(patch.config.rules).toEqual([{ operator: 'else', value: { type: 'str', value: 'on' }, value2: { type: 'str', value: '' } }]);
    expect(patch.config.property).toEqual({ type: 'msg', path: 'payload' });
    expect(patch.config.checkAll).toBe(true);
    expect(patch.disabled).toBe(false);
  });

  it('validates required fields, offers node references and converts durations', () => {
    const { onSave } = renderTray(flow.nodes.h1);
    const done = screen.getByTestId('config-done');
    expect(done).toBeDisabled();
    expect(screen.getByTestId('config-problems')).toHaveTextContent('1 problem');
    // The asterisk says it; the error comes once the field is left empty.
    expect(screen.queryByTestId('field-error')).not.toBeInTheDocument();
    fireEvent.blur(screen.getByPlaceholderText('/hook'));
    expect(screen.getByTestId('field-error')).toHaveAttribute('data-field', 'path');

    fireEvent.change(screen.getByPlaceholderText('/hook'), { target: { value: '/e2e' } });
    expect(done).toBeEnabled();

    // Node references list only nodes of the requested types, never the node itself.
    const broker = screen.getByTestId('node-select-broker') as HTMLSelectElement;
    expect(Array.from(broker.options).map((o) => o.textContent)).toEqual(['None', 'Local broker (mqtt-broker)']);
    fireEvent.change(broker, { target: { value: 'b1' } });

    // 30000 ms is shown as 30 s and stored back in ms.
    const duration = screen.getByTestId('duration-responseTimeoutMs');
    expect(within(duration).getByRole('spinbutton')).toHaveValue(30);
    expect(within(duration).getByRole('combobox')).toHaveValue('s');
    fireEvent.change(within(duration).getByRole('spinbutton'), { target: { value: '5' } });

    fireEvent.click(done);
    expect(onSave.mock.calls[0][0].config).toEqual({ method: 'POST', path: '/e2e', responseTimeoutMs: 5000, broker: 'b1' });
  });

  it('converts a duration stored in minutes', () => {
    const interval = prop({ type: 'number', default: 90, label: 'Interval', order: 1, widget: 'duration', unit: 'min' });
    useNodeTypesStore.setState({ nodeTypes: [{ ...functionType, configSchema: { properties: { interval }, required: [] } }] });
    const { onSave } = renderTray({ ...flow.nodes.fn, config: { interval: 90 } });
    const duration = screen.getByTestId('duration-interval');
    expect(within(duration).getByRole('spinbutton')).toHaveValue(90);
    expect(within(duration).getByRole('combobox')).toHaveValue('min');
    fireEvent.change(within(duration).getByRole('combobox'), { target: { value: 'h' } });
    fireEvent.click(screen.getByTestId('config-done'));
    expect(onSave.mock.calls[0][0].config).toEqual({ interval: 5400 });
  });

  it('takes values from parameters of the server', async () => {
    vi.spyOn(api, 'fetchParameters').mockResolvedValue({
      revision: 1,
      parameters: [
        { name: 'PORT', kind: 'number', value: 1502, description: 'The press' },
        { name: 'PASS', kind: 'secret', value: '__PWRD__' },
      ],
      uses: [],
      missing: [],
      outdated: [],
    });
    vi.spyOn(api, 'fetchSecretNames').mockResolvedValue([]);
    const properties = {
      port: prop({ type: 'integer', default: 502, label: 'Port', order: 1, widget: 'number' }),
      auth: prop({ default: 'none', label: 'Login', order: 2, widget: 'select', options: [{ value: 'none', label: 'None' }, { value: 'basic', label: 'Password' }] }),
      user: prop({ label: 'User', order: 3, widget: 'text', visibleWhen: { property: 'auth', values: ['basic'] } }),
      password: prop({ label: 'Password', order: 4, widget: 'credential' }),
      outputs: prop({ type: 'integer', default: 1, label: 'Outputs', order: 5, widget: 'number' }),
    };
    useNodeTypesStore.setState({ nodeTypes: [{ ...functionType, configSchema: { properties, required: ['user'] }, outputsFrom: { property: 'outputs' } } as NodeMetadata] });
    const { onSave } = renderTray({ ...flow.nodes.fn, config: { auth: '${AUTH}', outputs: 1 } });
    const done = screen.getByTestId('config-done');
    expect(await screen.findByText(/Not a parameter of this server/)).toBeInTheDocument();
    // What depends on it is shown, but only the server knows whether it is needed.
    expect(screen.getByTestId('field-user')).toBeInTheDocument();
    expect(done).toBeEnabled();
    expect(screen.queryByRole('button', { name: 'Take Outputs from a parameter' })).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Take Port from a parameter' }));
    const port = within(screen.getByTestId('field-port')).getByRole('combobox');
    expect(done).toBeDisabled();
    fireEvent.change(port, { target: { value: 'PASS' } });
    expect(await screen.findByText('Secrets can only be used in password fields')).toBeInTheDocument();
    fireEvent.change(port, { target: { value: 'PORT' } });
    expect(await screen.findByText('On this server: 1502')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Take Password from a parameter' }));
    fireEvent.change(within(screen.getByTestId('field-password')).getByRole('combobox'), { target: { value: 'PASS' } });
    expect(await screen.findByText('A secret of this server')).toBeInTheDocument();
    fireEvent.click(within(screen.getByTestId('field-auth')).getByRole('button', { name: 'Enter a value instead' }));
    expect(screen.queryByTestId('field-user')).toBeNull();

    fireEvent.click(done);
    expect(onSave.mock.calls[0][0].config).toMatchObject({ port: '${PORT}', auth: 'none', password: '${PASS}', outputs: 1 });
  });

  it('edits code in CodeMirror and keeps notes and enabled state', () => {
    const { onSave } = renderTray(flow.nodes.fn);
    const editor = screen.getByTestId('code-editor');
    expect(editor).toHaveAttribute('data-language', 'javascript');
    expect(editor.querySelector('.cm-content')).toHaveTextContent('return input;');

    fireEvent.click(screen.getByTestId('config-tab-help'));
    fireEvent.change(screen.getByLabelText('Notes'), { target: { value: 'Doubles **everything**' } });
    expect(screen.queryByTestId('node-type-help')).toBeNull();
    fireEvent.click(screen.getByLabelText('Enabled'));

    fireEvent.click(screen.getByTestId('config-done'));
    expect(onSave.mock.calls[0][0]).toMatchObject({ description: 'Doubles **everything**', disabled: true, config: { code: 'return input;', useMsg: false } });
  });

  it('closes on Escape only while nothing was changed', () => {
    const { onClose } = renderTray(flow.nodes.fn);
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'x' } });
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: '' } });
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('shows the node type help as Markdown', () => {
    renderTray(flow.nodes.sw);
    fireEvent.click(screen.getByTestId('config-tab-help'));
    expect(screen.getByTestId('node-type-help').innerHTML).toContain('<strong>Routes messages</strong>');
  });
});

describe('NodeEditTray order of messages', () => {
  it('saves the order of a node with an input and has none for sources', () => {
    useNodeTypesStore.setState({ serverTypes: [functionType, httpInType], nodeTypes: [functionType, httpInType] });
    const onSave = vi.fn();
    const node = { id: 'n', type: 'function', name: '', position: { x: 0, y: 0 }, config: {}, disabled: false };
    const { unmount } = render(<NodeEditTray node={node} onClose={vi.fn()} onSave={onSave} />);
    const select = screen.getByLabelText('Order of messages');
    expect((select as HTMLSelectElement).value).toBe('');
    fireEvent.change(select, { target: { value: 'topic' } });
    expect(screen.getByText(/same msg.topic run one after the other/)).toBeTruthy();
    fireEvent.click(screen.getByTestId('config-done'));
    expect(onSave.mock.calls[0][0].processing).toBe('topic');
    unmount();

    render(<NodeEditTray node={{ ...node, type: 'http in', config: { path: '/a' } }} onClose={vi.fn()} onSave={onSave} />);
    expect(screen.queryByLabelText('Order of messages')).toBeNull();
    fireEvent.click(screen.getByTestId('config-done'));
    expect(onSave.mock.calls[1][0]).not.toHaveProperty('processing');
  });
});

describe('NodeEditTray credentials', () => {
  const brokerType: NodeMetadata = {
    id: 'mqtt-broker',
    type: 'mqtt-broker',
    name: 'MQTT Broker',
    description: '',
    category: 'config',
    inputs: [],
    outputs: [],
    configSchema: {
      properties: {
        username: prop({ label: 'Username', order: 1, widget: 'text' }),
        password: prop({ label: 'Password', order: 2, widget: 'credential' }),
      },
      required: [],
    },
    icon: '',
    tags: [],
  };
  const broker: FlowNode = { id: 'b9', type: 'mqtt-broker', position: { x: 0, y: 0 }, config: { username: 'u', password: '__PWRD__' }, disabled: false };

  beforeEach(() => {
    useFlowStore.setState({ flow: { ...flow, nodes: { ...flow.nodes, b9: broker } } });
    useNodeTypesStore.setState({ nodeTypes: [brokerType] });
  });

  it('shows a stored secret as stored, never as the marker, and sends the marker back unchanged', () => {
    const { onSave } = renderTray(broker);
    const input = within(screen.getByTestId('field-password')).getByPlaceholderText('Stored - type to replace');
    expect(input).toHaveValue('');
    fireEvent.click(screen.getByTestId('config-done'));
    expect(onSave.mock.calls[0][0].config.password).toBe('__PWRD__');
  });

  it('replaces the secret when something is typed', () => {
    const { onSave } = renderTray(broker);
    const input = within(screen.getByTestId('field-password')).getByPlaceholderText('Stored - type to replace');
    fireEvent.change(input, { target: { value: 'new-secret' } });
    expect(input).toHaveValue('new-secret');
    fireEvent.click(screen.getByTestId('config-done'));
    expect(onSave.mock.calls[0][0].config.password).toBe('new-secret');
  });

  it('refers to a secret of the server instead', async () => {
    vi.spyOn(api, 'fetchSecretNames').mockResolvedValue(['db', 'mqtt']);
    const { onSave } = renderTray(broker);
    const field = within(screen.getByTestId('field-password'));
    fireEvent.change(await field.findByRole('combobox', { name: 'Source' }), { target: { value: 'mqtt' } });
    expect(field.queryByPlaceholderText('Stored - type to replace')).toBeNull();
    fireEvent.click(screen.getByTestId('config-done'));
    expect(onSave.mock.calls[0][0].config.password).toBe('${secret:mqtt}');
  });

  it('shows a reference to a secret the server does not have, and goes back to typing', async () => {
    vi.spyOn(api, 'fetchSecretNames').mockResolvedValue([]);
    const { onSave } = renderTray({ ...broker, config: { username: 'u', password: '${secret:gone}' } });
    const select = screen.getByLabelText('Password');
    expect(select).toHaveDisplayValue('Secret of the server: gone (not found)');
    fireEvent.change(select, { target: { value: '' } });
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'typed' } });
    fireEvent.click(screen.getByTestId('config-done'));
    expect(onSave.mock.calls[0][0].config.password).toBe('typed');
  });

  it('takes a multi-line secret such as a PEM key in a masked text area', () => {
    const tlsType: NodeMetadata = {
      ...brokerType,
      id: 'tls-config',
      type: 'tls-config',
      configSchema: { properties: { keyPem: prop({ label: 'Private key', order: 1, widget: 'credential', multiline: true }) }, required: [] },
    };
    const tls: FlowNode = { id: 't9', type: 'tls-config', position: { x: 0, y: 0 }, config: { keyPem: '__PWRD__' }, disabled: false };
    useFlowStore.setState({ flow: { ...flow, nodes: { ...flow.nodes, t9: tls } } });
    useNodeTypesStore.setState({ nodeTypes: [tlsType] });
    const { onSave } = renderTray(tls);
    const area = within(screen.getByTestId('field-keyPem')).getByPlaceholderText('Stored - type to replace');
    expect(area.tagName).toBe('TEXTAREA');
    expect(area).toHaveAttribute('data-masked', 'true');
    const key = '-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----';
    fireEvent.change(area, { target: { value: key } });
    fireEvent.click(screen.getByRole('button', { name: 'Show' }));
    expect(area).not.toHaveAttribute('data-masked');
    fireEvent.click(screen.getByTestId('config-done'));
    expect(onSave.mock.calls[0][0].config.keyPem).toBe(key);
  });
});
