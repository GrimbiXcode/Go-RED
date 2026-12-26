import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight, Loader2 } from 'lucide-react';
import type { ExploreItem, ExploreRequest, ExploreResult, PeerCertificate, Property } from '../../types/generated';
import { withDefaults } from '../../schema/properties';
import { exploreNode, saveFile } from '../../utils/api';
import { errorMessage } from '../../utils/errors';
import { useFlowStore } from '../../store/flowStore';
import { Dialog } from '../Dialog';
import { inputClass } from './types';

const quiet = 'px-3 py-1.5 border border-line rounded text-xs font-medium text-fg hover:bg-accent-soft disabled:opacity-50';
const primary = 'px-3 py-1.5 rounded text-xs font-medium bg-accent text-accent-fg hover:bg-accent-strong disabled:opacity-40';

export interface ExploreDialogProps {
  flowId: string;
  /** The config node that knows the machine. */
  nodeId: string;
  /** Its settings as they are in the form; undefined for the saved ones. */
  config?: Record<string, unknown>;
  property: Property;
  value: unknown;
  /** Missing: there is nothing to take over. */
  onChange?: (value: unknown) => void;
  onClose: () => void;
}

/** Asks once the node itself is saved: it may have been added a moment ago. */
async function ask(flowId: string, nodeId: string, request: ExploreRequest): Promise<ExploreResult> {
  await useFlowStore.getState().flushSave();
  return exploreNode(flowId, nodeId, request);
}

/** What the machine on the other side of a config node has: its certificate, or its values as a tree to pick from. */
export function ExploreDialog(props: ExploreDialogProps) {
  return props.property.explore?.kind === 'peer' ? <PeerDialog {...props} /> : <ItemsDialog {...props} />;
}

function PeerDialog({ flowId, nodeId, config, value, onChange, onClose }: ExploreDialogProps) {
  const { t } = useTranslation();
  const [result, setResult] = useState<ExploreResult | null>(null);
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const settings = useRef(config);

  useEffect(() => {
    let current = true;
    setResult(null);
    setError('');
    ask(flowId, nodeId, { kind: 'peer', config: settings.current }).then(
      (found) => current && setResult(found),
      (problem) => current && setError(errorMessage(problem))
    );
    return () => {
      current = false;
    };
  }, [flowId, nodeId, attempt]);

  const accepted = Array.isArray(value) ? value.map(String).filter((item) => item.trim() !== '') : [];
  const plain = (text: string) => text.replace(/[^0-9a-f]/gi, '').toUpperCase();
  const known = !!result?.peer && accepted.some((item) => plain(item) === plain(result.peer!.sha256));

  return (
    <Dialog
      title={t('explore.peerTitle')}
      onClose={onClose}
      testId="explore-dialog"
      footer={
        <>
          <button type="button" className={quiet} onClick={onClose}>
            {t('common.close')}
          </button>
          {onChange && result?.peer && !known && (
            <button
              type="button"
              className={primary}
              onClick={() => {
                onChange([...accepted, result.peer!.sha256]);
                onClose();
              }}
              data-testid="explore-accept"
            >
              {t('explore.accept')}
            </button>
          )}
        </>
      }
    >
      <div className="p-4 space-y-5 text-sm text-fg">
        <Progress error={error} busy={!result} onRetry={() => setAttempt((n) => n + 1)} />
        {result && (
          <>
            <section className="space-y-2">
              <h4 className="text-xs font-semibold">{t('explore.server')}</h4>
              {result.peer ? <CertificateView certificate={result.peer} testId="explore-peer" /> : <p className="text-xs text-muted">{t('explore.noCertificate')}</p>}
              {result.peer && <p className="text-xs text-muted">{t(known ? 'explore.known' : 'explore.compare')}</p>}
              {!!result.offers?.length && <p className="text-xs text-muted">{t('explore.offers', { list: result.offers.join(', ') })}</p>}
            </section>
            {result.own && (
              <section className="space-y-2">
                <h4 className="text-xs font-semibold">{t('explore.own')}</h4>
                <CertificateView certificate={result.own} testId="explore-own" />
                <p className="text-xs text-muted">{t('explore.ownHint')}</p>
                {result.own.pem && (
                  <div className="flex gap-2">
                    <button type="button" className={quiet} onClick={() => saveCertificate(result.own!.pem!, 'der')}>
                      {t('explore.saveAs', { format: '.der' })}
                    </button>
                    <button type="button" className={quiet} onClick={() => saveCertificate(result.own!.pem!, 'pem')}>
                      {t('explore.saveAs', { format: '.pem' })}
                    </button>
                  </div>
                )}
              </section>
            )}
          </>
        )}
      </div>
    </Dialog>
  );
}

