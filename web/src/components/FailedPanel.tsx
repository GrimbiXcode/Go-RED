import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight, Repeat, Trash2 } from 'lucide-react';
import { useFailedStore } from '../store/failedStore';
import { useEditable, useFlowStore } from '../store/flowStore';
import { mayDeploy, useAccessStore } from '../lib/access';
import { notify } from '../store/notificationStore';
import { useRuntimeStore } from '../store/runtimeStore';
import { ApiError } from '../utils/api';
import { errorMessage } from '../utils/errors';
import type { FailedMessage, NodeContainer } from '../types/generated';
import { JsonTree } from './JsonTree';

export interface FailedPanelProps {
  /** Opens a node in its edit tray. */
  onOpen: (container: NodeContainer, nodeId: string) => void;
}

const iconButton = 'p-1 rounded text-muted hover:bg-sunken hover:text-fg disabled:opacity-40';
const textButton = 'px-2 py-1 text-xs rounded border border-line text-fg hover:bg-surface disabled:opacity-40';

interface EntryProps {
  flowId: string;
  message: FailedMessage;
  onOpenNode: () => void;
  /** The login may send it again or delete it. */
  allowed: boolean;
  onResend: () => void;
  onDelete: () => void;
}

function Entry({ flowId, message, onOpenNode, allowed, onResend, onDelete }: EntryProps) {
  const { t, i18n } = useTranslation();
  const [open, setOpen] = useState(false);
  const [content, setContent] = useState<Record<string, unknown> | null>(null);
  const name = message.nodeName || message.nodeType || message.nodeId;

  const toggle = async () => {
    setOpen(!open);
    if (open || content) return;
    try {
      setContent((await useFailedStore.getState().read(flowId, message.id)).msg || {});
    } catch (error) {
      setOpen(false);
      notify('error', t('failed.actionFailed', { message: errorMessage(error) }));
    }
  };

  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <li className="px-2 py-1.5 bg-panel rounded-md border border-line border-l-4 border-l-danger" data-testid="failed-message">
      <div className="flex items-start gap-1">
        <div className="flex-1 min-w-0 flex items-center gap-1.5 flex-wrap text-2xs text-muted">
          <span className="font-mono">{new Date(message.at).toLocaleString(i18n.language, { dateStyle: 'short', timeStyle: 'medium' })}</span>
          <button className="font-medium text-fg hover:underline break-all text-left" onClick={onOpenNode} title={t('failed.openNode', { name })}>
            {name}
          </button>
          {message.topic && <span className="px-1 rounded bg-sunken text-muted break-all">{message.topic}</span>}
          {message.underWay && <span className="px-1 rounded bg-accent-soft text-accent-text">{t('failed.underWay')}</span>}
        </div>
        <button className={iconButton} onClick={onResend} disabled={message.underWay || !allowed} aria-label={t('failed.resend')} title={t('failed.resend')}>
          <Repeat className="w-3.5 h-3.5" aria-hidden="true" />
        </button>
        <button className={iconButton} onClick={onDelete} disabled={message.underWay || !allowed} aria-label={t('failed.delete')} title={t('failed.delete')}>
          <Trash2 className="w-3.5 h-3.5" aria-hidden="true" />
        </button>
      </div>
      <div className="mt-1 text-xs text-danger-text break-words" data-testid="failed-error">
        {message.error}
      </div>
      {!!message.resent && <div className="text-2xs text-faint">{t('failed.resent', { count: message.resent })}</div>}
      <button className="mt-1 w-full flex items-start gap-1 text-left text-2xs text-muted hover:text-fg" onClick={() => void toggle()} aria-expanded={open} aria-label={t(open ? 'failed.hide' : 'failed.show')}>
        <Chevron className="w-3 h-3 mt-0.5 shrink-0" aria-hidden="true" />
        <span className="font-mono break-all line-clamp-2">{message.preview || t('failed.show')}</span>
      </button>
      {open && content && (
        <div className="mt-1" data-testid="failed-content">
          <JsonTree value={content} />
          {message.leftOut && <div className="mt-1 text-2xs text-warn-text">{t('failed.leftOut', { names: message.leftOut.map((key) => `msg.${key}`).join(', ') })}</div>}
        </div>
      )}
    </li>
  );
}

/**
 * The Failed messages tab: what nodes of the open flow failed on and the
 * server keeps, to look at, send again or delete. The server says when
 * something changed (flow:failed); then the list is read again.
 */
