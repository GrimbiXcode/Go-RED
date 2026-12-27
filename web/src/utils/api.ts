// API client functions for Go-RED
import type {
  Flow,
  FlowCreateRequest,
  FlowUpdateRequest,
  FlowSummary,
  NodeMetadata,
  DeployResponse,
} from '../types/api';
import type {
  AddTileRequest,
  AreaRequest,
  Areas,
  AuditPage,
  ConfigNode,
  Dashboard,
  DashboardSummary,
  DeployAllResponse,
  ParametersRequest,
  PasswordRequest,
  ParametersResponse,
  DeployedFlow,
  Device,
  DeviceRequest,
  FailedMessage,
  FailedMessages,
  FlowDeploy,
  FlowDeployState,
  FlowMergeRequest,
  FlowMergeResult,
  LibraryEntry,
  LibraryItem,
  LinkTarget,
  ExploreRequest,
  ExploreResult,
  Fleet,
  FleetInvitation,
  HubAccess,
  HubLeft,
  HubLink,
  Standby,
  StandbyGroup,
  StandbyGroups,
  StandbyRequest,
  StandbySwitch,
  HubRequest,
  MoveConfigNodeResponse,
  PointDefinition,
  PointState,
  PointUsage,
  ProjectBranchRequest,
  ProjectContent,
  ProjectMergeRequest,
  ProjectMergeResult,
  ProjectRemoteRequest,
  ProjectStatus,
  ProjectVersion,
  ResendResult,
  RestoreRequest,
  RollbackRequest,
  Rollout,
  RolloutRequest,
  Rollouts,
  SaveVersionRequest,
  ScheduleResponse,
  SearchResponse,
  Subflow,
  SubflowMergeRequest,
  SubflowMergeResult,
  User,
  UserRequest,
  Users,
} from '../types/generated';

import { authHeaders, authRequired } from '../lib/auth';
import { OfflineError } from './errors';

const API_BASE_URL = (import.meta as any).env?.VITE_API_BASE_URL || '/api';
/** The context endpoints are Node-RED's admin API, at the root. */
const CONTEXT_BASE_URL = (import.meta as any).env?.VITE_CONTEXT_BASE_URL || '/context';

/** A failed request; status is the HTTP status (409: the flow changed meanwhile), code the server's name for the reason where it has one. */
export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly code?: string,
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

export interface RequestOptions {
  /** Let the request outlive the page (used to flush a save on unload). */
  keepalive?: boolean;
  baseUrl?: string;
}

async function apiRequest<T, U = undefined>(
  method: 'GET' | 'POST' | 'PUT' | 'DELETE' | 'PATCH',
  endpoint: string,
  data?: U,
  requestOptions: RequestOptions = {}
): Promise<T> {
  const url = `${requestOptions.baseUrl ?? API_BASE_URL}${endpoint}`;
  const options: RequestInit = {
    method,
    headers: {
      'Content-Type': 'application/json',
      ...authHeaders(),
    },
    keepalive: requestOptions.keepalive,
  };
  if (data) {
    options.body = JSON.stringify(data);
  }
  const response = await fetch(url, options).catch(() => {
    throw new OfflineError(); // fetch only rejects without an answer; each browser words that differently
  });
  if (response.status === 401) {
    authRequired();
  }
  if (!response.ok) {
    const errorData = await response.json().catch(() => ({}));
    const detail = errorData.error || errorData.message || response.statusText;
    throw new ApiError(detail ? String(detail) : `Request failed with status ${response.status}`, response.status, typeof errorData.code === 'string' ? errorData.code : undefined);
  }
  if (response.status === 204) {
    return undefined as T;
  }
  return await response.json();
}

export const fetchFlows = async (): Promise<FlowSummary[]> => {
  const response = await apiRequest<FlowSummary[]>('GET', '/flows');
  return response;
};

