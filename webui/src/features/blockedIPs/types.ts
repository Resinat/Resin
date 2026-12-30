export type BlacklistStatusResponse = {
  ip_enabled: boolean;
  region_enabled: boolean;
  evicted_leases?: number;
};

export type BlockedIPItem = {
  entry: string;
  is_cidr: boolean;
  region?: string;
  matched_node_count: number;
};

export type BlockedIPPageResponse = {
  items: BlockedIPItem[];
  total: number;
  limit: number;
  offset: number;
};

export type BlockedIPMutationResponse = {
  added?: string[];
  total: number;
  evicted_leases: number;
};

export type BlockedRegionItem = {
  region: string;
  matched_node_count: number;
};

export type BlockedRegionsListResponse = {
  items: BlockedRegionItem[];
  total: number;
};

export type BlockedRegionsMutationResponse = {
  regions: string[];
  total: number;
  evicted_leases: number;
};

export type RiskProviderMeta = {
  id: string;
  name: string;
  description: string;
  requires_api_key: boolean;
  supports_api_key: boolean;
};

export type RiskCheckConfig = {
  enabled: boolean;
  provider: string;
  api_key: string;
  proxycheck_api_key: string;
  ipapi_api_key: string;
  abuseipdb_api_key: string;
  threshold: number;
  auto_block: boolean;
  evict_leases: boolean;
  proxy_on_rate_limit: boolean;
  proxy_platform_id: string;
  scan_interval_minutes: number;
  cache_ttl_hours: number;
  max_cache_entries: number;
  ip_lookup_site: string;
  ip_lookup_custom_url: string;
};

export type RiskCheckStatus = {
  running: boolean;
  current_total: number;
  current_done: number;
  current_remaining: number;
  current_ip?: string;
  last_scan_at: string;
  last_scan_checked: number;
  last_scan_blocked: number;
  last_error?: string;
  cached_count: number;
  high_risk_count: number;
};

export type RiskCheckConfigResponse = {
  config: RiskCheckConfig;
  status: RiskCheckStatus;
  providers: RiskProviderMeta[];
};

export type RiskCheckResult = {
  ip: string;
  score: number;
  risk_level: string;
  provider: string;
  sources?: string[];
  is_proxy: boolean;
  ip_type?: string;
  country_code?: string;
  tags?: string[];
  blacklists?: string[];
  subscriptions?: string[];
  auto_blocked: boolean;
  checked_at: string;
};

export type RiskCheckResultsResponse = {
  items: RiskCheckResult[];
  total: number;
};

export type BlocklistFeedStatus = {
  name: string;
  url: string;
  ips: number;
  cidrs: number;
  loaded: boolean;
  error?: string;
};

export type BlocklistsStatus = {
  loaded: boolean;
  loaded_feeds: number;
  total_feeds: number;
  ip_count: number;
  cidr_count: number;
  refreshed_at: string;
  next_scheduled_update: string;
  feeds: BlocklistFeedStatus[];
};

export type OpenASNStatus = {
  loaded: boolean;
  file_size_bytes: number;
  db_mtime: string;
  next_scheduled_update: string;
  last_error?: string;
};

export type ResidentialASNStatus = {
  loaded: boolean;
  country_count: number;
  asn_count: number;
  source: string;
  refreshed_at: string;
  next_scheduled_update: string;
  last_error?: string;
};

export type ResidentialConfig = {
  enabled: boolean;
  suffix: string;
  include_mobile: boolean;
  max_risk_score: number;
  exclude_proxy: boolean;
  extra_regions: string[];
};

export type ResidentialPlatformItem = {
  id: string;
  name: string;
  region: string;
  routable_node_count: number;
  unique_egress_ip_count: number;
};

export type ResidentialPlatformsResponse = {
  config: ResidentialConfig;
  platforms: ResidentialPlatformItem[];
  created?: string[];
  evicted_leases?: number;
};
