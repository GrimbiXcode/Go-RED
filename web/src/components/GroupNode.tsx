import type { Node, NodeProps } from '@xyflow/react';
import type { Group } from '../types/generated';

/** Data of a group frame on the canvas. */
export interface GroupNodeData extends Record<string, unknown> {
  group: Group;
}

export type GroupCanvasNode = Node<GroupNodeData, 'gr-group'>;

/** Canvas id of a group frame; flow node ids never contain ':' (engine ID rules). */
export const GROUP_PREFIX = 'group:';
export const groupCanvasId = (id: string) => `${GROUP_PREFIX}${id}`;
export const isGroupCanvasId = (id: string) => id.startsWith(GROUP_PREFIX);
export const groupIdOf = (canvasId: string) => canvasId.slice(GROUP_PREFIX.length);

/**
 * A group frame: drawn behind the nodes, labelled at the top left. Its
 * fill and stroke come from the group's Node-RED style when set, else
 * from the design tokens.
 */
export function GroupNode({ data, selected }: NodeProps<GroupCanvasNode>) {
  const { group } = data;
  const style = group.style || {};
  const fill = typeof style.fill === 'string' && style.fill !== 'none' ? style.fill : undefined;
  const stroke = typeof style.stroke === 'string' && style.stroke !== 'none' ? style.stroke : undefined;
  return (
    <div
      className={`h-full w-full rounded-md border-2 ${selected ? 'border-accent' : 'border-line-strong'} ${fill ? '' : 'bg-surface/40'}`}
      style={{ ...(fill ? { backgroundColor: `color-mix(in srgb, ${fill} 25%, transparent)` } : {}), ...(stroke && !selected ? { borderColor: stroke } : {}) }}
      data-testid={`group-${group.id}`}
    >
      {group.name && <div className="px-2 pt-0.5 text-2xs font-medium text-muted truncate select-none">{group.name}</div>}
    </div>
  );
}
