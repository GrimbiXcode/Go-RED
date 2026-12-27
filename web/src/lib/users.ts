import i18n from '../i18n';
import type { FlowRight, Rights } from '../types/generated';
import { errorMessage } from '../utils/errors';

/** What the server accepts as the name of an area. */
export const AREA = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;

const CODES = ['unknown', 'taken', 'lastAdmin', 'fixed', 'oldPassword', 'noRights', 'username', 'password'];

/** Why the server refused a change of the users, in the words of the editor. */
export function usersError(error: unknown): string {
  const code = (error as { code?: unknown } | null)?.code; // ApiError
  return typeof code === 'string' && CODES.includes(code) ? i18n.t(`users.errors.${code}`) : errorMessage(error);
}

const describe = (right: FlowRight) => (right.all ? i18n.t('users.allFlows') : (right.areas ?? []).join(', '));

/** The rights of a user for a list, dashboards aside. */
export function rightsText(rights: Rights): string[] {
  if (rights.admin) return [i18n.t('users.role.admin')];
  const out: string[] = [];
  const [develop, deploy] = [describe(rights.develop), describe(rights.deploy)];
  if (develop) out.push(i18n.t('users.developText', { flows: develop }));
  if (deploy) out.push(i18n.t('users.deployText', { flows: deploy }));
  if (out.length === 0 && rights.read) out.push(i18n.t('users.readText'));
  return out;
}
