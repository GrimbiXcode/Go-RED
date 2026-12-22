import { authHeaders, authRequired } from '../lib/auth';
import type { Dashboard, DashboardImport, DashboardRequest, LoggedCommand, PointHistory, PointState } from '../types/generated';

/** The requests of the dashboard page besides its live connection (live.ts). */

export class RequestError extends Error {
  constructor(
    readonly status: number,
    message: string
  ) {
    super(message);
  }
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const response = await fetch(path, {
    method,
    headers: { ...(body === undefined ? {} : { 'Content-Type': 'application/json' }), ...authHeaders() },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (response.status === 401) authRequired();
  if (!response.ok) throw new RequestError(response.status, response.statusText);
  return (response.status === 204 ? undefined : await response.json()) as T;
}

const url = (id: string) => `/api/dashboards/${encodeURIComponent(id)}`;

export const fetchDashboard = (id: string) => request<Dashboard>('GET', url(id));
export const fetchPoints = () => request<PointState[]>('GET', '/api/points');
export const publishDashboard = (id: string, body: DashboardRequest) => request<Dashboard>('PUT', url(id), body);
export const createDashboard = (name: string) => request<Dashboard>('POST', '/api/dashboards', { name, revision: 0, sections: [] } satisfies DashboardRequest);
export const deleteDashboard = (id: string) => request<void>('DELETE', url(id));
export const importDashboard = (content: unknown) => request<DashboardImport>('POST', '/api/dashboards/import', content);

/** The history of a point, through a dashboard that shows it or (null) of any point. */
export function fetchHistory(dashboardId: string | null, path: string, hours: number, buckets: number): Promise<PointHistory> {
  const query = `hours=${hours}&buckets=${buckets}`;
  return request<PointHistory>('GET', dashboardId === null ? `/api/point-history/${path.split('/').map(encodeURIComponent).join('/')}?${query}` : `${url(dashboardId)}/history?point=${encodeURIComponent(path)}&${query}`);
}

/** The picture of a point, through a dashboard that shows it or (null) of any point. */
export async function fetchImage(dashboardId: string | null, path: string): Promise<Blob> {
  const response = await fetch(dashboardId === null ? `/api/point-image/${path.split('/').map(encodeURIComponent).join('/')}` : `${url(dashboardId)}/image?point=${encodeURIComponent(path)}`, { headers: authHeaders() });
  if (response.status === 401) authRequired();
  if (!response.ok) throw new RequestError(response.status, response.statusText);
  return response.blob();
}

/** Who operated a point that the dashboard shows. */
export const fetchCommands = (id: string, path: string) => request<LoggedCommand[]>('GET', `${url(id)}/commands?point=${encodeURIComponent(path)}`);

/** Saves the published dashboard and its points as a file. */
export async function downloadDashboard(id: string): Promise<void> {
  const content = await request<unknown>('GET', `${url(id)}/export`);
  const file = URL.createObjectURL(new Blob([JSON.stringify(content, null, 2)], { type: 'application/json' }));
  const link = document.createElement('a');
  link.href = file;
  link.download = `dashboard-${id}.json`;
  link.click();
  setTimeout(() => URL.revokeObjectURL(file), 1000);
}

export const dashboardHref = (id: string) => `/d/${encodeURIComponent(id)}`;

export function openDashboard(id: string): void {
  window.location.assign(dashboardHref(id));
}
