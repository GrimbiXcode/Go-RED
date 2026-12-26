import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { UserRound } from 'lucide-react';
import { getUser } from '../lib/auth';
import { useAccessStore } from '../lib/access';
import { AREA, rightsText, usersError } from '../lib/users';
import { useFlowStore } from '../store/flowStore';
import { createUser, deleteUser, fetchDashboards, fetchUsers, setFlowArea, updateUser } from '../utils/api';
import type { DashboardSummary, FlowRight, Rights, User, Users } from '../types/generated';
import { inputClass } from './config/types';
import { choiceOf, DashboardRights, rightsOf, useDashboardName, type DashboardChoice } from './DashboardRights';
import { Dialog } from './Dialog';

const primary = 'px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed';
const quiet = 'px-3 py-1.5 border border-line rounded text-xs font-medium text-fg hover:bg-accent-soft';

type Role = 'admin' | 'editor' | 'dashboards';
type Scope = 'none' | 'areas' | 'all';

/** A right for flows as the form holds it: areas stay while another scope is tried. */
interface RightDraft {
  scope: Scope;
  areas: string;
}

const NOTHING: FlowRight = { all: false };
const draftOf = (right: FlowRight = NOTHING): RightDraft => ({ scope: right.all ? 'all' : right.areas?.length ? 'areas' : 'none', areas: (right.areas ?? []).join(', ') });
const areasOf = (text: string) => [...new Set(text.split(/[\s,;]+/).filter(Boolean))];
const rightOf = ({ scope, areas }: RightDraft): FlowRight => (scope === 'all' ? { all: true } : scope === 'areas' ? { all: false, areas: areasOf(areas) } : NOTHING);
const complete = ({ scope, areas }: RightDraft) => scope !== 'areas' || (areasOf(areas).length > 0 && areasOf(areas).every((area) => AREA.test(area)));

function RightField({ label, hint, draft, known, onChange }: { label: string; hint: string; draft: RightDraft; known: string[]; onChange: (draft: RightDraft) => void }) {
  const { t } = useTranslation();
  const chosen = areasOf(draft.areas);
  return (
    <div className="space-y-1.5">
      <label className="flex items-center justify-between gap-3 text-sm text-fg">
        <span>
          {label}
          <span className="block text-xs text-muted">{hint}</span>
        </span>
        <select className={`${inputClass} !w-44 shrink-0`} value={draft.scope} onChange={(event) => onChange({ ...draft, scope: event.target.value as Scope })}>
          <option value="none">{t('users.scope.none')}</option>
          <option value="areas">{t('users.scope.areas')}</option>
          <option value="all">{t('users.scope.all')}</option>
        </select>
      </label>
      {draft.scope === 'areas' && (
        <div>
          <input
            className={`${inputClass} ${draft.areas && !complete(draft) ? 'border-danger' : ''}`}
            value={draft.areas}
            onChange={(event) => onChange({ ...draft, areas: event.target.value })}
            placeholder={t('users.areasPlaceholder')}
            aria-label={t('users.areasOf', { right: label })}
            spellCheck={false}
          />
          <div className="mt-1 flex flex-wrap gap-1">
            {known
              .filter((area) => !chosen.includes(area))
              .map((area) => (
                <button key={area} type="button" className="px-1.5 py-0.5 text-2xs rounded border border-line text-muted hover:text-fg hover:bg-surface" onClick={() => onChange({ ...draft, areas: [...chosen, area].join(', ') })}>
                  + {area}
                </button>
              ))}
          </div>
          {draft.areas && !complete(draft) && <span className="block mt-1 text-xs text-danger">{t('users.areaRule')}</span>}
        </div>
      )}
    </div>
  );
}

interface UserFormProps {
  user: User | null;
  dashboards: DashboardSummary[];
  areas: string[];
  minPassword: number;
  onDirty: (dirty: boolean) => void;
  onSaved: () => void;
  onCancel: () => void;
}

