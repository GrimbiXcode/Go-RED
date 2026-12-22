import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { searchNodes } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import type { NodeContainer, SearchResponse } from '../types/generated';
import { inputClass } from './config/types';
import { Dialog } from './Dialog';

export interface SearchDialogProps {
  initialQuery: string;
  onClose: () => void;
  onPick: (container: NodeContainer, nodeId: string) => void;
}

/** Finds nodes in every flow and subflow; picking one shows it on the canvas. */
export function SearchDialog({ initialQuery, onClose, onPick }: SearchDialogProps) {
  const { t } = useTranslation();
  const [query, setQuery] = useState(initialQuery);
  const [result, setResult] = useState<SearchResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [active, setActive] = useState(0);
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const flushSave = useFlowStore((state) => state.flushSave);

  useEffect(() => {
    if (query.trim() === '') {
      setResult(null);
      setError(null);
      return;
    }
    let current = true;
    const timer = setTimeout(async () => {
      try {
        // The server searches what is saved.
        await flushSave();
        const found = await searchNodes(query.trim());
        if (!current) return;
        setResult(found);
        setActive(0);
        setError(null);
      } catch (reason) {
        if (current) setError(errorMessage(reason));
      }
    }, 200);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [query, flushSave]);

  const hits = result?.hits || [];
  const onKeyDown = (event: React.KeyboardEvent) => {
    if (hits.length === 0) return;
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      setActive((index) => (index + (event.key === 'ArrowDown' ? 1 : hits.length - 1)) % hits.length);
    } else if (event.key === 'Enter') {
      event.preventDefault();
      onPick(hits[active].container, hits[active].nodeId);
    }
  };

  return (
    <Dialog title={t('search.title')} onClose={onClose} testId="search-dialog">
      <div className="p-3 border-b border-line">
        <input
          type="search"
          autoFocus
          className={inputClass}
          value={query}
          maxLength={200}
          onChange={(event) => setQuery(event.target.value)}
          onKeyDown={onKeyDown}
          placeholder={t('search.placeholder')}
          aria-label={t('search.title')}
          data-testid="search-input"
        />
        {(query.trim() === '' || result?.hits.length === 0) && <div className="mt-1.5 text-2xs text-faint">{t('search.hint')}</div>}
      </div>
      {error && <div className="px-4 py-3 text-xs text-danger-text">{error}</div>}
      {result && hits.length === 0 && !error && <div className="px-4 py-3 text-xs text-muted">{t('search.none')}</div>}
      <ul>
        {hits.map((hit, index) => {
          const typeName = nodeTypes.find((type) => type.type === hit.type)?.name || hit.type;
          return (
            <li key={`${hit.container.kind}:${hit.container.id}:${hit.nodeId}`}>
              <button
                className={`w-full text-left px-4 py-2 border-b border-line hover:bg-accent-soft ${index === active ? 'bg-accent-soft' : ''}`}
                onClick={() => onPick(hit.container, hit.nodeId)}
                data-testid="search-hit"
              >
                <div className="flex items-baseline gap-2">
                  <span className={`text-sm truncate ${hit.disabled ? 'text-faint line-through' : 'text-fg'}`}>{hit.name || typeName}</span>
                  <span className="text-2xs text-faint shrink-0">{typeName}</span>
                  <span className="ml-auto text-2xs text-muted truncate">
                    {hit.container.kind === 'subflow' ? t('search.inSubflow', { name: hit.container.name }) : hit.container.name}
                  </span>
                </div>
                {hit.property && (
                  <div className="text-2xs text-muted font-mono truncate">
                    {hit.property}: {hit.value}
                  </div>
                )}
              </button>
            </li>
          );
        })}
      </ul>
      {result?.more && <div className="px-4 py-2 text-2xs text-muted">{t('search.more', { count: hits.length })}</div>}
    </Dialog>
  );
}
