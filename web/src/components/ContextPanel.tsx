import { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import { RefreshCw, Trash2 } from 'lucide-react';
import { useContextStore } from '../store/contextStore';
import { useEditorStore } from '../store/editorStore';
import { useFlowStore } from '../store/flowStore';
import { notify } from '../store/notificationStore';
import { mayDeploy, useAccessStore } from '../lib/access';
import { errorMessage } from '../utils/errors';
import type { ContextValue } from '../utils/api';
import { HexDump, bytesOfHex } from './HexDump';
import { JsonTree } from './JsonTree';

/** Objects and arrays arrive as JSON text, cut off when long; whatever does not parse is shown as text. */
function Value({ value }: { value: ContextValue }) {
  if (/^(object|array)/i.test(value.format)) {
    try {
      return <JsonTree value={JSON.parse(value.msg)} expandDepth={0} />;
    } catch {
      // Cut off: shown as text below.
    }
  }
  const buffer = /^buffer\[(\d+)\]$/.exec(value.format);
  if (buffer) return <HexDump bytes={bytesOfHex(value.msg)} length={Number(buffer[1])} />;
  return <div className="font-mono text-2xs text-fg break-all whitespace-pre-wrap">{value.msg}</div>;
}

function Section({ path, title, flowId }: { path: string; title: string; flowId?: string }) {
  const { t } = useTranslation();
  const entry = useContextStore((state) => state.contexts[path]);
  const load = useContextStore((state) => state.load);
  const allowed = useAccessStore((state) => mayDeploy(state, flowId));
  const removeKey = useContextStore((state) => state.removeKey);

  useEffect(() => {
    void load(path);
  }, [path, load]);

  const remove = async (store: string, key: string) => {
    if (!window.confirm(t('contextPanel.confirmDelete', { key }))) return;
    try {
      await removeKey(path, store, key);
    } catch (error) {
      notify('error', t('contextPanel.deleteFailed', { message: errorMessage(error) }));
    }
  };

  const stores = Object.entries(entry?.stores || {});
  const count = stores.reduce((sum, [, values]) => sum + Object.keys(values).length, 0);

  return (
    <section className="border-b border-line" data-testid={`context-${path.split('/')[1]}`}>
      <div className="flex items-center gap-2 px-3 py-2 bg-surface">
        <h4 className="flex-1 min-w-0 truncate text-xs font-semibold text-fg">{title}</h4>
        <button className="p-1 rounded text-muted hover:bg-sunken hover:text-fg" onClick={() => void load(path)} aria-label={t('contextPanel.refresh', { name: title })} title={t('contextPanel.refresh', { name: title })}>
          <RefreshCw className={`w-3.5 h-3.5 ${entry?.loading ? 'animate-spin' : ''}`} aria-hidden="true" />
        </button>
      </div>
      {entry?.error && <div className="px-3 py-2 text-xs text-danger-text">{entry.error}</div>}
      {entry?.stores && count === 0 && <div className="px-3 py-2 text-xs text-faint">{t('contextPanel.empty')}</div>}
      {stores.map(([store, values]) => {
        const keys = Object.keys(values).sort((a, b) => a.localeCompare(b));
        if (keys.length === 0) return null;
        return (
          <div key={store}>
            {stores.length > 1 && <div className="px-3 pt-2 text-2xs uppercase tracking-wide text-faint">{store}</div>}
            <ul>
              {keys.map((key) => (
                <li key={key} className="group flex items-start gap-2 px-3 py-1.5" data-testid="context-entry">
                  <div className="flex-1 min-w-0">
                    <div className="text-xs text-fg break-all">
                      <span className="font-mono font-medium">{key}</span> <span className="text-2xs text-faint">{values[key].format}</span>
                    </div>
                    <Value value={values[key]} />
                  </div>
                  {allowed && (
                    <button
                      className="p-1 rounded text-faint opacity-0 group-hover:opacity-100 focus:opacity-100 hover:text-danger-text"
                      onClick={() => void remove(store, key)}
                      aria-label={t('contextPanel.delete', { key })}
                      title={t('contextPanel.delete', { key })}
                    >
                      <Trash2 className="w-3.5 h-3.5" aria-hidden="true" />
                    </button>
                  )}
                </li>
              ))}
            </ul>
          </div>
        );
      })}
    </section>
  );
}

/** The Context tab: values of the selected node, the open flow and the global context, per store. */
export function ContextPanel() {
  const { t } = useTranslation();
  const flow = useFlowStore((state) => state.flow);
  const subflow = useFlowStore((state) => state.subflow);
  const selected = useEditorStore((state) => state.selectedNodeIds);
  const node = !subflow && flow && selected.length === 1 ? flow.nodes[selected[0]] : null;

  return (
    <div data-testid="context-panel">
      {node ? (
        <Section key={node.id} flowId={flow?.id} path={`/node/${encodeURIComponent(node.id)}`} title={t('contextPanel.node', { name: node.name || node.type })} />
      ) : (
        subflow && <div className="px-3 py-2 text-xs text-faint border-b border-line">{t('contextPanel.subflow')}</div>
      )}
      {flow && !subflow && <Section key={flow.id} flowId={flow.id} path={`/flow/${encodeURIComponent(flow.id)}`} title={t('contextPanel.flow', { name: flow.name })} />}
      <Section path="/global" title={t('contextPanel.global')} />
    </div>
  );
}
