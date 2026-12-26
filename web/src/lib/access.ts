import { create } from 'zustand';
import type { Access, Areas, FlowRight } from '../types/generated';
import { authHeaders, authRequired } from './auth';
import { HOME_DASHBOARD } from './points';

interface AccessState {
  /** The last answer of the server about this login; until there is one nothing is hidden. */
  access: Access | null;
  /** The area of each flow that is in one. */
  areas: Record<string, string>;
}

export const useAccessStore = create<AccessState>(() => ({ access: null, areas: {} }));

const covers = (right: FlowRight | undefined, area: string | undefined) => !!right && (right.all || (!!area && !!right.areas?.includes(area)));

/** May the login change the draft of a flow? Without a flow: what all flows share. */
export const mayDevelop = ({ access, areas }: AccessState, flowId = ''): boolean => !access || access.edit || covers(access.develop, areas[flowId]);

/** May it decide what of a flow runs? Without a flow: of all of them. */
export const mayDeploy = ({ access, areas }: AccessState, flowId = ''): boolean => !access || access.edit || covers(access.deploy, areas[flowId]);

/** May it change what acts at once, such as points and dashboards? */
export const mayPublish = (state: AccessState): boolean => mayDevelop(state) && mayDeploy(state);

/** May it change any flow at all? */
export const mayDevelopSome = ({ access }: AccessState): boolean => !access || access.edit || !!access.develop?.all || !!access.develop?.areas?.length;

export const isAdministrator = ({ access }: AccessState): boolean => !access || access.edit;

/** The area of theirs a new flow goes to: that of `beside` or the first; undefined for those who may change all flows. */
export function areaForNew(beside: string | null): string | undefined {
  const { access, areas } = useAccessStore.getState();
  const right = access?.develop;
  if (!access || access.edit || !right || right.all) return undefined;
  const area = beside ? areas[beside] : undefined;
  return area && right.areas?.includes(area) ? area : right.areas?.[0];
}

/** Whether what the login may do depends on the areas of the flows. */
export const limitedToAreas = ({ access }: AccessState): boolean => !!access && !access.edit && !!(access.develop?.areas?.length || access.deploy?.areas?.length);

/** Which area each flow is in. */
export async function loadAreas(): Promise<void> {
  try {
    const response = await fetch('/api/areas', { headers: authHeaders() });
    if (!response.ok) return;
    const { flows } = (await response.json()) as Areas;
    if (flows && typeof flows === 'object') useAccessStore.setState({ areas: flows });
  } catch {
    // The next connection asks again.
  }
}

/** What the login may do. Only the server decides; pages use this to hide what would be refused. */
export async function fetchAccess(): Promise<Access | null> {
  try {
    const response = await fetch('/api/me', { headers: authHeaders() });
    if (response.status === 401) authRequired();
    if (!response.ok) return null;
    const access = (await response.json()) as Access;
    if (!Array.isArray(access?.dashboards)) return null;
    useAccessStore.setState({ access });
    return access;
  } catch {
    return null;
  }
}

/** Sends somebody who may only see dashboards from the editor to the first of them. */
export async function leaveEditorIfClosed(go: (url: string) => void = (url) => window.location.replace(url)): Promise<void> {
  const access = await fetchAccess();
  if (access?.editor) return loadAreas();
  if (!access) return;
  if (access.anonymous) return authRequired();
  go(`/d/${encodeURIComponent(access.dashboards[0]?.id ?? HOME_DASHBOARD)}`);
}
