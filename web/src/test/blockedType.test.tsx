import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { ReactFlowProvider } from '@xyflow/react';
import { flowNodeToCanvasNode } from '../components/FlowCanvas';
import { NodeComponent } from '../components/NodeComponent';
import type { FlowNode } from '../types/flow';
import type { NodeMetadata } from '../types/node';

const output = { id: 'output', name: 'Output', description: '', required: true };
const metadata = {
  id: 'exec', type: 'exec', name: 'Exec', description: 'Runs a command', category: 'function', inputs: [], outputs: [output],
  configSchema: { properties: {}, required: [] }, icon: 'terminal', tags: [], blocked: true,
} as NodeMetadata;

describe('a node of a type the server blocks', () => {
  it('says so and keeps its ports', () => {
    const node: FlowNode = { id: 'x', type: 'exec', position: { x: 0, y: 0 }, config: {}, disabled: false };
    const { data } = flowNodeToCanvasNode(node, { exec: metadata }, 'f', [], true);
    expect(data.missing).toBe(false);
    expect(data.outputs).toEqual([output]);
    render(
      <ReactFlowProvider>
        <NodeComponent {...({ id: 'x', data, selected: false } as unknown as Parameters<typeof NodeComponent>[0])} />
      </ReactFlowProvider>
    );
    expect(screen.getByTitle('This server does not run nodes of this type: messages are dropped')).toBeInTheDocument();
  });
});