export const fetchFlow = async (flowId: string): Promise<Flow> => {
  const response = await apiRequest<Flow>('GET', `/flows/${flowId}`);
  if (!response) {
    throw new Error('Flow not found in response');
  }
  return response;
};

export const createFlow = async (flowData: FlowCreateRequest): Promise<Flow> => {
  const response = await apiRequest<Flow, FlowCreateRequest>(
    'POST',
    '/flows',
    flowData
  );
  if (!response) {
    throw new Error('Flow not found in response');
  }
  return response;
};

export const updateFlow = async (
  flowId: string,
  flowData: FlowUpdateRequest,
  options: RequestOptions = {}
): Promise<Flow> => {
  const response = await apiRequest<Flow, FlowUpdateRequest>(
    'PUT',
    `/flows/${flowId}`,
    flowData,
    options
  );
  if (!response) {
    throw new Error('Flow not found in response');
  }
  return response;
};

/** Merges a draft whose save was overtaken with the current one; saves nothing. */
export const mergeFlow = (id: string, body: FlowMergeRequest): Promise<FlowMergeResult> =>
  apiRequest<FlowMergeResult, FlowMergeRequest>('POST', `/flows/${id}/merge`, body);

export const mergeSubflow = (id: string, body: SubflowMergeRequest): Promise<SubflowMergeResult> =>
  apiRequest<SubflowMergeResult, SubflowMergeRequest>('POST', `/subflows/${id}/merge`, body);

export const deleteFlow = async (flowId: string): Promise<void> => {
  await apiRequest<void>('DELETE', `/flows/${flowId}`);
};

/** How a deploy restarts a running flow: every node, or only the modified ones. */
export type DeployMode = 'full' | 'nodes';

/** Deploys a flow; with a revision only while its draft is still that one (409). */
export const deployFlow = async (flowId: string, mode: DeployMode = 'full', revision?: string): Promise<DeployResponse> => {
  const query = new URLSearchParams({ ...(mode === 'nodes' && { mode }), ...(revision && { revision }) }).toString();
  const response = await apiRequest<DeployResponse>('POST', `/flows/${flowId}/deploy${query && `?${query}`}`);
  if (!response) {
    throw new Error('No data in response');
  }
  return response;
};

/** Deploys across flows: every flow meant to run (full), the changed ones (flows) or their modified nodes (nodes). */
export const deployAllFlows = async (mode: 'full' | 'flows' | 'nodes'): Promise<DeployAllResponse> =>
  apiRequest<DeployAllResponse, { mode: string }>('POST', '/deploy', { mode });

export const undeployFlow = async (flowId: string): Promise<DeployResponse> => {
  const response = await apiRequest<DeployResponse>('POST', `/flows/${flowId}/undeploy`);
  if (!response) {
    throw new Error('No data in response');
  }
  return response;
};

export const getNodes = async (): Promise<NodeMetadata[]> => {
  const response = await apiRequest<NodeMetadata[]>('GET', '/nodes');
  return response || [];
};

export const fetchSubflows = async (): Promise<Subflow[]> => (await apiRequest<Subflow[]>('GET', '/subflows')) || [];

export const fetchSubflow = (id: string): Promise<Subflow> => apiRequest<Subflow>('GET', `/subflows/${id}`);

export const createSubflow = (body: Partial<Subflow> & { name: string }): Promise<Subflow> =>
  apiRequest<Subflow, Partial<Subflow>>('POST', '/subflows', body);

/** Replaces a subflow with the editor's working copy. */
export const updateSubflow = (id: string, body: Subflow, options: RequestOptions = {}): Promise<Subflow> =>
  apiRequest<Subflow, Subflow>('PUT', `/subflows/${id}`, body, options);

export const deleteSubflow = async (id: string): Promise<void> => {
  await apiRequest<void>('DELETE', `/subflows/${id}`);
};

/** Link In nodes at the top level of every flow, the targets of links across flows. */
export const fetchLinkTargets = async (): Promise<LinkTarget[]> => (await apiRequest<LinkTarget[]>('GET', '/links')) || [];

