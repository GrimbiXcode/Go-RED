import type { FleetServer, RolloutStage, StandbyGroup } from '../types/generated';

/** Whether every word is in the name, the ID or a label (key=value) of the server. */
export function matchesServer(server: FleetServer, query: string): boolean {
  const text = [server.name, server.id, ...Object.entries(server.labels).map(([key, value]) => `${key}=${value}`)].join('\n').toLowerCase();
  return query.toLowerCase().split(/\s+/).every((word) => text.includes(word));
}

/** Reads "1, 10 %": numbers of servers, then percentages, each larger than the one before. Null if it is something else. */
export function parseStages(text: string): RolloutStage[] | null {
  if (!text.trim()) return [];
  const stages: RolloutStage[] = [];
  for (const part of text.split(',')) {
    const match = /^\s*(\d{1,6})\s*(%?)\s*$/.exec(part);
    const value = match ? Number(match[1]) : 0;
    if (!match || value === 0) return null;
    const before = stages[stages.length - 1];
    if (match[2]) {
      if (value > 100 || (before?.percent ?? 0) >= value) return null;
      stages.push({ percent: value });
    } else {
      if (before && (before.percent || (before.count ?? 0) >= value)) return null;
      stages.push({ count: value });
    }
  }
  return stages.length > 10 ? null : stages;
}

/** Names of flows the servers of a standby group do not all run alike. Servers that said nothing yet do not count. */
export function standbyDifferences(group: StandbyGroup, servers: FleetServer[]): string[] {
  const runs = group.servers
    .map((id) => servers.find((server) => server.id === id)?.status)
    .filter((status) => status?.allow.standby)
    .map((status) => new Map(status!.flows.filter((flow) => flow.hash).map((flow) => [flow.id, flow])));
  const names = new Map<string, string>();
  for (const flows of runs) {
    for (const [id, flow] of flows) {
      if (runs.some((other) => other.get(id)?.hash !== flow.hash)) names.set(id, flow.name || id);
    }
  }
  return [...names.values()].sort((a, b) => a.localeCompare(b));
}