function UserForm({ user, dashboards, areas, minPassword, onDirty, onSaved, onCancel }: UserFormProps) {
  const { t } = useTranslation();
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<Role>(() => (user?.rights.admin ? 'admin' : !user || user.rights.read ? 'editor' : 'dashboards'));
  const [develop, setDevelop] = useState(() => draftOf(user ? user.rights.develop : { all: true }));
  const [deploy, setDeploy] = useState(() => draftOf(user?.rights.deploy));
  const [choice, setChoice] = useState<DashboardChoice>(() => choiceOf(user?.rights.dashboards ?? []));
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  const rights: Rights = {
    admin: role === 'admin',
    read: role === 'editor',
    develop: role === 'editor' ? rightOf(develop) : NOTHING,
    deploy: role === 'editor' ? rightOf(deploy) : NOTHING,
    // Who may open the editor sees every dashboard anyway.
    dashboards: role === 'admin' ? [] : rightsOf(choice, dashboards).filter((d) => role === 'dashboards' || d.operate),
  };
  const state = JSON.stringify([name, password, rights]);
  const [initial] = useState(state);
  const dirty = state !== initial;
  useEffect(() => {
    onDirty(dirty);
    return () => onDirty(false);
  }, [dirty, onDirty]);

  const passwordFine = password === '' ? !!user : [...password].length >= minPassword;
  const rightsFine = role === 'admin' || (role === 'dashboards' ? rights.dashboards.length > 0 : complete(develop) && complete(deploy));
  const ready = (!!user || !!name.trim()) && passwordFine && rightsFine && !busy;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!ready) return;
    setBusy(true);
    setError('');
    try {
      const request = { rights, ...(password && { password }) };
      if (user) await updateUser(user.username, request);
      else await createUser({ ...request, username: name.trim() });
      onSaved();
    } catch (reason) {
      setError(usersError(reason));
      setBusy(false);
    }
  };

  return (
    <form className="p-4 space-y-4" onSubmit={(event) => void submit(event)} data-testid="user-form">
      {user ? (
        <h4 className="text-sm font-semibold text-fg">{user.username}</h4>
      ) : (
        <label className="block text-sm text-fg">
          {t('users.name')}
          <input className={`${inputClass} mt-1`} value={name} onChange={(event) => setName(event.target.value)} autoFocus autoComplete="off" spellCheck={false} maxLength={64} />
        </label>
      )}
      <label className="block text-sm text-fg">
        {t(user ? 'users.newPassword' : 'users.password')}
        <input type="password" className={`${inputClass} mt-1`} value={password} onChange={(event) => setPassword(event.target.value)} autoComplete="new-password" />
        <span className="block mt-1 text-xs text-muted">
          {t('users.passwordHint', { count: minPassword })}
          {user && ` ${t('users.passwordKept')}`}
        </span>
      </label>
      <fieldset className="space-y-1.5">
        <legend className="text-sm text-fg mb-1">{t('users.rights')}</legend>
        {(['admin', 'editor', 'dashboards'] as const).map((value) => (
          <label key={value} className="flex items-baseline gap-2 text-sm text-fg">
            <input type="radio" name="role" className="accent-accent" checked={role === value} onChange={() => setRole(value)} />
            <span>
              {t(`users.role.${value}`)}
              <span className="block text-xs text-muted">{t(`users.roleHint.${value}`)}</span>
            </span>
          </label>
        ))}
      </fieldset>
      {role === 'editor' && (
        <div className="space-y-3">
          <RightField label={t('users.develop')} hint={t('users.developHint')} draft={develop} known={areas} onChange={setDevelop} />
          <RightField label={t('users.deploy')} hint={t('users.deployHint')} draft={deploy} known={areas} onChange={setDeploy} />
        </div>
      )}
      {role !== 'admin' && dashboards.length > 0 && <DashboardRights dashboards={dashboards} choice={choice} onChange={setChoice} seesAll={role === 'editor'} />}
      {user && <p className="text-xs text-muted">{t('users.loginsEnd')}</p>}
      {error && (
        <p className="text-sm text-danger" role="alert">
          {error}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <button type="button" className={quiet} onClick={onCancel}>
          {t('common.cancel')}
        </button>
        <button type="submit" className={primary} disabled={!ready}>
          {t(user ? 'common.save' : 'users.create')}
        </button>
      </div>
    </form>
  );
}

/** The area of one flow; taken over with Enter or when the field is left. */
function AreaField({ flow }: { flow: { id: string; name: string } }) {
  const { t } = useTranslation();
  const area = useAccessStore((state) => state.areas[flow.id] ?? '');
  const [value, setValue] = useState(area);
  const [error, setError] = useState('');
  useEffect(() => setValue(area), [area]);

  const save = async () => {
    const next = value.trim();
    if (next === area) return setValue(area);
    if (next && !AREA.test(next)) return setError(t('users.areaRule'));
    try {
      const { flows } = await setFlowArea(flow.id, next);
      useAccessStore.setState({ areas: flows });
      setError('');
    } catch (reason) {
      setError(usersError(reason));
    }
  };

  return (
    <li className="flex items-center justify-between gap-3 px-3 py-2">
      <span className="min-w-0 truncate text-sm text-fg">{flow.name}</span>
      <span className="w-52 shrink-0">
        <input
          className={`${inputClass} ${error ? 'border-danger' : ''}`}
          list="known-areas"
          value={value}
          onChange={(event) => {
            setValue(event.target.value);
            setError('');
          }}
          onBlur={() => void save()}
          onKeyDown={(event) => {
            if (event.key === 'Enter') void save();
          }}
          placeholder={t('users.noArea')}
          aria-label={t('users.areaOf', { flow: flow.name })}
          spellCheck={false}
          maxLength={64}
        />
        {error && <span className="block mt-1 text-xs text-danger">{error}</span>}
      </span>
    </li>
  );
}

/** Who may log in and do what, and which flows belong to which area. */
export function UsersDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const [data, setData] = useState<Users | null>(null);
  const [dashboards, setDashboards] = useState<DashboardSummary[]>([]);
  const [tab, setTab] = useState<'users' | 'areas'>('users');
  const [editing, setEditing] = useState<User | 'new' | null>(null);
  const [asked, setAsked] = useState<string | null>(null);
  const [error, setError] = useState('');
  const [dirty, setDirty] = useState(false);
  const flows = useFlowStore((state) => state.flows);
  const flowAreas = useAccessStore((state) => state.areas);
  const dashboardName = useDashboardName();
  const me = getUser();

  const load = useCallback(async () => {
    try {
      const [users, all] = await Promise.all([fetchUsers(), fetchDashboards()]);
      setData(users);
      setDashboards(all);
      setError('');
    } catch (reason) {
      setError(usersError(reason));
    }
  }, []);
  useEffect(() => void load(), [load]);

  const areas = useMemo(() => {
    const used = data?.users.flatMap(({ rights }) => [...(rights.develop.areas ?? []), ...(rights.deploy.areas ?? [])]) ?? [];
    return [...new Set([...Object.values(flowAreas), ...used])].sort((a, b) => a.localeCompare(b));
  }, [data, flowAreas]);

  const remove = async (name: string) => {
    if (asked !== name) return setAsked(name);
    setAsked(null);
    try {
      await deleteUser(name);
    } catch (reason) {
      return setError(usersError(reason));
    }
    await load();
  };

  const describe = ({ rights }: User) =>
    [
      ...rightsText(rights),
      ...rights.dashboards.map((d) => `${dashboardName({ id: d.id, name: dashboards.find(({ id }) => id === d.id)?.name })}: ${t(`devices.right.${d.operate ? 'operate' : 'view'}`)}`),
    ].join(' · ');

  const tabClass = (active: boolean) => `px-3 py-2 text-xs border-b-2 ${active ? 'border-accent text-accent-text font-medium' : 'border-transparent text-muted hover:text-fg'}`;

  return (
    <Dialog title={t('users.title')} onClose={onClose} testId="users-dialog" dirty={dirty}>
      {editing && data ? (
        <UserForm
          user={editing === 'new' ? null : editing}
          dashboards={dashboards}
          areas={areas}
          minPassword={data.minPassword}
          onDirty={setDirty}
          onCancel={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            void load();
          }}
        />
      ) : (
        <>
          <div className="flex px-2 border-b border-line" role="tablist">
            {(['users', 'areas'] as const).map((id) => (
              <button key={id} type="button" role="tab" aria-selected={tab === id} className={tabClass(tab === id)} onClick={() => setTab(id)}>
                {t(`users.tab.${id}`)}
              </button>
            ))}
          </div>
          <div className="p-4 space-y-4">
            {error && (
              <p className="text-sm text-danger" role="alert">
                {error}
              </p>
            )}
            {tab === 'users' && data && (
              <>
                {!data.editable && <p className="text-sm text-muted">{t(data.users.length > 0 ? 'users.fixed' : 'users.noLogins')}</p>}
                {data.users.length > 0 && (
                  <ul className="divide-y divide-line border border-line rounded">
                    {data.users.map((user) => (
                      <li key={user.username} className="flex items-center gap-3 px-3 py-2" data-testid="user-entry">
                        <UserRound className="w-4 h-4 text-muted shrink-0" aria-hidden="true" />
                        <div className="flex-1 min-w-0 text-sm text-fg">
                          <div className="font-medium truncate">
                            {user.username}
                            {user.username === me && <span className="font-normal text-muted"> {t('users.you')}</span>}
                          </div>
                          <div className="text-xs text-muted">{describe(user)}</div>
                        </div>
                        {data.editable && (
                          <>
                            <button className={quiet} onClick={() => setEditing(user)} aria-label={t('devices.editName', { name: user.username })}>
                              {t('devices.edit')}
                            </button>
                            <button
                              className={`${quiet} ${asked === user.username ? 'border-danger text-danger' : ''}`}
                              onClick={() => void remove(user.username)}
                              aria-label={asked === user.username ? undefined : t('users.deleteName', { name: user.username })}
                            >
                              {t(asked === user.username ? 'users.deleteSure' : 'users.delete')}
                            </button>
                          </>
                        )}
                      </li>
                    ))}
                  </ul>
                )}
                {data.editable && (
                  <button className={primary} onClick={() => setEditing('new')}>
                    {t('users.add')}
                  </button>
                )}
              </>
            )}
            {tab === 'areas' && (
              <>
                <p className="text-sm text-muted">{t('users.areasHint')}</p>
                {flows.length > 0 && (
                  <ul className="divide-y divide-line border border-line rounded">
                    {flows.map((flow) => (
                      <AreaField key={flow.id} flow={flow} />
                    ))}
                  </ul>
                )}
                <datalist id="known-areas">
                  {areas.map((area) => (
                    <option key={area} value={area} />
                  ))}
                </datalist>
              </>
            )}
          </div>
        </>
      )}
    </Dialog>
  );
}
