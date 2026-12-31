import { apiRequest } from "../../lib/api-client";
import type {
  BlacklistStatusResponse,
  BlockedIPItem,
  BlockedIPMutationResponse,
  BlockedIPPageResponse,
  BlockedRegionItem,
  BlockedRegionsListResponse,
  BlockedRegionsMutationResponse,
  RiskCheckConfig,
  RiskCheckConfigResponse,
  RiskCheckResult,
  RiskCheckResultsResponse,
  BlocklistsStatus,
  OpenASNStatus,
  ResidentialASNStatus,
  ResidentialConfig,
  ResidentialPlatformsResponse,
} from "./types";

const basePath = "/api/v1/blocked-ips";
const blacklistStatusPath = "/api/v1/blacklist/status";
const allowedBasePath = "/api/v1/allowed-ips";
const regionsBasePath = "/api/v1/blocked-regions";
const riskCheckBasePath = "/api/v1/risk-check";
const residentialBasePath = "/api/v1/residential-platforms";

export async function getBlacklistStatus(): Promise<BlacklistStatusResponse> {
  return apiRequest<BlacklistStatusResponse>(blacklistStatusPath);
}

export async function setBlacklistStatus(
  patch: { ip_enabled?: boolean; region_enabled?: boolean },
  evictLeases = true,
): Promise<BlacklistStatusResponse> {
  return apiRequest<BlacklistStatusResponse>(blacklistStatusPath, {
    method: "PUT",
    body: {
      ...patch,
      evict_leases: evictLeases,
    },
  });
}

export async function listBlockedIPs(keyword?: string): Promise<BlockedIPItem[]> {
  const query = new URLSearchParams({
    limit: "10000",
    offset: "0",
  });
  const trimmed = keyword?.trim();
  if (trimmed) {
    query.set("keyword", trimmed);
  }
  const data = await apiRequest<BlockedIPPageResponse>(`${basePath}?${query.toString()}`);
  return Array.isArray(data.items) ? data.items : [];
}

export async function addBlockedIPs(
  items: string[],
  evictLeases = true,
): Promise<BlockedIPMutationResponse> {
  return apiRequest<BlockedIPMutationResponse>(basePath, {
    method: "POST",
    body: {
      items,
      evict_leases: evictLeases,
    },
  });
}

export async function replaceBlockedIPs(
  items: string[],
  evictLeases = true,
): Promise<BlockedIPMutationResponse> {
  return apiRequest<BlockedIPMutationResponse>(basePath, {
    method: "PUT",
    body: {
      items,
      evict_leases: evictLeases,
    },
  });
}

export async function deleteBlockedIP(entry: string): Promise<void> {
  await apiRequest<void>(`${basePath}/${encodeURIComponent(entry)}`, {
    method: "DELETE",
  });
}

export async function clearBlockedIPs(): Promise<void> {
  await apiRequest<void>(`${basePath}/actions/clear`, {
    method: "POST",
  });
}

export async function listAllowedIPs(keyword?: string): Promise<BlockedIPItem[]> {
  const query = new URLSearchParams({
    limit: "10000",
    offset: "0",
  });
  const trimmed = keyword?.trim();
  if (trimmed) {
    query.set("keyword", trimmed);
  }
  const data = await apiRequest<BlockedIPPageResponse>(`${allowedBasePath}?${query.toString()}`);
  return Array.isArray(data.items) ? data.items : [];
}

export async function addAllowedIPs(items: string[]): Promise<BlockedIPMutationResponse> {
  return apiRequest<BlockedIPMutationResponse>(allowedBasePath, {
    method: "POST",
    body: { items },
  });
}

export async function deleteAllowedIP(entry: string): Promise<void> {
  await apiRequest<void>(`${allowedBasePath}/${encodeURIComponent(entry)}`, {
    method: "DELETE",
  });
}