/** A context value as Node-RED's admin API encodes it: text plus the type ("number", "array[2]", ...). */
export interface ContextValue {
  msg: string;
  format: string;
}

/** Context values by store and key. */
export type ContextStores = Record<string, Record<string, ContextValue>>;

/** Path of a context: "/global", "/flow/<id>" or "/node/<id>". */
export type ContextPath = string;

export const fetchContext = (path: ContextPath): Promise<ContextStores> => apiRequest<ContextStores>('GET', path, undefined, { baseUrl: CONTEXT_BASE_URL });

export const deleteContextKey = (path: ContextPath, store: string, key: string): Promise<void> =>
  apiRequest<void>('DELETE', `${path}/${encodeURIComponent(key)}?store=${encodeURIComponent(store)}`, undefined, { baseUrl: CONTEXT_BASE_URL });

/** The next times an inject node with these schedule properties fires, or why the schedule is not valid. */
export const fetchSchedule = (config: Record<string, string>): Promise<ScheduleResponse> =>
  apiRequest<ScheduleResponse>('GET', `/nodes/inject/schedule?${new URLSearchParams(config)}`);

/** Nodes of every flow and subflow that match a query (docs/PROTOCOL.md, "Search"). */
export const searchNodes = (query: string): Promise<SearchResponse> => apiRequest<SearchResponse>('GET', `/search?q=${encodeURIComponent(query)}`);

/** Names of the server's secrets that credential fields may refer to. */
export const fetchSecretNames = (): Promise<string[]> => apiRequest<string[]>('GET', '/secrets');
export const fetchConfigNodes = (): Promise<ConfigNode[]> => apiRequest<ConfigNode[]>('GET', '/config-nodes');

/** Makes a config node of a flow belong to all flows, or a shared one to this flow; ApiError 409 when other flows use it. */
export const moveConfigNode = (flowId: string, nodeId: string, toShared: boolean): Promise<MoveConfigNodeResponse> =>
  apiRequest<MoveConfigNodeResponse>(toShared ? 'POST' : 'DELETE', `/flows/${flowId}/nodes/${encodeURIComponent(nodeId)}/shared`);

/** What the other side of a config node has; ApiError 502 with what went wrong on the way there. */
export const exploreNode = (flowId: string, nodeId: string, request: ExploreRequest): Promise<ExploreResult> =>
  apiRequest<ExploreResult, ExploreRequest>('POST', `/flows/${flowId}/nodes/${encodeURIComponent(nodeId)}/explore`, request);

/** The parameters of this server, what uses them and what still runs with old values. Secrets are masked. */
export const fetchParameters = (): Promise<ParametersResponse> => apiRequest<ParametersResponse>('GET', '/parameters');
/** Replaces all of them; ApiError 409 when somebody else saved in between. */
export const saveParameters = (request: ParametersRequest): Promise<ParametersResponse> =>
  apiRequest<ParametersResponse, ParametersRequest>('PUT', '/parameters', request);
/** Restarts the flows that run with old values, as they were deployed. */
export const applyParameters = (): Promise<DeployAllResponse> => apiRequest<DeployAllResponse>('POST', '/parameters/apply');

/** What a running flow was deployed with; ApiError 409 when it does not run. */
export const fetchDeployed = (flowId: string): Promise<DeployedFlow> => apiRequest<DeployedFlow>('GET', `/flows/${flowId}/deployed`);

/** What the deploys of a flow made run, newest first. */
export const fetchDeploys = (flowId: string): Promise<FlowDeploy[]> => apiRequest<FlowDeploy[]>('GET', `/flows/${flowId}/deploys`);
export const fetchDeployState = (flowId: string, deploy: number): Promise<FlowDeployState> => apiRequest<FlowDeployState>('GET', `/flows/${flowId}/deploys/${deploy}`);

