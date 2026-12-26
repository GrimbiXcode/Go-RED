import { useState } from 'react';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ExploreRequest, ExploreResult, Property } from '../types/generated';
import type { WidgetContext } from '../components/config/types';

const explore = vi.hoisted(() => vi.fn());
const saved = vi.hoisted(() => vi.fn());
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), exploreNode: explore, saveFile: saved }));

import { freeName } from '../components/config/ExploreDialog';
import { PropertyFields } from '../components/config/PropertyFields';

const property = (schema: Partial<Property>): Property => ({ type: 'string', description: '', default: '', enum: [], pattern: '', ...schema }) as Property;
const context = { flow: { id: 'f', name: 'f', nodes: {}, connections: [] }, nodeTypes: [], nodeId: 'plc' } as unknown as WidgetContext;

function Form({ properties, initial, seen }: { properties: Record<string, Property>; initial: Record<string, unknown>; seen: (config: Record<string, unknown>) => void }) {
  const [config, setConfig] = useState(initial);
  seen(config);
  return <PropertyFields schema={{ properties, required: [] }} config={config} onChange={(key, value) => setConfig((now) => ({ ...now, [key]: value }))} errors={{}} context={context} setInvalid={() => {}} />;
}

function show(properties: Record<string, Property>, initial: Record<string, unknown>) {
  let config = initial;
  render(<Form properties={properties} initial={initial} seen={(next) => (config = next)} />);
  return () => config;
}

const values = property({
  type: 'array',
  label: 'Values',
  widget: 'list',
  explore: { kind: 'variable', id: 'nodeId' },
  items: { properties: { name: property({}), nodeId: property({}), unit: property({ default: '-' }) }, required: [] },
});

const tree: Record<string, ExploreResult> = {
  '': { items: [{ id: 'a', name: 'Line A', kind: 'object' }, { id: 'b', name: 'Line B', kind: 'object' }] },
  a: { items: [{ id: 'a.speed', name: 'Speed', kind: 'variable', type: 'Float', writable: true }, { id: 'a.stop', name: 'Stop', kind: 'method' }] },
  b: { items: [{ id: 'b.speed', name: 'Speed', kind: 'variable', type: 'Float' }], more: true },
};

beforeEach(() => {
  explore.mockReset();
  saved.mockReset();
  explore.mockImplementation(async (_flow: string, _node: string, request: ExploreRequest) => tree[request.parent ?? '']);
});

const row = async (id: string) => within(await screen.findByTestId(`explore-item-${id}`));

