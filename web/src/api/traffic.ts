import type {
  GatewayTrafficResponse,
  HostTrafficResponse,
  HostTrafficSettings,
  NodeTrafficResponse,
  NodeTrafficSeriesResponse,
  TrafficLiveResponse,
  UsageRange,
} from './types'
import { http } from './http'

/**
 * v0.16 流量统计. Every GET is background data shown inline, so it never raises the global
 * error toast (`silent`); a failed request leaves the last value on screen.
 */
export const trafficApi = {
  /** HTTP fallback of the live `gateway` + `nodes` topics; fast renews the 2 s poll lease */
  live: (o?: { fast?: boolean }) => http.get<TrafficLiveResponse>(o?.fast ? '/traffic/live?fast=1' : '/traffic/live', { silent: true }),
  gateway: (range: UsageRange) => http.get<GatewayTrafficResponse>(`/traffic/gateway?range=${range}`, { silent: true }),
  nodes: (range: UsageRange) => http.get<NodeTrafficResponse>(`/traffic/nodes?range=${range}`, { silent: true }),
  nodeSeries: (ref: string, range: UsageRange) =>
    http.get<NodeTrafficSeriesResponse>(`/traffic/nodes/series?ref=${encodeURIComponent(ref)}&range=${range}`, { silent: true }),
  host: (range?: UsageRange) => http.get<HostTrafficResponse>(range ? `/traffic/host?range=${range}` : '/traffic/host', { silent: true }),
  hostSettings: () => http.get<HostTrafficSettings>('/traffic/host/settings', { silent: true }),
  saveHostSettings: (s: HostTrafficSettings) => http.put<HostTrafficSettings>('/traffic/host/settings', s),
}