/** Makes a flow run again what a deploy made run; edits that never ran only become the draft. */
export const rollbackFlow = (flowId: string, request: RollbackRequest): Promise<DeployResponse> =>
  apiRequest<DeployResponse, RollbackRequest>('POST', `/flows/${flowId}/rollback`, request);

export type LibraryKind = 'flows' | 'functions' | 'templates';

const libraryPath = (kind: LibraryKind, path: string) => `/library/${kind}/${path.split('/').map(encodeURIComponent).join('/')}`;

export const fetchLibrary = (kind: LibraryKind): Promise<LibraryEntry[]> => apiRequest<LibraryEntry[]>('GET', `/library/${kind}`);

export const fetchLibraryItem = (kind: LibraryKind, path: string): Promise<LibraryItem> => apiRequest<LibraryItem>('GET', libraryPath(kind, path));

export const saveLibraryItem = (kind: LibraryKind, path: string, item: LibraryItem): Promise<void> =>
  apiRequest<void, LibraryItem>('PUT', libraryPath(kind, path), item);

export const deleteLibraryItem = (kind: LibraryKind, path: string): Promise<void> => apiRequest<void>('DELETE', libraryPath(kind, path));

const pointPath = (path: string) => `/points/${path.split('/').map(encodeURIComponent).join('/')}`;

/** Every data point with its value (docs/PROTOCOL.md, "Data points and dashboards"). */
export const fetchPoints = (): Promise<PointState[]> => apiRequest<PointState[]>('GET', '/points');

/** A data point; ApiError 404 when nobody has defined or written it. */
export const fetchPoint = (path: string): Promise<PointState> => apiRequest<PointState>('GET', pointPath(path));

/** Defines a new data point; ApiError 409 when it is defined already. */
export const createPoint = (point: PointDefinition): Promise<PointState> => apiRequest<PointState, PointDefinition>('POST', '/points', point);

export const savePoint = (point: PointDefinition): Promise<PointState> => apiRequest<PointState, PointDefinition>('PUT', pointPath(point.path), point);

/** Removes the definition and the last value of a data point. A running node brings it back, without settings. */
export const deletePoint = (path: string): Promise<void> => apiRequest<void>('DELETE', pointPath(path));

/** Which nodes and dashboards use each data point. */
export const fetchPointUsage = (): Promise<PointUsage[]> => apiRequest<PointUsage[]>('GET', '/point-usage');

/** Puts a data point on a dashboard, once. */
export const addTile = (dashboardId: string, tile: AddTileRequest): Promise<Dashboard> =>
  apiRequest<Dashboard, AddTileRequest>('POST', `/dashboards/${encodeURIComponent(dashboardId)}/tiles`, tile);

const failedPath = (flowId: string, message?: string): string => `/flows/${encodeURIComponent(flowId)}/failed${message ? `/${encodeURIComponent(message)}` : ''}`;

/** The failed messages a flow keeps, newest first, older than the one with the ID `before`. */
export const fetchFailed = (flowId: string, before?: string): Promise<FailedMessages> =>
  apiRequest<FailedMessages>('GET', failedPath(flowId) + (before ? `?before=${encodeURIComponent(before)}` : ''));

/** A failed message with its content. */
export const fetchFailedMessage = (flowId: string, id: string): Promise<FailedMessage> => apiRequest<FailedMessage>('GET', failedPath(flowId, id));

/** Sends a failed message to its node again, or all of them. */
export const resendFailed = (flowId: string, id?: string): Promise<ResendResult> => apiRequest<ResendResult>('POST', `${failedPath(flowId, id)}/resend`);

/** Deletes a failed message, or all of them. */
export const deleteFailed = (flowId: string, id?: string): Promise<void> => apiRequest<void>('DELETE', failedPath(flowId, id));

/** Which saved versions: those behind one (`after`), of another branch (`head`), that changed a file. */
export interface VersionFilter {
  after?: string;
  head?: string;
  file?: string;
}