function CertificateView({ certificate, testId }: { certificate: PeerCertificate; testId: string }) {
  const { t, i18n } = useTranslation();
  const day = (time: string) => new Date(time).toLocaleDateString(i18n.language, { dateStyle: 'medium' });
  const over = new Date(certificate.notAfter).getTime() < Date.now();
  const rows: [string, string][] = [
    [t('explore.subject'), certificate.subject],
    ...(certificate.issuer !== certificate.subject ? [[t('explore.issuer'), certificate.issuer] as [string, string]] : []),
    [t('explore.valid'), `${day(certificate.notBefore)} – ${day(certificate.notAfter)}`],
    ['SHA-256', certificate.sha256],
    ['SHA-1', certificate.sha1],
  ];
  return (
    <dl className="rounded border border-line bg-surface p-2 grid grid-cols-[auto,1fr] gap-x-3 gap-y-1 text-xs" data-testid={testId}>
      {rows.map(([label, text]) => (
        <div key={label} className="contents">
          <dt className="text-muted">{label}</dt>
          <dd className={`min-w-0 break-words ${label.startsWith('SHA') ? 'font-mono' : ''}`}>
            {label.startsWith('SHA') ? <Fingerprint text={text} /> : text}
            {label === t('explore.valid') && over && <span className="ml-2 text-danger-text">{t('explore.over')}</span>}
          </dd>
        </div>
      ))}
    </dl>
  );
}

/** Breaks lines between the bytes; copying it gives the text as it is. */
function Fingerprint({ text }: { text: string }) {
  return (
    <>
      {text.split(':').map((byte, index) => (
        <Fragment key={index}>
          {index > 0 && (
            <>
              :<wbr />
            </>
          )}
          {byte}
        </Fragment>
      ))}
    </>
  );
}

function saveCertificate(pem: string, format: 'der' | 'pem'): void {
  if (format === 'pem') {
    saveFile(new Blob([pem], { type: 'application/x-pem-file' }), 'go-red-certificate.pem');
    return;
  }
  const bytes = Uint8Array.from(atob(pem.replace(/-----[^-]+-----|\s/g, '')), (char) => char.charCodeAt(0));
  saveFile(new Blob([bytes], { type: 'application/pkix-cert' }), 'go-red-certificate.der');
}

function Progress({ error, busy, onRetry }: { error: string; busy: boolean; onRetry: () => void }) {
  const { t } = useTranslation();
  if (error) {
    return (
      <div className="space-y-2" role="alert">
        <p className="text-xs text-danger-text break-words" data-testid="explore-error">
          {error}
        </p>
        <button type="button" className={quiet} onClick={onRetry}>
          {t('explore.retry')}
        </button>
      </div>
    );
  }
  if (!busy) return null;
  return (
    <p className="flex items-center gap-2 text-xs text-muted" role="status">
      <Loader2 className="w-3.5 h-3.5 animate-spin" aria-hidden="true" />
      {t('explore.asking')}
    </p>
  );
}

interface Branch {
  items?: ExploreItem[];
  more?: boolean;
  error?: string;
}

/** An item with the names on the way to it. */
interface Picked {
  item: ExploreItem;
  path: string[];
}