export async function clearAllowedIPs(): Promise<void> {
  await apiRequest<void>(`${allowedBasePath}/actions/clear`, {
    method: "POST",
  });
}

export async function listBlockedRegions(): Promise<BlockedRegionItem[]> {
  const data = await apiRequest<BlockedRegionsListResponse>(regionsBasePath);
  return Array.isArray(data.items) ? data.items : [];
}

export async function replaceBlockedRegions(
  regions: string[],
  evictLeases = true,
): Promise<BlockedRegionsMutationResponse> {
  return apiRequest<BlockedRegionsMutationResponse>(regionsBasePath, {
    method: "PUT",
    body: {
      regions,
      evict_leases: evictLeases,
    },
  });
}

export async function getRiskCheckConfig(): Promise<RiskCheckConfigResponse> {
  return apiRequest<RiskCheckConfigResponse>(`${riskCheckBasePath}/config`);
}

export async function updateRiskCheckConfig(
  config: RiskCheckConfig,
): Promise<RiskCheckConfigResponse> {
  return apiRequest<RiskCheckConfigResponse>(`${riskCheckBasePath}/config`, {
    method: "PUT",
    body: config,
  });
}

export async function triggerRiskCheckScan(): Promise<{ started: boolean }> {
  return apiRequest<{ started: boolean }>(`${riskCheckBasePath}/actions/scan-now`, {
    method: "POST",
  });
}

export async function checkRiskIPNow(ip: string): Promise<RiskCheckResult> {
  return apiRequest<RiskCheckResult>(`${riskCheckBasePath}/actions/check-ip`, {
    method: "POST",
    body: { ip },
  });
}

export async function getBlocklistsStatus(): Promise<BlocklistsStatus> {
  return apiRequest<BlocklistsStatus>(`${riskCheckBasePath}/blocklists/status`);
}

export async function refreshBlocklistsNow(): Promise<BlocklistsStatus> {
  return apiRequest<BlocklistsStatus>(`${riskCheckBasePath}/blocklists/actions/update-now`, {
    method: "POST",
  });
}

export async function getOpenASNStatus(): Promise<OpenASNStatus> {
  return apiRequest<OpenASNStatus>(`${riskCheckBasePath}/openasn/status`);
}

export async function refreshOpenASNNow(): Promise<OpenASNStatus> {
  return apiRequest<OpenASNStatus>(`${riskCheckBasePath}/openasn/actions/update-now`, {
    method: "POST",
  });
}

export async function getResidentialASNStatus(): Promise<ResidentialASNStatus> {
  return apiRequest<ResidentialASNStatus>(`${riskCheckBasePath}/residential-asn/status`);
}

export async function refreshResidentialASNNow(): Promise<ResidentialASNStatus> {
  return apiRequest<ResidentialASNStatus>(`${riskCheckBasePath}/residential-asn/actions/update-now`, {
    method: "POST",
  });
}

export async function listRiskCheckResults(highOnly = true): Promise<RiskCheckResult[]> {
  const query = highOnly ? "?high_only=true" : "";
  const data = await apiRequest<RiskCheckResultsResponse>(`${riskCheckBasePath}/results${query}`);
  return Array.isArray(data.items) ? data.items : [];
}

export async function getResidentialPlatformsConfig(): Promise<ResidentialPlatformsResponse> {
  return apiRequest<ResidentialPlatformsResponse>(`${residentialBasePath}/config`);
}

export async function updateResidentialPlatformsConfig(
  config: ResidentialConfig,
): Promise<ResidentialPlatformsResponse> {
  return apiRequest<ResidentialPlatformsResponse>(`${residentialBasePath}/config`, {
    method: "PUT",
    body: config,
  });
}

export async function syncResidentialPlatformsNow(): Promise<ResidentialPlatformsResponse> {
  return apiRequest<ResidentialPlatformsResponse>(`${residentialBasePath}/actions/sync-now`, {
    method: "POST",
  });
}