/** Saved versions, newest first. */
export const fetchVersions = (filter: VersionFilter = {}): Promise<ProjectVersion[]> => {
  const query = new URLSearchParams(Object.entries(filter).filter(([, value]) => value)).toString();
  return apiRequest<ProjectVersion[]>('GET', `/project/versions${query ? `?${query}` : ''}`);
};

/** The flows and subflows of a version, or of the current drafts ("current"). */
export const fetchVersion = (version: string): Promise<ProjectContent> => apiRequest<ProjectContent>('GET', `/project/versions/${version}`);

/** Saves a version, of everything or of some files only ("flows/<id>.json", ...). */
export const saveVersion = (message: string, files?: string[]): Promise<ProjectVersion> =>
  apiRequest<ProjectVersion, SaveVersionRequest & { files?: string[] }>('POST', '/project/versions', { message, files });

export const restoreVersion = (request: RestoreRequest): Promise<void> => apiRequest<void, RestoreRequest>('POST', '/project/restore', request);

/** Where the project stands: branch, unsaved changes, remote; ApiError 404 on a server without versions. */
export const fetchProject = (): Promise<ProjectStatus> => apiRequest<ProjectStatus>('GET', '/project');

const branchPath = (name: string) => `/project/branches/${name.split('/').map(encodeURIComponent).join('/')}`;

/** Creates a branch and switches to it. */
export const createBranch = (name: string, from?: string): Promise<ProjectStatus> => apiRequest<ProjectStatus, ProjectBranchRequest>('POST', '/project/branches', { name, from });

export const switchBranch = (name: string): Promise<ProjectStatus> => apiRequest<ProjectStatus, ProjectBranchRequest>('POST', '/project/switch', { name });

/** Deletes a branch; ApiError "unmerged" when that would lose versions, unless forced. */
export const deleteBranch = (name: string, force = false): Promise<ProjectStatus> => apiRequest<ProjectStatus>('DELETE', `${branchPath(name)}${force ? '?force=1' : ''}`);

/** Connects a Git server; it is asked at once, and nothing is stored when that fails. */
export const setRemote = (remote: ProjectRemoteRequest): Promise<ProjectStatus> => apiRequest<ProjectStatus, ProjectRemoteRequest>('PUT', '/project/remote', remote);

export const removeRemote = (): Promise<ProjectStatus> => apiRequest<ProjectStatus>('DELETE', '/project/remote');

export const fetchRemote = (): Promise<ProjectStatus> => apiRequest<ProjectStatus>('POST', '/project/fetch');

export const pushProject = (): Promise<ProjectStatus> => apiRequest<ProjectStatus>('POST', '/project/push');

/** Merges, reverts, picks or resets, or says what that would do. */
export const mergeProject = (request: ProjectMergeRequest): Promise<ProjectMergeResult> => apiRequest<ProjectMergeResult, ProjectMergeRequest>('POST', '/project/merge', request);

export const getWebSocketUrl = (): string => {
  const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  const host = window.location.host;
  return `${protocol}//${host}/ws`;
};

export type ExportFormat = 'go-red' | 'node-red';

// Export a flow by downloading it as a JSON file, in Go-RED's own format or as a Node-RED flows.json.
export const exportFlow = async (flowId: string, format: ExportFormat = 'go-red'): Promise<void> => {
  const query = format === 'node-red' ? '?format=node-red' : '';
  const response = await apiRequest<unknown>('GET', `/flows/${flowId}/export${query}`);
  if (!response) {
    throw new Error('No data in response');
  }

  const dataStr = JSON.stringify(response, null, 2);
  saveFile(new Blob([dataStr], { type: 'application/json' }), format === 'node-red' ? `flow-${flowId}.node-red.json` : `flow-${flowId}.json`);
};

/** Hands the browser a file to save. */
export function saveFile(data: Blob, name: string): void {
  const url = URL.createObjectURL(data);
  const link = document.createElement('a');
  link.href = url;
  link.download = name;
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  URL.revokeObjectURL(url);
}

