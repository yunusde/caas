import type { EndpointProfile, ProxyInfo } from '../api/types';

export const UNASSIGNED_PROXY_ID = '__unassigned__';

export interface ProxyGroup<T> {
  id: string;
  proxy?: ProxyInfo;
  items: T[];
  services: string[];
  totalWeight: number;
}

export interface ProxyLookup {
  proxyById: Map<string, ProxyInfo>;
  proxiesByService: Map<string, string[]>;
  endpointById: Map<string, EndpointProfile>;
  endpointByRouteKey: Map<string, EndpointProfile>;
}

export function buildProxyLookup(
  proxies: ProxyInfo[],
  endpoints: EndpointProfile[] = [],
): ProxyLookup {
  const proxyById = new Map<string, ProxyInfo>();
  const proxiesByService = new Map<string, string[]>();

  const addServiceProxy = (svc: string | undefined, pid: string) => {
    if (!svc) return;
    const list = proxiesByService.get(svc) ?? [];
    if (!list.includes(pid)) list.push(pid);
    proxiesByService.set(svc, list);
  };

  for (const p of proxies) {
    proxyById.set(p.proxy_id, p);
    addServiceProxy(p.default_service_id, p.proxy_id);
    for (const s of p.service_ids ?? []) addServiceProxy(s, p.proxy_id);
    for (const r of p.routes ?? []) addServiceProxy(r.service_id, p.proxy_id);
  }

  const endpointById = new Map<string, EndpointProfile>();
  const endpointByRouteKey = new Map<string, EndpointProfile>();
  for (const ep of endpoints) {
    endpointById.set(ep.id, ep);
    endpointByRouteKey.set(
      `${ep.service_id}|${ep.method.toUpperCase()}|${ep.route_template}`,
      ep,
    );
  }

  return { proxyById, proxiesByService, endpointById, endpointByRouteKey };
}

export function resolveProxyIdsForTarget(
  lookup: ProxyLookup,
  target: {
    serviceId: string;
    proxyIds?: string[];
    endpointId?: string;
    method?: string;
    routeTemplate?: string;
  },
): string[] {
  if (target.proxyIds && target.proxyIds.length > 0) {
    return target.proxyIds;
  }

  let matchedEp: EndpointProfile | undefined;
  if (target.endpointId) {
    matchedEp = lookup.endpointById.get(target.endpointId);
  }
  if (!matchedEp && target.method && target.routeTemplate) {
    matchedEp = lookup.endpointByRouteKey.get(
      `${target.serviceId}|${target.method.toUpperCase()}|${target.routeTemplate}`,
    );
  }
  if (matchedEp?.proxy_ids && matchedEp.proxy_ids.length > 0) {
    return matchedEp.proxy_ids;
  }

  const inferred = lookup.proxiesByService.get(target.serviceId);
  if (inferred && inferred.length > 0) {
    return inferred;
  }

  return [UNASSIGNED_PROXY_ID];
}

export function groupItemsByProxy<T>(
  items: T[],
  lookup: ProxyLookup,
  getMeta: (item: T) => {
    serviceId: string;
    proxyIds?: string[];
    endpointId?: string;
    method?: string;
    routeTemplate?: string;
    weight?: number;
  },
): ProxyGroup<T>[] {
  const groups = new Map<string, { group: ProxyGroup<T>; serviceSet: Set<string> }>();

  for (const item of items) {
    const meta = getMeta(item);
    const pids = resolveProxyIdsForTarget(lookup, meta);
    for (const pid of pids) {
      let entry = groups.get(pid);
      if (!entry) {
        entry = {
          group: {
            id: pid,
            proxy: pid === UNASSIGNED_PROXY_ID ? undefined : lookup.proxyById.get(pid),
            items: [],
            services: [],
            totalWeight: 0,
          },
          serviceSet: new Set<string>(),
        };
        groups.set(pid, entry);
      }
      entry.group.items.push(item);
      if (meta.serviceId) entry.serviceSet.add(meta.serviceId);
      entry.group.totalWeight += meta.weight ?? 1;
    }
  }

  const result: ProxyGroup<T>[] = [];
  for (const { group, serviceSet } of groups.values()) {
    group.services = Array.from(serviceSet).sort();
    result.push(group);
  }

  return result.sort((a, b) => {
    if (a.id === UNASSIGNED_PROXY_ID) return 1;
    if (b.id === UNASSIGNED_PROXY_ID) return -1;
    const aOnline = a.proxy?.status === 'online' ? 0 : 1;
    const bOnline = b.proxy?.status === 'online' ? 0 : 1;
    if (aOnline !== bOnline) return aOnline - bOnline;
    if (b.totalWeight !== a.totalWeight) return b.totalWeight - a.totalWeight;
    return a.id.localeCompare(b.id);
  });
}
