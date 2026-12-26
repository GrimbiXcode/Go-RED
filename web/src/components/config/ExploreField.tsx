import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { Property } from '../../types/generated';
import { ExploreDialog } from './ExploreDialog';
import type { WidgetContext } from './types';

export interface ExploreFieldProps {
  id: string;
  property: Property;
  value: unknown;
  onChange: (value: unknown) => void;
  /** The form as it is now; nothing needs to be saved to look around. */
  config: Record<string, unknown>;
  context: WidgetContext;
}

/** The button below a field that can be filled in with what the machine on the other side has. */
export function ExploreField({ id, property, value, onChange, config, context }: ExploreFieldProps) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const hint = property.explore;
  if (!hint || !context.flow || !context.nodeId) return null;
  const node = hint.via ? String(config[hint.via] ?? '') : context.nodeId;
  // A certificate that is only shown, not accepted.
  const show = hint.kind === 'peer' && property.type !== 'array';
  return (
    <>
      <button
        type="button"
        className="mt-1 block text-xs text-accent-text hover:underline disabled:text-faint disabled:no-underline"
        disabled={!node}
        title={node ? undefined : t('explore.noNode')}
        onClick={() => setOpen(true)}
        data-testid={`explore-${id}`}
      >
        {t(show ? 'explore.show' : 'explore.find')}
      </button>
      {open && (
        <ExploreDialog
          flowId={context.flow.id}
          nodeId={node}
          config={hint.via ? undefined : config}
          property={property}
          value={value}
          onChange={show ? undefined : onChange}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
}
