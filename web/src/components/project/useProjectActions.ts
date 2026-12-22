import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { projectError, type Resolutions } from '../../lib/project';
import { ApiError } from '../../utils/api';
import { notify } from '../../store/notificationStore';
import { useProjectStore, type Decide, type MergeOffer, type MergeRequest } from '../../store/projectStore';

/** Asked before the project changes to another state: save what is in no version, stop what runs. */
export interface LeaveQuestion {
  title: string;
  changes: number;
  /** The message when none is typed. */
  suggestion: string;
  stops: string[];
  go: (message: string) => void;
}

export interface PendingOffer extends MergeOffer {
  settle: (resolutions: Resolutions | null) => void;
}

/** The operations of the project dialog: their questions, toasts and errors. */
export function useProjectActions() {
  const { t } = useTranslation();
  const [busy, setBusy] = useState(false);
  const [offer, setOffer] = useState<PendingOffer | null>(null);
  const [question, setQuestion] = useState<LeaveQuestion | null>(null);
  const pending = useRef<PendingOffer | null>(null);

  /** The dialog closes: an open question is a no. */
  useEffect(() => () => pending.current?.settle(null), []);

  const decide = useCallback<Decide>(
    (next) =>
      new Promise((resolve) => {
        pending.current = {
          ...next,
          settle: (resolutions) => {
            pending.current = null;
            setBusy(resolutions !== null);
            if (!resolutions) setOffer(null);
            resolve(resolutions);
          },
        };
        setBusy(false);
        setOffer(pending.current);
      }),
    []
  );

  /** Runs an operation; true when it went through. */
  const run = useCallback(
    async (action: () => Promise<unknown>): Promise<boolean> => {
      setBusy(true);
      try {
        await action();
        return true;
      } catch (error) {
        notify('error', t('project.failed', { message: projectError(error) }));
        return false;
      } finally {
        setBusy(false);
        setOffer(null);
      }
    },
    [t]
  );

  /** Runs an operation that needs everything in a version; `target` is the version the drafts become. */
  const leave = useCallback(
    (title: string, target: string | null, action: () => Promise<unknown>) =>
      run(async () => {
        const store = useProjectStore.getState();
        const status = await store.settleDraft();
        const stops = target && target !== status.head ? await store.stoppedBy(target) : [];
        if (status.changes === 0 && stops.length === 0) return action();
        const suggestion = status.changes > 0 ? await store.suggestMessage() : '';
        setQuestion({
          title,
          changes: status.changes,
          suggestion,
          stops,
          go: (message) => {
            setQuestion(null);
            void run(async () => {
              if (status.changes > 0) await store.save(message.trim() || suggestion);
              await action();
            });
          },
        });
      }),
    [run]
  );

  return useMemo(() => {
    const store = useProjectStore.getState;
    return {
      busy,
      offer,
      question,
      dismissQuestion: () => setQuestion(null),
      run,
      sync: (message: string) =>
        run(async () => {
          const result = await store().sync(message, decide);
          if (!result) return;
          const parts = [result.got > 0 && t('project.got', { count: result.got }), result.sent > 0 && t('project.sent', { count: result.sent })].filter(Boolean);
          notify('success', parts.join(', ') || t('project.current'));
        }),
      merge: (title: string, request: MergeRequest) =>
        leave(title, null, async () => {
          const result = await store().merge(request, decide);
          if (result?.version) notify('success', t(`project.done.${request.kind}`, { name: request.name }));
          else if (result) notify('info', t('project.nothing'));
        }),
      switchBranch: (name: string) => {
        const head = store().status?.branches.find((branch) => branch.name === name)?.head ?? null;
        return leave(t('project.switchTo', { name }), head, () => store().switchBranch(name));
      },
      createBranch: (name: string, from?: string) =>
        from && from !== store().status?.head ? leave(t('project.switchTo', { name }), from, () => store().createBranch(name, from)) : run(() => store().createBranch(name)),
      deleteBranch: (name: string) =>
        run(async () => {
          try {
            await store().deleteBranch(name);
          } catch (error) {
            if (!(error instanceof ApiError && error.code === 'unmerged')) throw error;
            if (window.confirm(t('project.confirmDelete', { name }))) await store().deleteBranch(name, true);
          }
        }),
    };
  }, [busy, offer, question, decide, leave, run, t]);
}

export type ProjectActions = ReturnType<typeof useProjectActions>;