export interface AuditFilter {
  user?: string;
  kind?: string;
  result?: string;
  from?: string;
  before?: number;
}

const auditQuery = (filter: AuditFilter & { format?: string }) =>
  new URLSearchParams(Object.entries(filter).flatMap(([key, value]) => (value ? [[key, String(value)]] : []))).toString();

/** Who did what, the newest entry first. */
export const fetchAudit = (filter: AuditFilter): Promise<AuditPage> => apiRequest<AuditPage>('GET', `/audit?${auditQuery(filter)}`);

/** Downloads every entry the filter matches as CSV. */
export const exportAudit = async (filter: AuditFilter): Promise<void> => {
  const response = await fetch(`${API_BASE_URL}/audit/export?${auditQuery({ ...filter, format: 'csv' })}`, { headers: authHeaders() }).catch(() => {
    throw new OfflineError();
  });
  if (response.status === 401) authRequired();
  if (!response.ok) throw new ApiError(response.statusText || `Request failed with status ${response.status}`, response.status);
  const data = await response.blob().catch(() => {
    throw new OfflineError(); // broken off: half a log must not look like a whole one
  });
  saveFile(data, `go-red-audit-${new Date().toISOString().slice(0, 10)}.csv`);
};

export interface ImportedFlow {
  flowId: string;
  originalId: string;
  name: string;
}

export interface ImportedSubflow {
  subflowId: string;
  originalId: string;
  name: string;
}

export interface ImportResult {
  format: 'go-red' | 'node-red' | 'openapi';
  /** The first imported flow; empty when the file held only subflows. */
  flowId: string;
  name: string;
  flows: ImportedFlow[];
  subflows: ImportedSubflow[];
  warnings: string[];
  /** The data points that came with a Go-RED flow: defined by the import, and left as they were because they exist with other settings. */
  points?: { created: string[]; kept: string[] };
  /** The config nodes for all flows in the file: added, and left as they were because they are here already. */
  shared?: { created: string[]; kept: string[] };
  message: string;
}

/** Node-RED's flows_cred.json and the credentialSecret that decrypts it, imported with a Node-RED export. */
export const fetchDashboards = (): Promise<DashboardSummary[]> => apiRequest<DashboardSummary[]>('GET', '/dashboards');

/** The paired devices; 404 on a server without logins. */
export const fetchDevices = (): Promise<Device[]> => apiRequest<Device[]>('GET', '/devices');
/** Approves the device that shows the code. */
export const approveDevice = (request: DeviceRequest): Promise<Device> => apiRequest<Device, DeviceRequest>('POST', '/devices', request);
export const updateDevice = (id: string, request: DeviceRequest): Promise<Device> => apiRequest<Device, DeviceRequest>('PUT', `/devices/${encodeURIComponent(id)}`, request);
export const revokeDevice = (id: string): Promise<void> => apiRequest<void>('DELETE', `/devices/${encodeURIComponent(id)}`);