export function FailedPanel({ onOpen }: FailedPanelProps) {
  const { t } = useTranslation();
  const isSubflow = useFlowStore((state) => state.subflow !== null);
  const flowId = useFlowStore((state) => state.flow?.id);
  const flowName = useFlowStore((state) => state.flow?.name);
  const keep = useFlowStore((state) => state.flow?.config?.keepFailed);
  const updateFlowConfig = useFlowStore((state) => state.updateFlowConfig);
  const change = useRuntimeStore((state) => (flowId ? state.failed[flowId] : undefined));

  const allowed = useAccessStore((state) => mayDeploy(state, flowId));
  const editable = useEditable();

  const [messages, setMessages] = useState<FailedMessage[] | null>(null);
  const [total, setTotal] = useState(0);
  const [error, setError] = useState('');
  const [switchedOn, setSwitchedOn] = useState(false);
  // Answers can overtake each other; only the last question counts.
  const asked = useRef(0);

  const load = useCallback(
    async (before?: string) => {
      if (!flowId || isSubflow) return;
      const mine = ++asked.current;
      try {
        const page = await useFailedStore.getState().list(flowId, before);
        if (mine !== asked.current) return;
        setMessages((shown) => (before && shown ? [...shown, ...page.messages] : page.messages));
        setTotal(page.total);
        setError('');
      } catch (reason) {
        if (mine === asked.current) setError(errorMessage(reason));
      }
    },
    [flowId, isSubflow]
  );

  useEffect(() => {
    setMessages(null);
    setSwitchedOn(false);
  }, [flowId]);
  useEffect(() => {
    void load();
  }, [load, change]);

  if (!flowId || isSubflow) return <div className="px-3 py-2 text-xs text-faint">{t('failed.noFlow')}</div>;

  const run = async (action: () => Promise<unknown>) => {
    try {
      await action();
    } catch (reason) {
      const status = reason instanceof ApiError ? reason.status : 0;
      const known = status === 409 && /not deployed/.test(errorMessage(reason)) ? 'failed.notRunning' : status === 404 && /node not found/.test(errorMessage(reason)) ? 'failed.nodeGone' : '';
      notify('error', known ? t(known) : t('failed.actionFailed', { message: errorMessage(reason) }));
    }
    await load();
  };
  const resend = (id?: string) =>
    run(async () => {
      const result = await useFailedStore.getState().resend(flowId, id);
      if (!id && result.sent > 0) notify('info', t('failed.sent', { count: result.sent }));
      if (result.left > 0) notify('warning', t('failed.left', { count: result.left }));
    });
  const remove = (id?: string) => {
    if (window.confirm(t(id ? 'failed.confirmDelete' : 'failed.confirmDeleteAll'))) void run(() => useFailedStore.getState().remove(flowId, id));
  };

  return (
    <div className="h-full flex flex-col" data-testid="failed-panel">
      <h3 className="px-3 py-2 border-b border-line font-semibold text-sm text-fg">{t('failed.title')}</h3>
      {!keep && (
        <div className="px-3 py-2 border-b border-line text-xs text-muted space-y-2">
          <p>{t('failed.off')}</p>
          <button
            className={textButton}
            disabled={!editable}
            onClick={() => {
              updateFlowConfig({ keepFailed: 'unhandled' });
              setSwitchedOn(true);
            }}
          >
            {t('failed.switchOn')}
          </button>
        </div>
      )}
      {keep && switchedOn && <p className="px-3 py-2 border-b border-line text-xs text-muted">{t('failed.deployFirst')}</p>}
      {error && <div className="px-3 py-2 text-xs text-danger-text">{t('failed.loadFailed', { message: error })}</div>}
      {total > 0 && (
        <div className="flex items-center gap-2 px-3 py-2 border-b border-line">
          <span className="flex-1 text-xs text-muted" data-testid="failed-count">
            {t('failed.count', { count: total })}
          </span>
          <button className={textButton} disabled={!allowed} onClick={() => void resend()}>
            {t('failed.resendAll')}
          </button>
          <button className={textButton} disabled={!allowed} onClick={() => remove()}>
            {t('failed.deleteAll')}
          </button>
        </div>
      )}
      {messages?.length === 0 && keep && !error && <div className="px-3 py-2 text-xs text-faint">{t('failed.empty')}</div>}
      <ul className="flex-1 overflow-y-auto p-2 space-y-1.5">
        {(messages || []).map((message) => (
          <Entry
            key={message.id}
            flowId={flowId}
            message={message}
            onOpenNode={() => onOpen({ kind: 'flow', id: flowId, name: flowName || '' }, message.nodeId.split('/')[0])}
            allowed={allowed}
            onResend={() => void resend(message.id)}
            onDelete={() => remove(message.id)}
          />
        ))}
        {messages && messages.length > 0 && messages.length < total && (
          <li>
            <button className={`${textButton} w-full`} onClick={() => void load(messages[messages.length - 1].id)}>
              {t('failed.more')}
            </button>
          </li>
        )}
      </ul>
    </div>
  );
}
