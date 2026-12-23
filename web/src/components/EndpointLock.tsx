import { Lock, LockOpen } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useFlowStore } from '../store/flowStore';
import type { FlowNode } from '../types/flow';
import type { NodeMetadata } from '../types/node';

/**
 * The lock on the canvas node of an endpoint: closed with an access profile
 * that asks who is calling, open without one. A node type is an endpoint
 * when it has a property `auth` that selects an http-auth node.
 */
export function EndpointLock({ node, metadata }: { node: FlowNode; metadata: NodeMetadata | null }) {
  const { t } = useTranslation();
  const isEndpoint = !!metadata?.configSchema?.properties?.auth?.nodeTypes?.includes('http-auth');
  const profile = useFlowStore((state) => (isEndpoint ? state.flow?.nodes[String(node.config?.auth || '')] : undefined));
  if (!isEndpoint) return null;
  const guarded = !!profile && profile.config?.method !== 'none';
  const Icon = guarded ? Lock : LockOpen;
  const label = guarded ? t('canvas.guarded', { profile: profile.name || t('canvas.accessProfile') }) : t('canvas.unguarded');
  return (
    <span role="img" className="mr-1" aria-label={label} title={label} data-testid="endpoint-lock" data-guarded={guarded}>
      {/* A filled body tells the two apart at small sizes. */}
      <Icon className={`w-3.5 h-3.5 ${guarded ? '[&_rect]:fill-current' : ''}`} aria-hidden="true" />
    </span>
  );
}
