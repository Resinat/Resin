import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createColumnHelper } from "@tanstack/react-table";
import { AlertTriangle, ExternalLink, FileEdit, Plus, RefreshCw, Search, Sparkles, Trash2, X } from "lucide-react";
import { type FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import { Badge } from "../../components/ui/Badge";
import { Button } from "../../components/ui/Button";
import { Card } from "../../components/ui/Card";
import { DataTable } from "../../components/ui/DataTable";
import { Input } from "../../components/ui/Input";
import { OffsetPagination } from "../../components/ui/OffsetPagination";
import { SearchableSelect } from "../../components/ui/SearchableSelect";
import { Select } from "../../components/ui/Select";
import { Switch } from "../../components/ui/Switch";
import { Textarea } from "../../components/ui/Textarea";
import { ToastContainer } from "../../components/ui/Toast";
import { useToast } from "../../hooks/useToast";
import { useI18n } from "../../i18n";
import { formatApiErrorMessage } from "../../lib/error-message";
import { buildIPLookupUrl, getIPLookupLabel, IP_LOOKUP_SITES } from "../../lib/ip-lookup";
import { formatRelativeTime } from "../../lib/time";
import { getAllRegions, getRegionName } from "../nodes/regions";
import { listPlatforms } from "../platforms/api";
import {
  addAllowedIPs,
  addBlockedIPs,
  clearAllowedIPs,
  clearBlockedIPs,
  deleteAllowedIP,
  deleteBlockedIP,
  getBlacklistStatus,
  getResidentialPlatformsConfig,
  getRiskCheckConfig,
  listAllowedIPs,
  listBlockedIPs,
  listBlockedRegions,
  listRiskCheckResults,
  replaceBlockedIPs,
  replaceBlockedRegions,
  setBlacklistStatus,
  syncResidentialPlatformsNow,
  triggerRiskCheckScan,
  updateResidentialPlatformsConfig,
  updateRiskCheckConfig,
} from "./api";
import type {
  BlockedIPItem,
  BlockedRegionItem,
  ResidentialConfig,
  RiskCheckConfig,
  RiskCheckResult,
} from "./types";

const EMPTY_ITEMS: BlockedIPItem[] = [];
const EMPTY_REGIONS: BlockedRegionItem[] = [];
const EMPTY_RISK_RESULTS: RiskCheckResult[] = [];
const TABLE_PAGE_SIZE_OPTIONS = [10, 25, 50, 100] as const;

const DEFAULT_RISK_CONFIG: RiskCheckConfig = {
  enabled: false,
  provider: "proxycheck",
  api_key: "",
  proxycheck_api_key: "",
  ipapi_api_key: "",
  abuseipdb_api_key: "",
  threshold: 75,
  auto_block: true,
  evict_leases: true,
  proxy_on_rate_limit: true,
  proxy_platform_id: "",
  scan_interval_minutes: 30,
  cache_ttl_hours: 168,
  max_cache_entries: 5000,
  ip_lookup_site: "ipfinal",
  ip_lookup_custom_url: "",
};

const DEFAULT_RESIDENTIAL_CONFIG: ResidentialConfig = {
  enabled: false,
  suffix: "_home",
  include_mobile: true,
  max_risk_score: 25,
  exclude_proxy: true,
  extra_regions: [],
};

function countAPIKeys(raw?: string): number {
  if (!raw) return 0;
  const set = new Set(
    raw
      .split(/[,\n\r;]+/)
      .map((s) => s.trim())
      .filter(Boolean),
  );
  return set.size;
}

function parseIPList(raw: string): string[] {
  return raw
    .split(/[\n,]+/)
    .map((line) => line.replace(/#.*$/, "").trim())
    .filter(Boolean);
}

export function BlockedIPsPage() {
  const { t } = useI18n();
  const [search, setSearch] = useState("");
  const [quickInput, setQuickInput] = useState("");
  const [evictLeases, setEvictLeases] = useState(true);
  const [bulkModalOpen, setBulkModalOpen] = useState(false);
  const [bulkText, setBulkText] = useState("");

  const [selectedRegions, setSelectedRegions] = useState<string[]>([]);
  const [regionEvictLeases, setRegionEvictLeases] = useState(true);
  const [regionDirty, setRegionDirty] = useState(false);

  const [riskForm, setRiskForm] = useState<RiskCheckConfig>(DEFAULT_RISK_CONFIG);
  const [riskNumDraft, setRiskNumDraft] = useState({
    threshold: String(DEFAULT_RISK_CONFIG.threshold),
    scan_interval_minutes: String(DEFAULT_RISK_CONFIG.scan_interval_minutes),
    max_cache_entries: String(DEFAULT_RISK_CONFIG.max_cache_entries),
  });
  const [riskDirty, setRiskDirty] = useState(false);
  const [riskHighOnly, setRiskHighOnly] = useState(true);
  const [riskSearch, setRiskSearch] = useState("");
  const [riskTagFilter, setRiskTagFilter] = useState<"all" | "home_all" | "residential" | "mobile" | "datacenter" | "proxy">("all");
  const [riskRegionFilter, setRiskRegionFilter] = useState("");
  const [riskSubFilter, setRiskSubFilter] = useState("");
  const [riskSortBy, setRiskSortBy] = useState<"score_desc" | "score_asc" | "checked_desc">("score_desc");

  const [resForm, setResForm] = useState<ResidentialConfig>(DEFAULT_RESIDENTIAL_CONFIG);
  const [resMaxScoreDraft, setResMaxScoreDraft] = useState(String(DEFAULT_RESIDENTIAL_CONFIG.max_risk_score));
  const [resDirty, setResDirty] = useState(false);

  const [ipPage, setIpPage] = useState(0);
  const [ipPageSize, setIpPageSize] = useState<number>(10);
  const [allowedSearch, setAllowedSearch] = useState("");
  const [allowedQuickInput, setAllowedQuickInput] = useState("");
  const [allowedPage, setAllowedPage] = useState(0);
  const [allowedPageSize, setAllowedPageSize] = useState<number>(10);
  const [riskPage, setRiskPage] = useState(0);
  const [riskPageSize, setRiskPageSize] = useState<number>(10);

  const { toasts, showToast, dismissToast } = useToast();
  const queryClient = useQueryClient();

  const allRegions = useMemo(() => getAllRegions(), []);
  const regionSelectOptions = useMemo(
    () =>
      allRegions.map((opt) => {
        const upper = opt.code.toUpperCase();
        const flag =
          upper.length === 2 && /^[A-Z]{2}$/.test(upper)
            ? String.fromCodePoint(...[...upper].map((c) => c.charCodeAt(0) + 127397)) + " "
            : "";
        return {
          value: opt.code.toLowerCase(),
          label: `${flag}${opt.name}`,
          keywords: `${opt.code} ${opt.name}`,
        };
      }),
    [allRegions],
  );

  const blacklistStatusQuery = useQuery({
    queryKey: ["blacklist-status"],
    queryFn: getBlacklistStatus,
    refetchInterval: 30_000,
  });
  const ipBlacklistEnabled = blacklistStatusQuery.data?.ip_enabled ?? true;
  const regionBlacklistEnabled = blacklistStatusQuery.data?.region_enabled ?? true;

  const toggleBlacklistMutation = useMutation({
    mutationFn: (patch: { ip_enabled?: boolean; region_enabled?: boolean }) =>
      setBlacklistStatus(patch, true),
    onSuccess: async (resp, patch) => {
      await invalidateAll();
      await queryClient.invalidateQueries({ queryKey: ["blacklist-status"] });
      if (patch.region_enabled !== undefined) {
        showToast(
          "success",
          resp.region_enabled
            ? t("地区黑名单已重新开启（释放 {{evicted}} 条租约）", { evicted: resp.evicted_leases ?? 0 })
            : t("地区黑名单已临时放开（原有地区名单已保留）"),
        );
      } else {
        showToast(
          "success",
          resp.ip_enabled
            ? t("出口 IP 黑名单已重新开启（释放 {{evicted}} 条租约）", { evicted: resp.evicted_leases ?? 0 })
            : t("出口 IP 黑名单已临时放开（原有名单与扫描结果已完整保留）"),
        );
      }
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const listQuery = useQuery({
    queryKey: ["blocked-ips", search],
    queryFn: () => listBlockedIPs(search),
    refetchInterval: 30_000,
  });

  const allowedQuery = useQuery({
    queryKey: ["allowed-ips", allowedSearch],
    queryFn: () => listAllowedIPs(allowedSearch),
    refetchInterval: 30_000,
  });

  const allAllowedQuery = useQuery({
    queryKey: ["allowed-ips", "all"],
    queryFn: () => listAllowedIPs(""),
    refetchInterval: 30_000,
  });

  const regionsQuery = useQuery({
    queryKey: ["blocked-regions"],
    queryFn: () => listBlockedRegions(),
    refetchInterval: 30_000,
  });

  const riskConfigQuery = useQuery({
    queryKey: ["risk-check-config"],
    queryFn: () => getRiskCheckConfig(),
    refetchInterval: (query) => (query.state.data?.status?.running ? 3_000 : 10_000),
  });

  const riskResultsQuery = useQuery({
    queryKey: ["risk-check-results", riskHighOnly],
    queryFn: () => listRiskCheckResults(riskHighOnly),
    refetchInterval: () => (riskConfigQuery.data?.status?.running ? 5_000 : 15_000),
  });

  const residentialQuery = useQuery({
    queryKey: ["residential-platforms-config"],
    queryFn: () => getResidentialPlatformsConfig(),
    refetchInterval: 30_000,
  });

  const platformsQuery = useQuery({
    queryKey: ["platforms", "risk-check-proxy-options"],
    queryFn: () => listPlatforms({ limit: 200, offset: 0 }),
    staleTime: 60_000,
  });
  const availablePlatforms = platformsQuery.data?.items ?? [];

  const items = listQuery.data ?? EMPTY_ITEMS;
  const allowedItems = allowedQuery.data ?? EMPTY_ITEMS;
  const allowedSet = useMemo(() => {
    const s = new Set<string>();
    for (const item of allAllowedQuery.data ?? EMPTY_ITEMS) {
      s.add(item.entry);
    }
    return s;
  }, [allAllowedQuery.data]);
  const serverRegions = regionsQuery.data ?? EMPTY_REGIONS;
  const riskProviders = riskConfigQuery.data?.providers ?? [];
  const riskStatus = riskConfigQuery.data?.status;
  const riskResults = riskResultsQuery.data ?? EMPTY_RISK_RESULTS;
  const selectedProviderMeta = riskProviders.find((p) => p.id === riskForm.provider);

  const ipTotalPages = Math.max(1, Math.ceil(items.length / ipPageSize));
  const safeIpPage = Math.min(ipPage, ipTotalPages - 1);
  const pagedItems = useMemo(
    () => items.slice(safeIpPage * ipPageSize, (safeIpPage + 1) * ipPageSize),
    [items, safeIpPage, ipPageSize],
  );

  const allowedTotalPages = Math.max(1, Math.ceil(allowedItems.length / allowedPageSize));
  const safeAllowedPage = Math.min(allowedPage, allowedTotalPages - 1);
  const pagedAllowedItems = useMemo(
    () => allowedItems.slice(safeAllowedPage * allowedPageSize, (safeAllowedPage + 1) * allowedPageSize),
    [allowedItems, safeAllowedPage, allowedPageSize],
  );

  const riskRegionOptions = useMemo(() => {
    const counts = new Map<string, number>();
    for (const item of riskResults) {
      const code = (item.country_code || "").toLowerCase().trim();
      if (!code) continue;
      counts.set(code, (counts.get(code) ?? 0) + 1);
    }
    const opts = Array.from(counts.entries())
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .map(([code, count]) => {
        const upper = code.toUpperCase();
        const flag =
          upper.length === 2 && /^[A-Z]{2}$/.test(upper)
            ? String.fromCodePoint(...[...upper].map((c) => c.charCodeAt(0) + 127397)) + " "
            : "";
        const name = getRegionName(code);
        return {
          value: code,
          label: `${flag}${name} (${count})`,
          keywords: `${code} ${name}`,
        };
      });
    return [{ value: "", label: t("全部国家/地区") }, ...opts];
  }, [riskResults, t]);

  const riskSubOptions = useMemo(() => {
    const counts = new Map<string, number>();
    for (const item of riskResults) {
      for (const sub of item.subscriptions ?? []) {
        counts.set(sub, (counts.get(sub) ?? 0) + 1);
      }
    }
    const opts = Array.from(counts.entries())
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .map(([sub, count]) => ({
        value: sub,
        label: `${sub} (${count})`,
        keywords: sub,
      }));
    return [{ value: "", label: t("全部订阅") }, ...opts];
  }, [riskResults, t]);

  const filteredRiskResults = useMemo(() => {
    const q = riskSearch.trim().toLowerCase();
    const list = riskResults.filter((item) => {
      if (riskTagFilter !== "all") {
        const tags = item.tags ?? [];
        if (riskTagFilter === "home_all") {
          if (!tags.includes("residential") && !tags.includes("mobile")) return false;
        } else if (riskTagFilter === "proxy") {
          if (!item.is_proxy && !tags.includes("proxy")) return false;
        } else if (!tags.includes(riskTagFilter)) {
          return false;
        }
      }
      if (riskRegionFilter && (item.country_code || "").toLowerCase() !== riskRegionFilter) {
        return false;
      }
      if (riskSubFilter && !(item.subscriptions ?? []).includes(riskSubFilter)) {
        return false;
      }
      if (!q) {
        return true;
      }
      if (item.ip.toLowerCase().includes(q)) return true;
      if ((item.country_code || "").toLowerCase().includes(q)) return true;
      if ((item.blacklists ?? []).some((b) => b.toLowerCase().includes(q))) return true;
      if ((item.subscriptions ?? []).some((s) => s.toLowerCase().includes(q))) return true;
      return false;
    });

    const sorted = [...list];
    sorted.sort((a, b) => {
      if (riskSortBy === "score_asc") {
        if (a.score !== b.score) return a.score - b.score;
        return a.ip.localeCompare(b.ip);
      }
      if (riskSortBy === "checked_desc") {
        const cmp = (b.checked_at || "").localeCompare(a.checked_at || "");
        if (cmp !== 0) return cmp;
        return b.score - a.score;
      }
      if (a.score !== b.score) return b.score - a.score;
      return a.ip.localeCompare(b.ip);
    });
    return sorted;
  }, [riskResults, riskSearch, riskTagFilter, riskRegionFilter, riskSubFilter, riskSortBy]);

  const riskTotalPages = Math.max(1, Math.ceil(filteredRiskResults.length / riskPageSize));
  const safeRiskPage = Math.min(riskPage, riskTotalPages - 1);
  const pagedRiskResults = useMemo(
    () => filteredRiskResults.slice(safeRiskPage * riskPageSize, (safeRiskPage + 1) * riskPageSize),
    [filteredRiskResults, safeRiskPage, riskPageSize],
  );

  const regionMatchCounts = useMemo(() => {
    const map = new Map<string, number>();
    for (const item of serverRegions) {
      map.set(item.region.toLowerCase(), item.matched_node_count);
    }
    return map;
  }, [serverRegions]);

  useEffect(() => {
    if (!regionDirty && regionsQuery.data) {
      setSelectedRegions(regionsQuery.data.map((r) => r.region.toLowerCase()));
    }
  }, [regionsQuery.data, regionDirty]);

  useEffect(() => {
    if (!riskDirty && riskConfigQuery.data?.config) {
      const cfg = riskConfigQuery.data.config;
      setRiskForm(cfg);
      setRiskNumDraft({
        threshold: String(cfg.threshold),
        scan_interval_minutes: String(cfg.scan_interval_minutes),
        max_cache_entries: String(cfg.max_cache_entries),
      });
    }
  }, [riskConfigQuery.data, riskDirty]);

  useEffect(() => {
    if (!resDirty && residentialQuery.data?.config) {
      const cfg = residentialQuery.data.config;
      setResForm({
        ...DEFAULT_RESIDENTIAL_CONFIG,
        ...cfg,
        extra_regions: cfg.extra_regions ?? [],
      });
      setResMaxScoreDraft(String(cfg.max_risk_score));
    }
  }, [residentialQuery.data, resDirty]);

  const invalidateAll = useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ["blocked-ips"] }),
      queryClient.invalidateQueries({ queryKey: ["allowed-ips"] }),
      queryClient.invalidateQueries({ queryKey: ["blocked-regions"] }),
      queryClient.invalidateQueries({ queryKey: ["risk-check-config"] }),
      queryClient.invalidateQueries({ queryKey: ["risk-check-results"] }),
      queryClient.invalidateQueries({ queryKey: ["residential-platforms-config"] }),
      queryClient.invalidateQueries({ queryKey: ["platforms"] }),
      queryClient.invalidateQueries({ queryKey: ["nodes"] }),
    ]);
  }, [queryClient]);

  const saveResidentialMutation = useMutation({
    mutationFn: async () => {
      const parsedMax = Number.parseInt(resMaxScoreDraft.trim(), 10);
      return updateResidentialPlatformsConfig({
        ...resForm,
        suffix: resForm.suffix.trim() || "_home",
        max_risk_score: Number.isFinite(parsedMax) ? Math.min(100, Math.max(0, parsedMax)) : 25,
      });
    },
    onSuccess: async (resp) => {
      setResDirty(false);
      setResForm({ ...DEFAULT_RESIDENTIAL_CONFIG, ...resp.config, extra_regions: resp.config.extra_regions ?? [] });
      setResMaxScoreDraft(String(resp.config.max_risk_score));
      await invalidateAll();
      const createdMsg = resp.created?.length ? t("（新建 {{list}}）", { list: resp.created.join(", ") }) : "";
      showToast("success", t("自动家宽配置已保存并同步") + createdMsg);
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const syncResidentialMutation = useMutation({
    mutationFn: async () => syncResidentialPlatformsNow(),
    onSuccess: async (resp) => {
      await invalidateAll();
      showToast(
        "success",
        t("家宽平台已同步：共 {{count}} 个平台，新建 {{created}} 个，清理失效租约 {{evicted}} 条", {
          count: resp.platforms.length,
          created: resp.created?.length ?? 0,
          evicted: resp.evicted_leases ?? 0,
        }),
      );
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const saveRiskMutation = useMutation({
    mutationFn: async () => {
      const parsedThreshold = Number.parseInt(riskNumDraft.threshold.trim(), 10);
      const parsedInterval = Number.parseInt(riskNumDraft.scan_interval_minutes.trim(), 10);
      const parsedMaxCache = Number.parseInt(riskNumDraft.max_cache_entries.trim(), 10);
      return updateRiskCheckConfig({
        ...riskForm,
        threshold: Number.isFinite(parsedThreshold) && parsedThreshold >= 1 ? Math.min(100, parsedThreshold) : 75,
        scan_interval_minutes: Number.isFinite(parsedInterval) && parsedInterval >= 5 ? parsedInterval : 30,
        max_cache_entries: Number.isFinite(parsedMaxCache) && parsedMaxCache >= 0 ? parsedMaxCache : 0,
      });
    },
    onSuccess: async (resp) => {
      setRiskDirty(false);
      setRiskForm(resp.config);
      setRiskNumDraft({
        threshold: String(resp.config.threshold),
        scan_interval_minutes: String(resp.config.scan_interval_minutes),
        max_cache_entries: String(resp.config.max_cache_entries),
      });
      await invalidateAll();
      showToast("success", t("风险扫描配置已保存"));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const scanNowMutation = useMutation({
    mutationFn: async () => triggerRiskCheckScan(),
    onSuccess: async (resp) => {
      await invalidateAll();
      showToast("success", resp.started ? t("已启动高风险 IP 扫描") : t("扫描任务已在运行中"));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const quickBlockSingleMutation = useMutation({
    mutationFn: async (ip: string) => addBlockedIPs([ip], riskForm.evict_leases),
    onSuccess: async (resp) => {
      await invalidateAll();
      showToast(
        "success",
        t("已添加 {{added}} 条黑名单（共 {{total}} 条，释放 {{evicted}} 条租约）", {
          added: resp.added?.length ?? 0,
          total: resp.total,
          evicted: resp.evicted_leases,
        }),
      );
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const addAllowedMutation = useMutation({
    mutationFn: async () => {
      const parsed = parseIPList(allowedQuickInput);
      if (parsed.length === 0) {
        throw new Error(t("请至少输入一个有效的 IP 或 CIDR"));
      }
      return addAllowedIPs(parsed);
    },
    onSuccess: async (resp) => {
      setAllowedQuickInput("");
      await invalidateAll();
      showToast("success", t("已加入白名单（共 {{total}} 条）", { total: resp.total }));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const quickAllowSingleMutation = useMutation({
    mutationFn: async (entry: string) => addAllowedIPs([entry]),
    onSuccess: async (resp) => {
      await invalidateAll();
      showToast("success", t("已加入白名单（共 {{total}} 条）", { total: resp.total }));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const deleteAllowedMutation = useMutation({
    mutationFn: async (entry: string) => deleteAllowedIP(entry),
    onSuccess: async () => {
      await invalidateAll();
      showToast("success", t("已移出白名单"));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const clearAllowedMutation = useMutation({
    mutationFn: async () => clearAllowedIPs(),
    onSuccess: async () => {
      await invalidateAll();
      showToast("success", t("已清空全部白名单 IP"));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const saveRegionsMutation = useMutation({
    mutationFn: async () => replaceBlockedRegions(selectedRegions, regionEvictLeases),
    onSuccess: async (resp) => {
      setRegionDirty(false);
      await invalidateAll();
      showToast(
        "success",
        t("地区黑名单已更新（共 {{total}} 个，释放 {{evicted}} 条租约）", {
          total: resp.total,
          evicted: resp.evicted_leases,
        }),
      );
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const addMutation = useMutation({
    mutationFn: async () => {
      const parsed = parseIPList(quickInput);
      if (parsed.length === 0) {
        throw new Error("请输入至少一个 IP 或 CIDR");
      }
      return addBlockedIPs(parsed, evictLeases);
    },
    onSuccess: async (resp) => {
      await invalidateAll();
      setQuickInput("");
      const addedCount = resp.added?.length ?? 0;
      showToast(
        "success",
        t("已添加 {{added}} 条黑名单（共 {{total}} 条，释放 {{evicted}} 条租约）", {
          added: addedCount,
          total: resp.total,
          evicted: resp.evicted_leases,
        }),
      );
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const replaceMutation = useMutation({
    mutationFn: async () => {
      const parsed = parseIPList(bulkText);
      return replaceBlockedIPs(parsed, evictLeases);
    },
    onSuccess: async (resp) => {
      await invalidateAll();
      setBulkModalOpen(false);
      showToast(
        "success",
        t("黑名单已更新（共 {{total}} 条，释放 {{evicted}} 条租约）", {
          total: resp.total,
          evicted: resp.evicted_leases,
        }),
      );
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: async (entry: string) => {
      await deleteBlockedIP(entry);
      return entry;
    },
    onSuccess: async (entry) => {
      await invalidateAll();
      showToast("success", t("已移出黑名单：{{entry}}", { entry }));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const clearMutation = useMutation({
    mutationFn: async () => {
      await clearBlockedIPs();
    },
    onSuccess: async () => {
      await invalidateAll();
      showToast("success", t("黑名单已清空"));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const removeRegion = (code: string) => {
    const lower = code.toLowerCase();
    setRegionDirty(true);
    setSelectedRegions((prev) => prev.filter((item) => item !== lower));
  };

  const addRegionCode = (code: string) => {
    const lower = code.trim().toLowerCase();
    if (!lower) {
      return;
    }
    if (!selectedRegions.includes(lower)) {
      setRegionDirty(true);
      setSelectedRegions((prev) => [...prev, lower].sort());
    }
  };

  const regionCodeToFlag = (code: string) => {
    const upper = code.trim().toUpperCase();
    if (upper.length !== 2 || !/^[A-Z]{2}$/.test(upper)) {
      return "";
    }
    return String.fromCodePoint(...[...upper].map((c) => c.charCodeAt(0) + 127397));
  };

  const formatRegionLabel = (code: string) => {
    const upper = code.toUpperCase();
    const flag = regionCodeToFlag(upper);
    const name = getRegionName(upper);
    const base = name ? `${upper} (${name})` : upper;
    return flag ? `${flag} ${base}` : base;
  };

  const handleQuickSubmit = (e: FormEvent) => {
    e.preventDefault();
    addMutation.mutate();
  };

  const handleOpenBulkModal = () => {
    setBulkText(items.map((item) => item.entry).join("\n"));
    setBulkModalOpen(true);
  };

  const handleClearAll = () => {
    if (!items.length) {
      return;
    }
    if (!window.confirm(t("确认清空全部黑名单 IP 吗？"))) {
      return;
    }
    clearMutation.mutate();
  };

  const columns = useMemo(() => {
    const columnHelper = createColumnHelper<BlockedIPItem>();
    return [
      columnHelper.accessor("entry", {
        header: () => t("出口 IP / CIDR"),
        cell: (info) => {
          const entry = info.getValue();
          const url = buildIPLookupUrl(riskForm.ip_lookup_site, entry, riskForm.ip_lookup_custom_url);
          if (!url) {
            return <code style={{ fontWeight: 600 }}>{entry}</code>;
          }
          const siteLabel = getIPLookupLabel(riskForm.ip_lookup_site, riskForm.ip_lookup_custom_url);
          return (
            <a
              href={url}
              target="_blank"
              rel="noreferrer"
              title={t("在 {{site}} 查看详查报告", { site: siteLabel })}
              style={{ color: "inherit", textDecoration: "none", display: "inline-flex", alignItems: "center", gap: 4 }}
            >
              <code style={{ fontWeight: 600 }}>{entry}</code>
              <ExternalLink size={12} style={{ opacity: 0.55, flexShrink: 0 }} />
            </a>
          );
        },
      }),
      columnHelper.accessor("is_cidr", {
        header: () => t("类型"),
        cell: (info) => (
          <Badge variant={info.getValue() ? "warning" : "neutral"}>
            {info.getValue() ? "CIDR" : "IP"}
          </Badge>
        ),
      }),
      columnHelper.accessor("region", {
        header: () => t("国家/地区"),
        cell: (info) => {
          const code = info.getValue();
          return code ? <span>{formatRegionLabel(code)}</span> : <span className="muted">-</span>;
        },
      }),
      columnHelper.accessor("matched_node_count", {
        header: () => t("当前命中节点"),
        cell: (info) => {
          const count = info.getValue();
          return <Badge variant={count > 0 ? "danger" : "neutral"}>{count}</Badge>;
        },
      }),
      columnHelper.display({
        id: "actions",
        header: () => t("操作"),
        cell: (info) => {
          const entry = info.row.original.entry;
          return (
            <div style={{ display: "inline-flex", gap: 6, flexWrap: "wrap" }}>
              <Button
                size="sm"
                variant="secondary"
                disabled={quickAllowSingleMutation.isPending}
                onClick={() => quickAllowSingleMutation.mutate(entry)}
              >
                {t("加白")}
              </Button>
              <Button
                size="sm"
                variant="danger"
                disabled={deleteMutation.isPending}
                onClick={() => deleteMutation.mutate(entry)}
              >
                <Trash2 size={14} />
                {t("移出")}
              </Button>
            </div>
          );
        },
      }),
    ];
  }, [t, deleteMutation, quickAllowSingleMutation, riskForm.ip_lookup_site, riskForm.ip_lookup_custom_url]);

  const allowedColumns = useMemo(() => {
    const columnHelper = createColumnHelper<BlockedIPItem>();
    return [
      columnHelper.accessor("entry", {
        header: () => t("出口 IP / CIDR"),
        cell: (info) => {
          const entry = info.getValue();
          const url = buildIPLookupUrl(riskForm.ip_lookup_site, entry, riskForm.ip_lookup_custom_url);
          if (!url) {
            return <code style={{ fontWeight: 600 }}>{entry}</code>;
          }
          const siteLabel = getIPLookupLabel(riskForm.ip_lookup_site, riskForm.ip_lookup_custom_url);
          return (
            <a
              href={url}
              target="_blank"
              rel="noreferrer"
              title={t("在 {{site}} 查看详查报告", { site: siteLabel })}
              style={{ color: "inherit", textDecoration: "none", display: "inline-flex", alignItems: "center", gap: 4 }}
            >
              <code style={{ fontWeight: 600 }}>{entry}</code>
              <ExternalLink size={12} style={{ opacity: 0.55, flexShrink: 0 }} />
            </a>
          );
        },
      }),
      columnHelper.accessor("is_cidr", {
        header: () => t("类型"),
        cell: (info) => (
          <Badge variant={info.getValue() ? "warning" : "neutral"}>
            {info.getValue() ? "CIDR" : "IP"}
          </Badge>
        ),
      }),
      columnHelper.accessor("region", {
        header: () => t("国家/地区"),
        cell: (info) => {
          const code = info.getValue();
          return code ? <span>{formatRegionLabel(code)}</span> : <span className="muted">-</span>;
        },
      }),
      columnHelper.accessor("matched_node_count", {
        header: () => t("当前命中节点"),
        cell: (info) => {
          const count = info.getValue();
          return <Badge variant={count > 0 ? "success" : "neutral"}>{count}</Badge>;
        },
      }),
      columnHelper.display({
        id: "allowed-actions",
        header: () => t("操作"),
        cell: (info) => {
          const entry = info.row.original.entry;
          return (
            <Button
              size="sm"
              variant="danger"
              disabled={deleteAllowedMutation.isPending}
              onClick={() => deleteAllowedMutation.mutate(entry)}
            >
              <Trash2 size={14} />
              {t("移出")}
            </Button>
          );
        },
      }),
    ];
  }, [t, deleteAllowedMutation, riskForm.ip_lookup_site, riskForm.ip_lookup_custom_url]);

  const riskColumns = useMemo(() => {
    const columnHelper = createColumnHelper<RiskCheckResult>();
    return [
      columnHelper.accessor("ip", {
        header: () => t("出口 IP / CIDR"),
        cell: (info) => {
          const ip = info.getValue();
          const url = buildIPLookupUrl(riskForm.ip_lookup_site, ip, riskForm.ip_lookup_custom_url);
          if (!url) {
            return <code style={{ fontWeight: 600 }}>{ip}</code>;
          }
          const siteLabel = getIPLookupLabel(riskForm.ip_lookup_site, riskForm.ip_lookup_custom_url);
          return (
            <a
              href={url}
              target="_blank"
              rel="noreferrer"
              title={t("在 {{site}} 查看详查报告", { site: siteLabel })}
              style={{ color: "inherit", textDecoration: "none", display: "inline-flex", alignItems: "center", gap: 4 }}
            >
              <code style={{ fontWeight: 600 }}>{ip}</code>
              <ExternalLink size={12} style={{ opacity: 0.55, flexShrink: 0 }} />
            </a>
          );
        },
      }),
      columnHelper.accessor("score", {
        header: () => t("风险分"),
        cell: (info) => (
          <Badge variant={info.getValue() >= riskForm.threshold ? "danger" : "warning"}>
            {info.getValue()}
          </Badge>
        ),
      }),
      columnHelper.accessor("country_code", {
        header: () => t("国家/地区"),
        cell: (info) => {
          const code = info.getValue();
          return code ? <span>{formatRegionLabel(code)}</span> : <span className="muted">-</span>;
        },
      }),
      columnHelper.accessor("tags", {
        header: () => t("属性"),
        cell: (info) => {
          const tags = info.getValue() ?? [];
          const blacklists = info.row.original.blacklists ?? [];
          if (!tags.length && !blacklists.length) {
            return <span className="muted">-</span>;
          }
          return (
            <div style={{ display: "flex", gap: 4, flexWrap: "wrap" }}>
              {blacklists.map((bl) => (
                <Badge key={`bl-${bl}`} variant="danger" title={`${t("命中开源黑名单")}: ${bl}`}>
                  {bl}
                </Badge>
              ))}
              {tags.map((tag) => (
                <Badge key={tag} variant="neutral">
                  {tag === "datacenter" ? t("机房") : tag === "residential" ? t("住宅") : tag === "mobile" ? t("移动") : tag === "proxy" ? t("代理") : tag}
                </Badge>
              ))}
            </div>
          );
        },
      }),
      columnHelper.accessor("provider", {
        header: () => t("数据源"),
        cell: (info) => {
          const sources = info.row.original.sources;
          if (sources && sources.length > 0) {
            return <span className="muted">{sources.join(" + ")}</span>;
          }
          return <span className="muted">{info.getValue()}</span>;
        },
      }),
      columnHelper.display({
        id: "risk-subscriptions",
        header: () => t("所属订阅"),
        cell: (info) => {
          const subs = info.row.original.subscriptions ?? [];
          if (subs.length === 0) {
            return <span className="muted">-</span>;
          }
          return (
            <div style={{ display: "inline-flex", gap: 4, flexWrap: "wrap", maxWidth: 220 }}>
              {subs.slice(0, 2).map((sub) => (
                <Badge key={sub} variant="neutral">
                  {sub}
                </Badge>
              ))}
              {subs.length > 2 ? (
                <Badge variant="neutral" title={subs.join(", ")}>
                  +{subs.length - 2}
                </Badge>
              ) : null}
            </div>
          );
        },
      }),
      columnHelper.accessor("auto_blocked", {
        header: () => t("状态"),
        cell: (info) => {
          const row = info.row.original;
          if (allowedSet.has(row.ip)) {
            return <Badge variant="success">{t("已加白")}</Badge>;
          }
          if (info.getValue()) {
            return <Badge variant="danger">{t("已自动拉黑")}</Badge>;
          }
          if (row.score >= riskForm.threshold) {
            return <Badge variant="warning">{t("高风险未拉黑")}</Badge>;
          }
          return <Badge variant="success">{t("正常")}</Badge>;
        },
      }),
      columnHelper.display({
        id: "risk-actions",
        header: () => t("操作"),
        cell: (info) => {
          const row = info.row.original;
          const isAllowed = allowedSet.has(row.ip);
          return (
            <div style={{ display: "inline-flex", gap: 6, flexWrap: "wrap" }}>
              {!isAllowed ? (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={quickAllowSingleMutation.isPending}
                  onClick={() => quickAllowSingleMutation.mutate(row.ip)}
                >
                  {t("加白")}
                </Button>
              ) : null}
              {!row.auto_blocked && !isAllowed ? (
                <Button
                  size="sm"
                  variant="danger"
                  disabled={quickBlockSingleMutation.isPending}
                  onClick={() => quickBlockSingleMutation.mutate(row.ip)}
                >
                  {t("拉黑")}
                </Button>
              ) : null}
              {isAllowed ? <span className="muted">-</span> : null}
            </div>
          );
        },
      }),
    ];
  }, [
    t,
    riskForm.threshold,
    riskForm.ip_lookup_site,
    riskForm.ip_lookup_custom_url,
    allowedSet,
    quickAllowSingleMutation,
    quickBlockSingleMutation,
  ]);

  return (
    <section className="geoip-page" style={{ display: "flex", flexDirection: "column", gap: "1.25rem" }}>
      <header className="module-header">
        <div>
          <h2>{t("节点守卫")}</h2>
          <p className="module-description">
            {t("全局节点守卫：统一管理地区屏蔽、出口 IP 黑白名单与高风险自动巡检，对所有平台立即生效。")}
          </p>
        </div>
        <div className="detail-actions">
          <Button
            variant="secondary"
            size="sm"
            onClick={() => {
              void blacklistStatusQuery.refetch();
              void listQuery.refetch();
              void allowedQuery.refetch();
              void regionsQuery.refetch();
              void riskConfigQuery.refetch();
              void riskResultsQuery.refetch();
            }}
            disabled={listQuery.isFetching || regionsQuery.isFetching || riskConfigQuery.isFetching}
          >
            <RefreshCw size={15} className={listQuery.isFetching || regionsQuery.isFetching ? "spin" : undefined} />
            {t("刷新")}
          </Button>
        </div>
      </header>

      {!ipBlacklistEnabled || !regionBlacklistEnabled ? (
        <div className="callout callout-warning">
          <AlertTriangle size={15} />
          <span>
            {!ipBlacklistEnabled && !regionBlacklistEnabled
              ? t("出口 IP 黑名单与地区黑名单均已临时放开：所有被拉黑节点已暂时恢复可用，名单与扫描结果完整保留。")
              : !ipBlacklistEnabled
                ? t("出口 IP 黑名单已临时放开（地区黑名单仍生效）：被拉黑 IP 已暂时恢复可用，名单与扫描结果完整保留。")
                : t("地区黑名单已临时放开（出口 IP 黑名单仍生效）：被屏蔽地区已暂时恢复可用，地区名单完整保留。")}
          </span>
        </div>
      ) : null}

      <ToastContainer toasts={toasts} onDismiss={dismissToast} />

      {/* 卡片一：全局地区黑名单 */}
      <Card
        className="platform-cards-container platform-directory-card"
        style={{ display: "flex", flexDirection: "column", gap: "1rem" }}
      >
        <div className="list-card-header">
          <div>
            <h3 style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
              {t("全局地区黑名单")}
              <Badge variant={selectedRegions.length > 0 ? "danger" : "neutral"}>
                {selectedRegions.length}
              </Badge>
              <Badge variant={regionBlacklistEnabled ? "success" : "warning"}>
                {regionBlacklistEnabled ? t("生效中") : t("已临时放开")}
              </Badge>
            </h3>
            <p>{t("按国家/地区代码全局屏蔽出口节点（如朝鲜 KP、俄罗斯 RU、伊朗 IR），对所有平台生效。")}</p>
          </div>
          <div style={{ display: "inline-flex", alignItems: "center", gap: 16, flexWrap: "wrap" }}>
            <label className="subscription-switch-label" style={{ gap: 8 }}>
              <Switch
                checked={regionBlacklistEnabled}
                disabled={toggleBlacklistMutation.isPending}
                onChange={(e) => toggleBlacklistMutation.mutate({ region_enabled: e.target.checked })}
              />
              <span>{t("地区黑名单生效")}</span>
            </label>
            <label className="subscription-switch-label" style={{ gap: 8 }}>
              <Switch
                checked={regionEvictLeases}
                onChange={(e) => setRegionEvictLeases(e.target.checked)}
              />
              <span>{t("同时释放已绑定租约")}</span>
            </label>
          </div>
        </div>

        <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center" }}>
          <SearchableSelect
            style={{ flex: "1 1 260px", maxWidth: 420 }}
            value=""
            options={regionSelectOptions}
            placeholder={t("选择或搜索要拉黑的国家/地区")}
            searchPlaceholder={t("输入国家/地区名称或代码（如 伊朗 / IR）")}
            emptyText={t("无匹配项")}
            onChange={(code) => addRegionCode(code)}
          />
        </div>

        <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center", minHeight: 28 }}>
          {selectedRegions.length === 0 ? (
            <span className="muted" style={{ fontSize: 13 }}>{t("暂无地区黑名单")}</span>
          ) : (
            selectedRegions.map((code) => {
              const matched = regionMatchCounts.get(code) ?? 0;
              return (
                <Badge
                  key={code}
                  variant="danger"
                  style={{ display: "inline-flex", alignItems: "center", gap: 6, padding: "4px 10px" }}
                >
                  <span>{formatRegionLabel(code)}</span>
                  {matched > 0 ? <span style={{ opacity: 0.85 }}>({matched})</span> : null}
                  <button
                    type="button"
                    onClick={() => removeRegion(code)}
                    aria-label={t("移出")}
                    style={{
                      border: "none",
                      background: "transparent",
                      color: "inherit",
                      cursor: "pointer",
                      padding: 0,
                      display: "inline-flex",
                      alignItems: "center",
                    }}
                  >
                    <X size={12} />
                  </button>
                </Badge>
              );
            })
          )}
        </div>

        <div className="detail-actions" style={{ justifyContent: "flex-end" }}>
          {selectedRegions.length > 0 ? (
            <Button
              type="button"
              variant="secondary"
              size="sm"
              onClick={() => {
                setRegionDirty(true);
                setSelectedRegions([]);
              }}
            >
              {t("清空")}
            </Button>
          ) : null}
          <Button
            type="button"
            size="sm"
            disabled={saveRegionsMutation.isPending}
            onClick={() => saveRegionsMutation.mutate()}
          >
            {saveRegionsMutation.isPending ? t("保存中...") : t("保存地区黑名单")}
          </Button>
        </div>
      </Card>

      {/* 卡片二：全局出口 IP / CIDR 黑名单 */}
      <Card
        className="platform-cards-container platform-directory-card"
        style={{ display: "flex", flexDirection: "column", gap: "1rem" }}
      >
        <div className="list-card-header">
          <div>
            <h3 style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
              {t("全局出口 IP / CIDR 黑名单")}
              <Badge variant={items.length > 0 ? "danger" : "neutral"}>{items.length}</Badge>
              <Badge variant={ipBlacklistEnabled ? "success" : "warning"}>
                {ipBlacklistEnabled ? t("生效中") : t("已临时放开")}
              </Badge>
            </h3>
            <p>{t("按真实出口 IP 或 CIDR 全局屏蔽节点，对所有平台立即生效，支持热加载 blocked-ips.txt。")}</p>
          </div>
          <div className="detail-actions">
            <label className="subscription-switch-label" style={{ gap: 8, marginRight: 6 }}>
              <Switch
                checked={ipBlacklistEnabled}
                disabled={toggleBlacklistMutation.isPending}
                onChange={(e) => toggleBlacklistMutation.mutate({ ip_enabled: e.target.checked })}
              />
              <span>{t("IP 黑名单生效")}</span>
            </label>
            <Button variant="secondary" size="sm" onClick={handleOpenBulkModal}>
              <FileEdit size={14} />
              {t("批量编辑")}
            </Button>
            <Button
              variant="danger"
              size="sm"
              onClick={handleClearAll}
              disabled={!items.length || clearMutation.isPending}
            >
              <Trash2 size={14} />
              {t("清空")}
            </Button>
          </div>
        </div>

        <form onSubmit={handleQuickSubmit} className="form-grid single-column">
          <div className="field-group">
            <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", flexWrap: "wrap", gap: 8 }}>
              <label className="field-label" htmlFor="blocked-ips-quick-input" style={{ margin: 0 }}>
                {t("快速拉黑出口 IP")}
              </label>
              <label className="subscription-switch-label" style={{ gap: 8 }}>
                <Switch checked={evictLeases} onChange={(e) => setEvictLeases(e.target.checked)} />
                <span>{t("同时释放已绑定租约")}</span>
              </label>
            </div>
            <Textarea
              id="blocked-ips-quick-input"
              rows={3}
              value={quickInput}
              onChange={(e) => setQuickInput(e.target.value)}
              placeholder={t("输入一个或多个 IP / CIDR（每行或逗号分隔），例如：\n1.2.3.4\n203.0.113.0/24")}
            />
          </div>

          <div className="detail-actions" style={{ justifyContent: "flex-end" }}>
            <Button type="submit" size="sm" disabled={addMutation.isPending || !quickInput.trim()}>
              <Plus size={14} />
              {addMutation.isPending ? t("提交中...") : t("加入黑名单")}
            </Button>
          </div>
        </form>

        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12, flexWrap: "wrap" }}>
          <div style={{ position: "relative", minWidth: 240, flex: "0 1 320px" }}>
            <Search
              size={14}
              style={{ position: "absolute", left: 10, top: "50%", transform: "translateY(-50%)", opacity: 0.55, pointerEvents: "none" }}
            />
            <Input
              style={{ paddingLeft: 30 }}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("搜索黑名单 IP / CIDR")}
            />
          </div>
          <span className="muted" style={{ fontSize: 13 }}>
            {t("共 {{count}} 条", { count: items.length })}
          </span>
        </div>

        {items.length > 0 ? (
          <>
            <DataTable data={pagedItems} columns={columns} getRowId={(row) => row.entry} />
            <OffsetPagination
              page={safeIpPage}
              totalPages={ipTotalPages}
              totalItems={items.length}
              pageSize={ipPageSize}
              pageSizeOptions={TABLE_PAGE_SIZE_OPTIONS}
              onPageChange={setIpPage}
              onPageSizeChange={(next) => {
                setIpPageSize(next);
                setIpPage(0);
              }}
            />
          </>
        ) : (
          <div className="empty-state">
            <Sparkles size={16} />
            <p>{listQuery.isLoading ? t("加载中...") : t("暂无黑名单 IP")}</p>
          </div>
        )}
      </Card>

      {/* 卡片二·五：全局出口 IP / CIDR 白名单 */}
      <Card
        className="platform-cards-container platform-directory-card"
        style={{ display: "flex", flexDirection: "column", gap: "1rem" }}
      >
        <div className="list-card-header">
          <div>
            <h3 style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
              {t("全局出口 IP / CIDR 白名单")}
              <Badge variant={allowedItems.length > 0 ? "success" : "neutral"}>{allowedItems.length}</Badge>
            </h3>
            <p>{t("白名单优先级高于全局 IP / 地区黑名单，且高风险扫描自动跳过不拉黑（持久化于 allowed-ips.txt）。")}</p>
          </div>
          <div className="detail-actions">
            <Button
              variant="danger"
              size="sm"
              onClick={() => {
                if (!allowedItems.length) return;
                if (!window.confirm(t("确认清空全部白名单 IP 吗？"))) return;
                clearAllowedMutation.mutate();
              }}
              disabled={!allowedItems.length || clearAllowedMutation.isPending}
            >
              <Trash2 size={14} />
              {t("清空")}
            </Button>
          </div>
        </div>

        <form
          onSubmit={(e) => {
            e.preventDefault();
            addAllowedMutation.mutate();
          }}
          className="form-grid single-column"
        >
          <div className="field-group">
            <label className="field-label" htmlFor="allowed-ips-quick-input">
              {t("快速加白出口 IP")}
            </label>
            <Textarea
              id="allowed-ips-quick-input"
              rows={2}
              value={allowedQuickInput}
              onChange={(e) => setAllowedQuickInput(e.target.value)}
              placeholder={t("输入一个或多个 IP / CIDR（每行或逗号分隔），例如：\n1.2.3.4\n203.0.113.0/24")}
            />
          </div>
          <div className="detail-actions" style={{ justifyContent: "flex-end" }}>
            <Button type="submit" size="sm" disabled={addAllowedMutation.isPending || !allowedQuickInput.trim()}>
              <Plus size={14} />
              {addAllowedMutation.isPending ? t("提交中...") : t("加入白名单")}
            </Button>
          </div>
        </form>

        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12, flexWrap: "wrap" }}>
          <div style={{ position: "relative", minWidth: 240, flex: "0 1 320px" }}>
            <Search
              size={14}
              style={{ position: "absolute", left: 10, top: "50%", transform: "translateY(-50%)", opacity: 0.55, pointerEvents: "none" }}
            />
            <Input
              style={{ paddingLeft: 30 }}
              value={allowedSearch}
              onChange={(e) => setAllowedSearch(e.target.value)}
              placeholder={t("搜索白名单 IP / CIDR")}
            />
          </div>
          <span className="muted" style={{ fontSize: 13 }}>
            {t("共 {{count}} 条", { count: allowedItems.length })}
          </span>
        </div>

        {allowedItems.length > 0 ? (
          <>
            <DataTable data={pagedAllowedItems} columns={allowedColumns} getRowId={(row) => row.entry} />
            <OffsetPagination
              page={safeAllowedPage}
              totalPages={allowedTotalPages}
              totalItems={allowedItems.length}
              pageSize={allowedPageSize}
              pageSizeOptions={TABLE_PAGE_SIZE_OPTIONS}
              onPageChange={setAllowedPage}
              onPageSizeChange={(next) => {
                setAllowedPageSize(next);
                setAllowedPage(0);
              }}
            />
          </>
        ) : (
          <div className="empty-state">
            <Sparkles size={16} />
            <p>{allowedQuery.isLoading ? t("加载中...") : t("暂无白名单 IP")}</p>
          </div>
        )}
      </Card>

      {/* 卡片三：高风险 IP 自动扫描 */}
      <Card
        className="platform-cards-container platform-directory-card"
        style={{ display: "flex", flexDirection: "column", gap: "1rem" }}
      >
        <div className="list-card-header">
          <div>
            <h3 style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
              {t("高风险 IP 自动扫描")}
              <Badge variant={riskForm.enabled ? "success" : "neutral"}>
                {riskForm.enabled ? t("定时已开启") : t("定时已关闭")}
              </Badge>
              {riskStatus?.running ? (
                <Badge variant="warning">{t("扫描中")}</Badge>
              ) : null}
            </h3>
            <p>{t("定时检测节点池出口 IP 风险分（7 天本地缓存防限流），命中阈值可自动加入全局黑名单。")}</p>
          </div>
          <div className="detail-actions">
            <Button
              variant="secondary"
              size="sm"
              disabled={scanNowMutation.isPending || riskStatus?.running}
              onClick={() => scanNowMutation.mutate()}
            >
              <RefreshCw size={14} className={riskStatus?.running ? "spin" : undefined} />
              {riskStatus?.running ? t("扫描中...") : t("立即扫描")}
            </Button>
          </div>
        </div>

        <form
          className="form-grid platform-config-form"
          onSubmit={(e) => {
            e.preventDefault();
            saveRiskMutation.mutate();
          }}
        >
          <div className="field-group">
            <label className="field-label" htmlFor="risk-provider">
              {t("检测数据源")}
            </label>
            <Select
              id="risk-provider"
              value={riskForm.provider}
              onChange={(e) => {
                setRiskDirty(true);
                setRiskForm((prev) => ({ ...prev, provider: e.target.value }));
              }}
            >
              {riskProviders.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
            {selectedProviderMeta?.description ? (
              <p className="muted" style={{ marginTop: 4, fontSize: 12 }}>
                {selectedProviderMeta.description}
              </p>
            ) : null}
          </div>

          <div className="field-group">
            <label className="field-label" htmlFor="risk-threshold">
              {t("风险分阈值 (1-100)")}
            </label>
            <Input
              id="risk-threshold"
              type="number"
              min={1}
              max={100}
              value={riskNumDraft.threshold}
              onChange={(e) => {
                setRiskDirty(true);
                setRiskNumDraft((prev) => ({ ...prev, threshold: e.target.value }));
              }}
            />
          </div>

          <div className="field-group">
            <label className="field-label" htmlFor="risk-interval">
              {t("扫描间隔（分钟）")}
            </label>
            <Input
              id="risk-interval"
              type="number"
              min={5}
              max={1440}
              value={riskNumDraft.scan_interval_minutes}
              onChange={(e) => {
                setRiskDirty(true);
                setRiskNumDraft((prev) => ({ ...prev, scan_interval_minutes: e.target.value }));
              }}
            />
          </div>

          <div className="field-group">
            <label className="field-label" htmlFor="risk-max-cache">
              {t("缓存上限（条数，0 表示不限）")}
            </label>
            <Input
              id="risk-max-cache"
              type="number"
              min={0}
              value={riskNumDraft.max_cache_entries}
              onChange={(e) => {
                setRiskDirty(true);
                setRiskNumDraft((prev) => ({ ...prev, max_cache_entries: e.target.value }));
              }}
            />
          </div>

          {riskForm.provider === "proxycheck" ||
          riskForm.provider === "both" ||
          riskForm.provider === "blocklists_both" ? (
            <div className="field-group">
              <label className="field-label" htmlFor="risk-proxycheck-key">
                {t("ProxyCheck API Key（可选）")}
                {countAPIKeys(riskForm.proxycheck_api_key) > 0 ? (
                  <span className="muted" style={{ marginLeft: 6, fontWeight: 400, fontSize: 12 }}>
                    ({t("已配 {{count}} 个，自动轮询", { count: countAPIKeys(riskForm.proxycheck_api_key) })})
                  </span>
                ) : null}
              </label>
              <Textarea
                id="risk-proxycheck-key"
                rows={2}
                spellCheck={false}
                autoComplete="off"
                style={{ fontFamily: "monospace", fontSize: 12 }}
                value={riskForm.proxycheck_api_key || ""}
                placeholder={t("留空走免 Key；支持填多个 Key（逗号或换行分隔，自动轮询与限流切换）")}
                onChange={(e) => {
                  setRiskDirty(true);
                  setRiskForm((prev) => ({ ...prev, proxycheck_api_key: e.target.value }));
                }}
              />
            </div>
          ) : null}

          {riskForm.provider === "ipapi" ||
          riskForm.provider === "both" ||
          riskForm.provider === "blocklists_both" ? (
            <div className="field-group">
              <label className="field-label" htmlFor="risk-ipapi-key">
                {riskForm.provider === "ipapi"
                  ? t("ipapi.is API Key（必填）")
                  : t("ipapi.is API Key（可选，填写自动加入交叉）")}
                {countAPIKeys(riskForm.ipapi_api_key) > 0 ? (
                  <span className="muted" style={{ marginLeft: 6, fontWeight: 400, fontSize: 12 }}>
                    ({t("已配 {{count}} 个，自动轮询", { count: countAPIKeys(riskForm.ipapi_api_key) })})
                  </span>
                ) : null}
              </label>
              <Textarea
                id="risk-ipapi-key"
                rows={2}
                spellCheck={false}
                autoComplete="off"
                style={{ fontFamily: "monospace", fontSize: 12 }}
                value={riskForm.ipapi_api_key || ""}
                placeholder={t("免费 Key 1000 次/天；支持填多个 Key（逗号或换行分隔，自动轮询）")}
                onChange={(e) => {
                  setRiskDirty(true);
                  setRiskForm((prev) => ({ ...prev, ipapi_api_key: e.target.value }));
                }}
              />
            </div>
          ) : null}

          {riskForm.provider === "abuseipdb" ||
          riskForm.provider === "both" ||
          riskForm.provider === "blocklists_both" ? (
            <div className="field-group">
              <label className="field-label" htmlFor="risk-abuseipdb-key">
                {riskForm.provider === "abuseipdb"
                  ? t("AbuseIPDB API Key（必填）")
                  : t("AbuseIPDB API Key（可选，填写自动加入交叉）")}
                {countAPIKeys(riskForm.abuseipdb_api_key) > 0 ? (
                  <span className="muted" style={{ marginLeft: 6, fontWeight: 400, fontSize: 12 }}>
                    ({t("已配 {{count}} 个，自动轮询", { count: countAPIKeys(riskForm.abuseipdb_api_key) })})
                  </span>
                ) : null}
              </label>
              <Textarea
                id="risk-abuseipdb-key"
                rows={2}
                spellCheck={false}
                autoComplete="off"
                style={{ fontFamily: "monospace", fontSize: 12 }}
                value={riskForm.abuseipdb_api_key || ""}
                placeholder={t("免费 Key 1000 次/天；支持填多个 Key（逗号或换行分隔，自动轮询）")}
                onChange={(e) => {
                  setRiskDirty(true);
                  setRiskForm((prev) => ({ ...prev, abuseipdb_api_key: e.target.value }));
                }}
              />
            </div>
          ) : null}

          <div className="field-group">
            <label className="field-label" htmlFor="risk-proxy-platform">
              {t("借道代理平台")}
            </label>
            <Select
              id="risk-proxy-platform"
              value={riskForm.proxy_platform_id}
              disabled={!riskForm.proxy_on_rate_limit}
              onChange={(e) => {
                setRiskDirty(true);
                setRiskForm((prev) => ({ ...prev, proxy_platform_id: e.target.value }));
              }}
            >
              <option value="">{t("全部健康节点（不限平台）")}</option>
              {availablePlatforms.map((pf) => (
                <option key={pf.id} value={pf.id}>
                  {pf.name} ({pf.routable_node_count})
                </option>
              ))}
            </Select>
            <p className="muted" style={{ marginTop: 4, fontSize: 12 }}>
              {riskForm.proxy_on_rate_limit
                ? t("直连触发限流时，自动从所选平台随机挑健康节点换 IP 重试。")
                : t("开启「限流时走代理池换 IP」后生效。")}
            </p>
          </div>

          <div className="field-group">
            <label className="field-label" htmlFor="risk-ip-lookup-site">
              {t("IP 详查外链")}
            </label>
            <Select
              id="risk-ip-lookup-site"
              value={riskForm.ip_lookup_site || "ipfinal"}
              onChange={(e) => {
                setRiskDirty(true);
                setRiskForm((prev) => ({ ...prev, ip_lookup_site: e.target.value }));
              }}
            >
              <option value="off">{t("关闭（不展示外链）")}</option>
              {IP_LOOKUP_SITES.map((site) => (
                <option key={site.id} value={site.id}>
                  {site.label}
                </option>
              ))}
              <option value="custom">{t("自定义 URL 模板")}</option>
            </Select>
            <p className="muted" style={{ marginTop: 4, fontSize: 12 }}>
              {t("节点池与黑名单/风险结果列表点击 IP 时跳转的第三方详查站。")}
            </p>
          </div>

          {riskForm.ip_lookup_site === "custom" ? (
            <div className="field-group">
              <label className="field-label" htmlFor="risk-ip-lookup-custom-url">
                {t("自定义详查 URL 模板")}
              </label>
              <Input
                id="risk-ip-lookup-custom-url"
                type="url"
                value={riskForm.ip_lookup_custom_url || ""}
                placeholder="https://ipinfo.io/{ip}"
                onChange={(e) => {
                  setRiskDirty(true);
                  setRiskForm((prev) => ({ ...prev, ip_lookup_custom_url: e.target.value }));
                }}
              />
              <p className="muted" style={{ marginTop: 4, fontSize: 12 }}>
                {t("使用 {ip} 作为 IP 占位符，例如 https://ipinfo.io/{ip}。")}
              </p>
            </div>
          ) : null}

          <div
            style={{
              gridColumn: "1 / -1",
              display: "grid",
              gridTemplateColumns: "repeat(auto-fit, minmax(260px, 1fr))",
              gap: 12,
            }}
          >
            <div className="subscription-switch-item">
              <label className="subscription-switch-label" htmlFor="risk-enabled">
                <span>{t("启用定时自动扫描")}</span>
              </label>
              <Switch
                id="risk-enabled"
                checked={riskForm.enabled}
                onChange={(e) => {
                  setRiskDirty(true);
                  setRiskForm((prev) => ({ ...prev, enabled: e.target.checked }));
                }}
              />
            </div>

            <div className="subscription-switch-item">
              <label className="subscription-switch-label" htmlFor="risk-auto-block">
                <span>{t("命中阈值自动拉黑")}</span>
              </label>
              <Switch
                id="risk-auto-block"
                checked={riskForm.auto_block}
                onChange={(e) => {
                  setRiskDirty(true);
                  setRiskForm((prev) => ({ ...prev, auto_block: e.target.checked }));
                }}
              />
            </div>

            <div className="subscription-switch-item">
              <label className="subscription-switch-label" htmlFor="risk-evict-leases">
                <span>{t("拉黑时释放旧租约")}</span>
              </label>
              <Switch
                id="risk-evict-leases"
                checked={riskForm.evict_leases}
                onChange={(e) => {
                  setRiskDirty(true);
                  setRiskForm((prev) => ({ ...prev, evict_leases: e.target.checked }));
                }}
              />
            </div>

            <div className="subscription-switch-item">
              <label className="subscription-switch-label" htmlFor="risk-proxy-on-limit">
                <span>{t("限流时走代理池换 IP")}</span>
              </label>
              <Switch
                id="risk-proxy-on-limit"
                checked={riskForm.proxy_on_rate_limit}
                onChange={(e) => {
                  setRiskDirty(true);
                  setRiskForm((prev) => ({ ...prev, proxy_on_rate_limit: e.target.checked }));
                }}
              />
            </div>
          </div>

          <div className="platform-config-actions">
            <Button type="submit" size="sm" disabled={saveRiskMutation.isPending}>
              {saveRiskMutation.isPending ? t("保存中...") : t("保存扫描配置")}
            </Button>
          </div>
        </form>

        {riskStatus?.running && riskStatus.current_total > 0 ? (() => {
          const pct = Math.min(100, Math.round((riskStatus.current_done / riskStatus.current_total) * 100));
          return (
            <div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
              <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", fontSize: 12, gap: 8, flexWrap: "wrap" }}>
                <span className="muted">
                  {t("正在扫描：{{done}} / {{total}}（{{pct}}%，剩余 {{remaining}} 个）", {
                    done: riskStatus.current_done,
                    total: riskStatus.current_total,
                    pct,
                    remaining: riskStatus.current_remaining,
                  })}
                </span>
                {riskStatus.current_ip ? (
                  <code style={{ fontSize: 12 }}>{riskStatus.current_ip}</code>
                ) : null}
              </div>
              <div
                style={{
                  width: "100%",
                  height: 6,
                  borderRadius: 999,
                  background: "var(--border-subtle, #e2e8f0)",
                  overflow: "hidden",
                }}
              >
                <div
                  style={{
                    width: `${pct}%`,
                    height: "100%",
                    borderRadius: 999,
                    background: "var(--accent, #2563eb)",
                    transition: "width 0.3s ease",
                  }}
                />
              </div>
            </div>
          );
        })() : null}

        {riskStatus ? (
          <div style={{ display: "flex", flexDirection: "column", gap: 10, fontSize: 13 }}>
            <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", flexWrap: "wrap", gap: 8 }}>
              <div style={{ display: "inline-flex", alignItems: "center", gap: 12, flexWrap: "wrap" }}>
                <span className="muted">
                  {t("已缓存 {{cached}} 个 IP · 高风险 {{high}} 个 · 当前命中 {{shown}} 个", {
                    cached: riskStatus.cached_count,
                    high: riskStatus.high_risk_count,
                    shown: filteredRiskResults.length,
                  })}
                </span>
                <label className="subscription-switch-label" style={{ gap: 6 }}>
                  <Switch
                    checked={riskHighOnly}
                    onChange={(e) => {
                      setRiskHighOnly(e.target.checked);
                      setRiskPage(0);
                    }}
                  />
                  <span>{t("仅看高风险")}</span>
                </label>
              </div>
              {riskStatus.last_scan_at ? (
                <span className="muted">
                  {t("最近扫描：{{time}}（新测 {{checked}}，自动拉黑 {{blocked}}）", {
                    time: formatRelativeTime(riskStatus.last_scan_at),
                    checked: riskStatus.last_scan_checked,
                    blocked: riskStatus.last_scan_blocked,
                  })}
                </span>
              ) : null}
            </div>

            <div
              style={{
                display: "grid",
                gridTemplateColumns: "repeat(auto-fit, minmax(170px, 1fr))",
                gap: 8,
                alignItems: "center",
              }}
            >
              <div style={{ position: "relative" }}>
                <Search
                  size={14}
                  style={{ position: "absolute", left: 10, top: "50%", transform: "translateY(-50%)", opacity: 0.55, pointerEvents: "none" }}
                />
                <Input
                  style={{ paddingLeft: 30 }}
                  value={riskSearch}
                  onChange={(e) => {
                    setRiskSearch(e.target.value);
                    setRiskPage(0);
                  }}
                  placeholder={t("搜索 IP / 地区 / 黑名单 / 订阅")}
                />
              </div>

              <Select
                aria-label={t("按类型筛选")}
                value={riskTagFilter}
                onChange={(e) => {
                  const next = e.target.value as typeof riskTagFilter;
                  setRiskTagFilter(next);
                  if (next === "home_all" || next === "residential" || next === "mobile") {
                    setRiskHighOnly(false);
                  }
                  setRiskPage(0);
                }}
              >
                <option value="all">{t("全部类型")}</option>
                <option value="home_all">{t("家宽（住宅 + 移动）")}</option>
                <option value="residential">{t("仅住宅 (residential)")}</option>
                <option value="mobile">{t("仅移动 (mobile)")}</option>
                <option value="datacenter">{t("机房 (datacenter)")}</option>
                <option value="proxy">{t("代理标记 (proxy)")}</option>
              </Select>

              <SearchableSelect
                value={riskRegionFilter}
                options={riskRegionOptions}
                placeholder={t("全部国家/地区")}
                searchPlaceholder={t("搜索国家或代码...")}
                onChange={(val) => {
                  setRiskRegionFilter(val);
                  setRiskPage(0);
                }}
              />

              <SearchableSelect
                value={riskSubFilter}
                options={riskSubOptions}
                placeholder={t("全部订阅")}
                searchPlaceholder={t("搜索订阅名称...")}
                onChange={(val) => {
                  setRiskSubFilter(val);
                  setRiskPage(0);
                }}
              />

              <Select
                aria-label={t("排序方式")}
                value={riskSortBy}
                onChange={(e) => {
                  const next = e.target.value as typeof riskSortBy;
                  setRiskSortBy(next);
                  if (next === "score_asc") {
                    setRiskHighOnly(false);
                  }
                  setRiskPage(0);
                }}
              >
                <option value="score_desc">{t("风险分：从高到低")}</option>
                <option value="score_asc">{t("风险分：从低到高（纯净优先）")}</option>
                <option value="checked_desc">{t("最近检测优先")}</option>
              </Select>
            </div>
          </div>
        ) : null}

        {filteredRiskResults.length > 0 ? (
          <>
            <DataTable data={pagedRiskResults} columns={riskColumns} getRowId={(row) => row.ip} />
            <OffsetPagination
              page={safeRiskPage}
              totalPages={riskTotalPages}
              totalItems={filteredRiskResults.length}
              pageSize={riskPageSize}
              pageSizeOptions={TABLE_PAGE_SIZE_OPTIONS}
              onPageChange={setRiskPage}
              onPageSizeChange={(next) => {
                setRiskPageSize(next);
                setRiskPage(0);
              }}
            />
          </>
        ) : (
          <div className="empty-state">
            <Sparkles size={16} />
            <p>{t("暂无符合条件的检测记录")}</p>
          </div>
        )}
      </Card>

      {/* 卡片四：自动家宽平台筛选 (*_home) */}
      <Card
        className="platform-cards-container platform-directory-card"
        style={{ display: "flex", flexDirection: "column", gap: "1rem" }}
      >
        <div className="list-card-header">
          <div>
            <h3 style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
              {t("自动家宽平台筛选")}
              <Badge variant={resForm.enabled ? "success" : "neutral"}>
                {resForm.enabled ? t("自动建平台已开启") : t("仅过滤已有 {{suffix}}", { suffix: resForm.suffix || "_home" })}
              </Badge>
            </h3>
            <p>
              {t("自动为已有单国家平台（如 hk / us / jp）及额外指定国家生成 <国家>{{suffix}} 平台，仅路由住宅/家宽节点，风险升高或失效时自动淘汰并清理旧租约。", {
                suffix: resForm.suffix || "_home",
              })}
            </p>
          </div>
          <div className="detail-actions">
            <Button
              variant="secondary"
              size="sm"
              disabled={syncResidentialMutation.isPending}
              onClick={() => syncResidentialMutation.mutate()}
            >
              <RefreshCw size={14} className={syncResidentialMutation.isPending ? "spin" : undefined} />
              {syncResidentialMutation.isPending ? t("同步中...") : t("立即同步")}
            </Button>
          </div>
        </div>

        <form
          className="form-grid platform-config-form"
          onSubmit={(e) => {
            e.preventDefault();
            saveResidentialMutation.mutate();
          }}
        >
          <div className="field-group">
            <label className="field-label" htmlFor="res-suffix">
              {t("家宽平台命名后缀")}
            </label>
            <Input
              id="res-suffix"
              value={resForm.suffix}
              placeholder="_home"
              onChange={(e) => {
                setResDirty(true);
                setResForm((prev) => ({ ...prev, suffix: e.target.value }));
              }}
            />
            <p className="muted" style={{ marginTop: 4, fontSize: 12 }}>
              {t("按「国家代码 + 后缀」命名（如 hk_home、us_home），任意匹配该后缀的平台都会自动启用家宽过滤。")}
            </p>
          </div>

          <div className="field-group">
            <label className="field-label" htmlFor="res-max-score">
              {t("最高允许风险分 (0-100)")}
            </label>
            <Input
              id="res-max-score"
              type="number"
              min={0}
              max={100}
              value={resMaxScoreDraft}
              onChange={(e) => {
                setResDirty(true);
                setResMaxScoreDraft(e.target.value);
              }}
            />
            <p className="muted" style={{ marginTop: 4, fontSize: 12 }}>
              {t("已扫描的住宅 IP 若风险分超过此值，将自动从家宽平台淘汰。")}
            </p>
          </div>

          <div className="field-group" style={{ gridColumn: "1 / -1" }}>
            <label className="field-label">{t("额外指定家宽国家/地区（可选）")}</label>
            <div style={{ maxWidth: 360 }}>
              <SearchableSelect
                value=""
                options={regionSelectOptions.filter((opt) => !resForm.extra_regions.includes(opt.value))}
                placeholder={t("默认跟随已有国家平台；可在此追加其他国家...")}
                searchPlaceholder={t("输入国家/地区名称或代码（如 澳洲 / AU）")}
                onChange={(val) => {
                  if (!val || resForm.extra_regions.includes(val)) return;
                  setResDirty(true);
                  setResForm((prev) => ({
                    ...prev,
                    extra_regions: [...prev.extra_regions, val].sort(),
                  }));
                }}
              />
            </div>
            {resForm.extra_regions.length > 0 ? (
              <div style={{ display: "flex", flexWrap: "wrap", gap: 8, marginTop: 8 }}>
                {resForm.extra_regions.map((code) => {
                  const upper = code.toUpperCase();
                  const flag =
                    upper.length === 2 && /^[A-Z]{2}$/.test(upper)
                      ? String.fromCodePoint(...[...upper].map((c) => c.charCodeAt(0) + 127397)) + " "
                      : "";
                  return (
                    <Badge key={code} variant="neutral" style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
                      <span>
                        {flag}
                        {getRegionName(code)}
                      </span>
                      <button
                        type="button"
                        onClick={() => {
                          setResDirty(true);
                          setResForm((prev) => ({
                            ...prev,
                            extra_regions: prev.extra_regions.filter((r) => r !== code),
                          }));
                        }}
                        style={{ background: "none", border: 0, cursor: "pointer", padding: 0, color: "inherit", lineHeight: 1 }}
                        aria-label={t("移除")}
                      >
                        ×
                      </button>
                    </Badge>
                  );
                })}
              </div>
            ) : null}
          </div>

          <div
            style={{
              gridColumn: "1 / -1",
              display: "grid",
              gridTemplateColumns: "repeat(auto-fit, minmax(240px, 1fr))",
              gap: 12,
            }}
          >
            <div className="subscription-switch-item">
              <label className="subscription-switch-label" htmlFor="res-enabled">
                <span>{t("启用自动创建家宽平台")}</span>
              </label>
              <Switch
                id="res-enabled"
                checked={resForm.enabled}
                onChange={(e) => {
                  setResDirty(true);
                  setResForm((prev) => ({ ...prev, enabled: e.target.checked }));
                }}
              />
            </div>

            <div className="subscription-switch-item">
              <label className="subscription-switch-label" htmlFor="res-include-mobile">
                <span>{t("包含移动网络（4G/5G）")}</span>
              </label>
              <Switch
                id="res-include-mobile"
                checked={resForm.include_mobile}
                onChange={(e) => {
                  setResDirty(true);
                  setResForm((prev) => ({ ...prev, include_mobile: e.target.checked }));
                }}
              />
            </div>

            <div className="subscription-switch-item">
              <label className="subscription-switch-label" htmlFor="res-exclude-proxy">
                <span>{t("排除代理标记节点")}</span>
              </label>
              <Switch
                id="res-exclude-proxy"
                checked={resForm.exclude_proxy}
                onChange={(e) => {
                  setResDirty(true);
                  setResForm((prev) => ({ ...prev, exclude_proxy: e.target.checked }));
                }}
              />
            </div>
          </div>

          <div className="platform-config-actions">
            <Button type="submit" size="sm" disabled={saveResidentialMutation.isPending}>
              {saveResidentialMutation.isPending ? t("保存中...") : t("保存家宽配置")}
            </Button>
          </div>
        </form>

        {(residentialQuery.data?.platforms?.length ?? 0) > 0 ? (
          <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
            <span className="muted" style={{ fontSize: 12 }}>
              {t("当前托管的家宽平台（共 {{count}} 个）", { count: residentialQuery.data?.platforms.length ?? 0 })}
            </span>
            <div style={{ display: "flex", flexWrap: "wrap", gap: 8 }}>
              {(residentialQuery.data?.platforms ?? []).map((item) => {
                const upper = (item.region || "").toUpperCase();
                const flag =
                  upper.length === 2 && /^[A-Z]{2}$/.test(upper)
                    ? String.fromCodePoint(...[...upper].map((c) => c.charCodeAt(0) + 127397)) + " "
                    : "";
                return (
                  <Badge
                    key={item.id}
                    variant={item.routable_node_count > 0 ? "success" : "neutral"}
                    style={{ padding: "5px 10px", fontSize: 12 }}
                  >
                    {flag}
                    {item.name} · {item.routable_node_count} {t("节点")} / {item.unique_egress_ip_count} IP
                  </Badge>
                );
              })}
            </div>
          </div>
        ) : (
          <p className="muted" style={{ fontSize: 12, margin: 0 }}>
            {t("开启「启用自动创建家宽平台」并保存后，将为已有国家平台中有纯净家宽节点的国家自动创建对应后缀（{{suffix}}）的家宽平台。", {
              suffix: resForm.suffix || "_home",
            })}
          </p>
        )}
      </Card>

      {bulkModalOpen ? (
        <div className="modal-overlay" role="dialog" aria-modal="true" onClick={() => setBulkModalOpen(false)}>
          <Card className="modal-card" style={{ maxWidth: 560, width: "100%" }} onClick={(e) => e.stopPropagation()}>
            <div className="modal-header">
              <div>
                <h3>{t("批量编辑 IP 黑名单")}</h3>
                <p>{t("每行一个 IP 或 CIDR，保存后将整份覆盖当前黑名单并重建所有平台路由视图。")}</p>
              </div>
              <Button variant="ghost" size="sm" onClick={() => setBulkModalOpen(false)} aria-label={t("关闭")}>
                <X size={16} />
              </Button>
            </div>
            <div className="form-grid single-column" style={{ marginTop: 12 }}>
              <div className="field-group">
                <Textarea
                  rows={12}
                  value={bulkText}
                  onChange={(e) => setBulkText(e.target.value)}
                  placeholder={"1.2.3.4\n203.0.113.0/24"}
                />
              </div>
              <div className="detail-actions" style={{ justifyContent: "flex-end" }}>
                <Button variant="secondary" size="sm" onClick={() => setBulkModalOpen(false)}>
                  {t("取消")}
                </Button>
                <Button size="sm" onClick={() => replaceMutation.mutate()} disabled={replaceMutation.isPending}>
                  {replaceMutation.isPending ? t("保存中...") : t("覆盖保存")}
                </Button>
              </div>
            </div>
          </Card>
        </div>
      ) : null}
    </section>
  );
}