function ItemsDialog({ flowId, nodeId, config, property, value, onChange, onClose }: ExploreDialogProps) {
  const { t } = useTranslation();
  const hint = property.explore!;
  const many = property.type === 'array';
  const idKey = hint.id;
  const settings = useRef(config);
  /** What is known, by the ID of the parent; "" is the top. */
  const [branches, setBranches] = useState<Record<string, Branch>>({});
  const [open, setOpen] = useState<Set<string>>(new Set());
  const [picked, setPicked] = useState<Map<string, Picked>>(new Map());
  const [filter, setFilter] = useState('');
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  const load = useCallback(
    async (parent: string) => {
      setBranches((all) => ({ ...all, [parent]: {} }));
      let branch: Branch;
      try {
        const found = await ask(flowId, nodeId, { kind: 'items', parent: parent || undefined, config: settings.current });
        branch = { items: found.items ?? [], more: found.more };
      } catch (problem) {
        branch = { error: errorMessage(problem) };
      }
      if (alive.current) setBranches((all) => ({ ...all, [parent]: branch }));
    },
    [flowId, nodeId]
  );
  useEffect(() => {
    void load('');
  }, [load]);

  const rows = useMemo(() => (many && Array.isArray(value) ? value : []), [many, value]);
  const taken = useMemo(() => new Set(rows.map((row) => (idKey ? String((row as Record<string, unknown>)?.[idKey] ?? '') : String(row)))), [rows, idKey]);

  const toggleOpen = (id: string) => {
    setOpen((now) => {
      const next = new Set(now);
      if (!next.delete(id)) next.add(id);
      return next;
    });
    if (!branches[id] || branches[id].error) void load(id);
  };
  const pick = (item: ExploreItem, path: string[]) => {
    setPicked((now) => {
      const next = new Map(many ? now : []);
      if (many && now.has(item.id)) next.delete(item.id);
      else next.set(item.id, { item, path });
      return next;
    });
  };

  const take = () => {
    const chosen = [...picked.values()];
    if (!many) onChange?.(chosen[0].item.id);
    else if (!idKey) onChange?.([...rows, ...chosen.map(({ item }) => item.id)]);
    else {
      const names = new Set(rows.map((row) => String((row as Record<string, unknown>)?.name ?? '')));
      const added = chosen.map(({ item, path }) => {
        const name = freeName(item.name, path, names);
        names.add(name);
        return { ...(property.items ? withDefaults(property.items, {}) : {}), name, [idKey]: item.id };
      });
      onChange?.([...rows, ...added]);
    }
    onClose();
  };

  const wanted = filter.trim().toLowerCase();
  const matches = (item: ExploreItem): boolean =>
    !wanted || item.name.toLowerCase().includes(wanted) || item.id.toLowerCase().includes(wanted) || (branches[item.id]?.items ?? []).some((child) => child.id !== item.id && open.has(item.id) && matches(child));

  const renderBranch = (parent: string, path: string[], trail: string[]) => {
    const branch = branches[parent];
    if (!branch) return null;
    const indent = { paddingLeft: `${path.length * 16 + 8}px` };
    if (branch.error || !branch.items) {
      return (
        <div className="py-1 pr-2" style={indent}>
          <Progress error={branch.error ?? ''} busy={!branch.error} onRetry={() => void load(parent)} />
        </div>
      );
    }
    const shown = branch.items.filter(matches);
    return (
      <ul role={path.length ? 'group' : 'tree'} aria-label={path.length ? undefined : t('explore.itemsTitle')}>
        {shown.map((item) => {
          const fits = item.kind === hint.kind;
          const expandable = item.kind !== 'method' && !trail.includes(item.id);
          const isOpen = open.has(item.id) && expandable;
          const isTaken = taken.has(item.id);
          return (
            <li key={item.id} role="treeitem" aria-expanded={expandable ? isOpen : undefined} aria-selected={picked.has(item.id)}>
              <div className="flex items-center gap-1.5 py-1 pr-2 text-xs hover:bg-surface" style={indent} data-testid={`explore-item-${item.id}`}>
                {expandable ? (
                  <button type="button" className="text-faint hover:text-fg" onClick={() => toggleOpen(item.id)} aria-label={t(isOpen ? 'explore.collapse' : 'explore.expand', { name: item.name })}>
                    {isOpen ? <ChevronDown className="w-3.5 h-3.5" aria-hidden="true" /> : <ChevronRight className="w-3.5 h-3.5" aria-hidden="true" />}
                  </button>
                ) : (
                  <span className="w-3.5" />
                )}
                <label className={`flex-1 min-w-0 flex items-baseline gap-1.5 ${fits && !isTaken ? 'cursor-pointer' : ''}`} title={item.id}>
                  {fits && (
                    <input
                      type={many ? 'checkbox' : 'radio'}
                      name="explore-pick"
                      className="self-center"
                      checked={isTaken || picked.has(item.id)}
                      disabled={isTaken}
                      onChange={() => pick(item, path)}
                    />
                  )}
                  <span className={`truncate ${fits ? 'text-fg' : 'text-muted'}`}>{item.name}</span>
                  {item.type && <span className="text-2xs font-mono text-faint shrink-0">{item.type}</span>}
                  {item.writable && <span className="text-2xs text-faint shrink-0">{t('explore.writable')}</span>}
                </label>
              </div>
              {isOpen && renderBranch(item.id, [...path, item.name], [...trail, item.id])}
            </li>
          );
        })}
        {shown.length === 0 && (
          <li className="py-1 pr-2 text-xs text-faint" style={indent}>
            {t(branch.items.length ? 'explore.noMatch' : 'explore.empty')}
          </li>
        )}
        {branch.more && (
          <li className="py-1 pr-2 text-xs text-faint" style={indent}>
            {t('explore.more')}
          </li>
        )}
      </ul>
    );
  };

  return (
    <Dialog
      title={t('explore.itemsTitle')}
      onClose={onClose}
      testId="explore-dialog"
      dirty={many && picked.size > 0}
      footer={
        <>
          <button type="button" className={quiet} onClick={onClose}>
            {t('common.cancel')}
          </button>
          <button type="button" className={primary} disabled={picked.size === 0} onClick={take} data-testid="explore-take">
            {many ? t('explore.take', { count: picked.size }) : t('explore.takeOne')}
          </button>
        </>
      }
    >
      <div className="p-4 space-y-2">
        <input type="search" className={inputClass} value={filter} onChange={(event) => setFilter(event.target.value)} placeholder={t('explore.filter')} aria-label={t('explore.filter')} />
        <div className="rounded border border-line min-h-[12rem] max-h-[50vh] overflow-y-auto py-1">{renderBranch('', [], [])}</div>
      </div>
    </Dialog>
  );
}

/** The name of an item, with as many names from its path as it takes to be the only one. */
export function freeName(name: string, path: string[], names: Set<string>): string {
  let candidate = name;
  for (let i = path.length - 1; names.has(candidate) && i >= 0; i--) candidate = `${path[i]}.${candidate}`;
  const base = candidate;
  for (let n = 2; names.has(candidate); n++) candidate = `${base} ${n}`;
  return candidate;
}