/** The servers this one is the hub of. */
export const fetchFleet = (): Promise<Fleet> => apiRequest<Fleet>('GET', '/fleet');
/** A code with which one server can join this one. */
export const inviteServer = (): Promise<FleetInvitation> => apiRequest<FleetInvitation>('POST', '/fleet/invitations');
export const removeServer = (id: string): Promise<void> => apiRequest<void>('DELETE', `/fleet/servers/${encodeURIComponent(id)}`);
/** Flows on their way to the servers of the fleet, newest first. */
export const fetchRollouts = (): Promise<Rollouts> => apiRequest<Rollouts>('GET', '/fleet/rollouts');
export const createRollout = (request: RolloutRequest): Promise<Rollout> => apiRequest<Rollout, RolloutRequest>('POST', '/fleet/rollouts', request);
/** Does one of the actions of the rollout. */
export const rolloutAction = (id: string, action: string): Promise<Rollout> => apiRequest<Rollout>('POST', `/fleet/rollouts/${encodeURIComponent(id)}/${action}`);
/** The hub of this server. */
export const fetchHub = (): Promise<HubLink> => apiRequest<HubLink>('GET', '/hub');
export const joinHub = (request: HubRequest): Promise<HubLink> => apiRequest<HubLink, HubRequest>('PUT', '/hub', request);
/** Decides what the hub of this server may do here. A server only leaves its standby group `alone`: it runs its flows from then on, whatever the others do. */
export const changeHubAccess = (access: HubAccess, alone = false): Promise<HubLink> => apiRequest<HubLink, HubAccess>('PUT', `/hub/access${alone ? '?alone=true' : ''}`, access);
export const leaveHub = (alone = false): Promise<HubLeft> => apiRequest<HubLeft>('DELETE', `/hub${alone ? '?alone=true' : ''}`);
/** Whether this server runs its flows. */
export const fetchStandby = (): Promise<Standby> => apiRequest<Standby>('GET', '/standby');
/** Servers of the fleet of which one runs its flows. */
export const fetchStandbyGroups = (): Promise<StandbyGroups> => apiRequest<StandbyGroups>('GET', '/fleet/standby');
export const createStandbyGroup = (request: StandbyRequest): Promise<StandbyGroup> => apiRequest<StandbyGroup, StandbyRequest>('POST', '/fleet/standby', request);
/** Lets another server of the group run the flows. */
export const switchStandby = (id: string, server: string): Promise<StandbyGroup> => apiRequest<StandbyGroup, StandbySwitch>('POST', `/fleet/standby/${encodeURIComponent(id)}/active`, { server });
export const deleteStandbyGroup = (id: string): Promise<void> => apiRequest<void>('DELETE', `/fleet/standby/${encodeURIComponent(id)}`);

export const fetchUsers = (): Promise<Users> => apiRequest<Users>('GET', '/users');
export const createUser = (request: UserRequest): Promise<User> => apiRequest<User, UserRequest>('POST', '/users', request);
export const updateUser = (name: string, request: UserRequest): Promise<User> => apiRequest<User, UserRequest>('PUT', `/users/${encodeURIComponent(name)}`, request);
export const deleteUser = (name: string): Promise<void> => apiRequest<void>('DELETE', `/users/${encodeURIComponent(name)}`);
/** Changes the password of the login itself. */
export const changePassword = (request: PasswordRequest): Promise<void> => apiRequest<void, PasswordRequest>('POST', '/me/password', request);
/** Moves a flow to another area, "" for none. */
export const setFlowArea = (flowId: string, area: string): Promise<Areas> => apiRequest<Areas, AreaRequest>('PUT', `/areas/${encodeURIComponent(flowId)}`, { area });

export interface ImportCredentials {
  file: File;
  secret: string;
}

// Import a flow file: a Go-RED flow object or a Node-RED export array (one flow per tab),
// optionally with Node-RED's credentials file.
export const importFlow = async (file: File, credentials?: ImportCredentials): Promise<ImportResult> => {
  const content = await file.text();
  let data: unknown;
  try {
    data = JSON.parse(content);
  } catch {
    data = content; // YAML, which the server reads
  }
  if (credentials && Array.isArray(data)) {
    const creds: unknown = JSON.parse(await credentials.file.text());
    data = { flows: data, credentials: creds, credentialSecret: credentials.secret || undefined };
  }

  const response = await apiRequest<ImportResult, unknown>('POST', '/flows/import', data);
  if (!response) {
    throw new Error('No data in response');
  }
  return {
    format: response.format || 'go-red',
    flowId: response.flowId || '',
    name: response.name || '',
    flows: response.flows || (response.flowId ? [{ flowId: response.flowId, originalId: '', name: response.name }] : []),
    subflows: response.subflows || [],
    warnings: response.warnings || [],
    points: response.points,
    shared: response.shared,
    message: response.message,
  };
};