describe('finding values', () => {
  it('adds the chosen ones to the list', async () => {
    const config = show({ url: property({ order: 1 }), values }, { url: 'typed', values: [{ name: 'Speed', nodeId: 'a.speed' }] });
    fireEvent.click(screen.getByTestId('explore-values'));
    fireEvent.click((await row('a')).getByRole('button'));
    await row('a.speed');
    expect(explore).toHaveBeenLastCalledWith('f', 'plc', expect.objectContaining({ kind: 'items', parent: 'a', config: expect.objectContaining({ url: 'typed' }) }));
    const there = (await row('a.speed')).getByRole('checkbox');
    expect(there).toBeChecked();
    expect(there).toBeDisabled();
    expect((await row('a.stop')).queryByRole('checkbox')).toBeNull();
    fireEvent.click((await row('b')).getByRole('button'));
    fireEvent.click((await row('b.speed')).getByRole('checkbox'));
    expect(screen.getByText('There is more than can be shown here.')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Add 1 value' }));
    expect(config().values).toEqual([
      { name: 'Speed', nodeId: 'a.speed' },
      { name: 'Line B.Speed', nodeId: 'b.speed', unit: '-' },
    ]);
    expect(screen.queryByTestId('explore-dialog')).toBeNull();
  });

  it('fills in one ID by way of the chosen connection', async () => {
    const properties = { endpoint: property({ order: 1 }), nodeId: property({ order: 2, explore: { kind: 'variable', via: 'endpoint' } }) };
    const config = show(properties, { endpoint: '', nodeId: '' });
    expect(screen.getByTestId('explore-nodeId')).toBeDisabled();
    fireEvent.change(document.getElementById('endpoint')!, { target: { value: 'other' } });
    fireEvent.click(screen.getByTestId('explore-nodeId'));
    fireEvent.click((await row('a')).getByRole('button'));
    await row('a.speed');
    expect(explore).toHaveBeenLastCalledWith('f', 'other', { kind: 'items', parent: 'a', config: undefined });
    fireEvent.click((await row('a.speed')).getByRole('radio'));
    fireEvent.click(screen.getByTestId('explore-take'));
    expect(config().nodeId).toBe('a.speed');
  });

  it('filters what is open and shows errors with a second attempt', async () => {
    explore.mockRejectedValueOnce(new Error('nobody answers'));
    show({ values }, { values: [] });
    fireEvent.click(screen.getByTestId('explore-values'));
    expect(await screen.findByTestId('explore-error')).toHaveTextContent('nobody answers');
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    fireEvent.click((await row('a')).getByRole('button'));
    await row('a.speed');
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'spee' } });
    expect(screen.getByTestId('explore-item-a.speed')).toBeInTheDocument();
    expect(screen.queryByTestId('explore-item-b')).toBeNull();
    expect(screen.queryByTestId('explore-item-a.stop')).toBeNull();
  });

  it('finds names that are free', () => {
    const names = new Set(['Speed', 'A.Speed', 'Hall.A.Speed']);
    expect(freeName('Count', ['A'], names)).toBe('Count');
    expect(freeName('Speed', ['Hall', 'B'], names)).toBe('B.Speed');
    expect(freeName('Speed', ['Hall', 'A'], names)).toBe('Hall.A.Speed 2');
  });
});

describe('certificates', () => {
  const peer = { subject: 'CN=PLC', issuer: 'CN=PLC', notBefore: '2020-01-01T00:00:00Z', notAfter: '2021-01-01T00:00:00Z', sha256: 'AB:CD', sha1: 'EF:01' };
  const own = { ...peer, subject: 'CN=Go-RED', sha256: '11:22', pem: '-----BEGIN CERTIFICATE-----\nAAEC\n-----END CERTIFICATE-----\n' };
  const fingerprints = property({ type: 'array', widget: 'stringList', explore: { kind: 'peer' } });

  it('are accepted by hand', async () => {
    explore.mockResolvedValue({ peer, own, offers: ['encrypted with Basic256Sha256'] });
    const config = show({ fingerprints }, { fingerprints: [''] });
    fireEvent.click(screen.getByTestId('explore-fingerprints'));
    const shown = await screen.findByTestId('explore-peer');
    expect(shown).toHaveTextContent('AB:CD');
    expect(shown).toHaveTextContent('expired');
    expect(screen.getByText(/encrypted with Basic256Sha256/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Save as .der' }));
    const [blob, name] = saved.mock.calls[0];
    expect(name).toBe('go-red-certificate.der');
    expect((blob as Blob).size).toBe(3);
    fireEvent.click(screen.getByTestId('explore-accept'));
    expect(config().fingerprints).toEqual(['AB:CD']);
    fireEvent.click(screen.getByTestId('explore-fingerprints'));
    await waitFor(() => expect(screen.getByText('Go-RED accepts this certificate already.')).toBeInTheDocument());
    expect(screen.queryByTestId('explore-accept')).toBeNull();
  });

  it('are only shown where there is nothing to accept', async () => {
    explore.mockResolvedValue({ own });
    show({ certificate: property({ explore: { kind: 'peer' } }) }, { certificate: '' });
    fireEvent.click(screen.getByRole('button', { name: 'Show…' }));
    expect(await screen.findByTestId('explore-own')).toHaveTextContent('CN=Go-RED');
    expect(screen.getByText(/has no certificate/)).toBeInTheDocument();
    expect(screen.queryByTestId('explore-accept')).toBeNull();
  });
});
