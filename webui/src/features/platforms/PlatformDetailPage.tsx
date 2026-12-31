import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ColumnDef } from "@tanstack/react-table";
import { AlertTriangle, ArrowLeft, Info, RefreshCw, Search, Sparkles, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";
import { useForm } from "react-hook-form";
import { useLocation, useNavigate, useParams } from "react-router-dom";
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
import { readPageSize, savePageSize } from "../../lib/page-size";
import { formatDateTime, formatGoDuration, formatRelativeTime } from "../../lib/time";
import {
  clearAllPlatformLeases,
  clearPlatformFixedEgressIP,
  deletePlatform,
  deletePlatformLease,
  getPlatform,
  getPlatformFixedEgressIP,
  listPlatformLeases,
  resetPlatform,
  setPlatformFixedEgressIP,
  updatePlatform,
} from "./api";
import {
  allocationPolicies,
  allocationPolicyLabel,
  emptyAccountBehaviorLabel,
  emptyAccountBehaviors,
  missActionLabel,
  missActions,
} from "./constants";
import {
  defaultPlatformFormValues,
  platformFormSchema,
  platformNameRuleHint,
  platformToFormValues,
  toPlatformUpdateInput,
  type PlatformFormValues,
} from "./formModel";
import { PlatformAccessPanel } from "./PlatformAccessPanel";
import { PlatformMonitorPanel } from "./PlatformMonitorPanel";
import type { PlatformLease } from "./types";

type PlatformDetailTab = "monitor" | "access" | "config" | "ops";

const ZERO_UUID = "00000000-0000-0000-0000-000000000000";
const LEASE_MANAGEMENT_ANCHOR = "platform-lease-management";
const LEASE_SEARCH_DEBOUNCE_MS = 300;
const LEASE_PAGE_SIZE_OPTIONS = [10, 25, 50, 100] as const;
const DETAIL_TABS: Array<{ key: PlatformDetailTab; label: string; hint: string }> = [
  { key: "monitor", label: "监控", hint: "平台运行态趋势和快照" },
  { key: "access", label: "接入", hint: "复制正向/反向代理地址" },
  { key: "config", label: "配置", hint: "过滤规则与分配策略" },
  { key: "ops", label: "运维", hint: "重置、清租约、删除操作" },
];

export function PlatformDetailPage() {
  const { t } = useI18n();
  const { platformId = "" } = useParams();
  const location = useLocation();
  const navigate = useNavigate();
  const [activeTab, setActiveTab] = useState<PlatformDetailTab>("monitor");
  const [leasePage, setLeasePage] = useState(0);
  const [leasePageSize, setLeasePageSize] = useState<number>(() => readPageSize("platform-leases", LEASE_PAGE_SIZE_OPTIONS, LEASE_PAGE_SIZE_OPTIONS[0]));
  const [leaseSearch, setLeaseSearch] = useState("");
  const [debouncedLeaseSearch, setDebouncedLeaseSearch] = useState("");
  const [fixedIPInput, setFixedIPInput] = useState("");
  const [fixedIPFallback, setFixedIPFallback] = useState(true);
  const { toasts, showToast, dismissToast } = useToast();
  const queryClient = useQueryClient();
  const formatPlatformMutationError = (error: unknown) => {
    const base = formatApiErrorMessage(error, t);
    if (base.includes("name:")) {
      return `${base}；${t(platformNameRuleHint)}`;
    }
    return base;
  };

  const platformQuery = useQuery({
    queryKey: ["platform", platformId],
    queryFn: () => getPlatform(platformId),
    enabled: Boolean(platformId),
    refetchInterval: 30_000,
    placeholderData: (previous) => previous,
  });

  const platform = platformQuery.data ?? null;

  const fixedIPQuery = useQuery({
    queryKey: ["platform-fixed-egress-ip", platformId],
    queryFn: () => getPlatformFixedEgressIP(platformId),
    enabled: Boolean(platformId),
    refetchInterval: 30_000,
  });
  const currentFixedIP = fixedIPQuery.data?.fixed_egress_ip ?? "";
  const currentFixedFallback = fixedIPQuery.data?.fallback_on_failure ?? false;
  const currentFixedFallbackActive = fixedIPQuery.data?.fallback_active ?? false;
  const candidateEgressIPs = fixedIPQuery.data?.available_egress_ips ?? [];

  useEffect(() => {
    setFixedIPInput(currentFixedIP);
    setFixedIPFallback(currentFixedIP ? currentFixedFallback : true);
  }, [currentFixedIP, currentFixedFallback, platformId]);

  const leaseQuery = useQuery({
    queryKey: ["platform-leases", platform?.id, leasePage, leasePageSize, debouncedLeaseSearch],
    queryFn: () => {
      if (!platform) {
        throw new Error("平台不存在或已被删除");
      }
      return listPlatformLeases(platform.id, {
        limit: leasePageSize,
        offset: leasePage * leasePageSize,
        account: debouncedLeaseSearch,
        fuzzy: debouncedLeaseSearch ? true : undefined,
        sort_by: "expiry",
        sort_order: "asc",
      });
    },
    enabled: Boolean(platform?.id) && activeTab === "ops",
    refetchInterval: 30_000,
    placeholderData: (previous) => previous,
  });

  const leasesPage = leaseQuery.data ?? {
    items: [],
    total: 0,
    limit: leasePageSize,
    offset: leasePage * leasePageSize,
  };
  const leases = leasesPage.items;
  const isLeasePageTransitioning = leaseQuery.isFetching && leaseQuery.isPlaceholderData;
  const visibleLeases = isLeasePageTransitioning ? [] : leases;
  const leaseTotalPages = Math.max(1, Math.ceil(leasesPage.total / leasePageSize));

  const editForm = useForm<PlatformFormValues>({
    resolver: zodResolver(platformFormSchema),
    defaultValues: defaultPlatformFormValues,
  });
  const detailEmptyAccountBehavior = editForm.watch("reverse_proxy_empty_account_behavior");

  useEffect(() => {
    if (!platform) {
      return;
    }
    editForm.reset(platformToFormValues(platform));
  }, [platform, editForm]);

  useEffect(() => {
    setLeasePage(0);
    setLeaseSearch("");
    setDebouncedLeaseSearch("");
  }, [platformId]);

  useEffect(() => {
    const timeoutID = window.setTimeout(() => {
      setDebouncedLeaseSearch(leaseSearch.trim());
      setLeasePage(0);
    }, LEASE_SEARCH_DEBOUNCE_MS);
    return () => window.clearTimeout(timeoutID);
  }, [leaseSearch]);

  useEffect(() => {
    const maxPage = Math.max(0, Math.ceil(leasesPage.total / leasePageSize) - 1);
    if (leasePage > maxPage) {
      setLeasePage(maxPage);
    }
  }, [leasePage, leasePageSize, leasesPage.total]);

  useEffect(() => {
    const tab = new URLSearchParams(location.search).get("tab");
    if (tab === "ops" || location.hash === `#${LEASE_MANAGEMENT_ANCHOR}`) {
      setActiveTab("ops");
    }
  }, [location.hash, location.search]);

  useEffect(() => {
    if (activeTab !== "ops" || location.hash !== `#${LEASE_MANAGEMENT_ANCHOR}`) {
      return;
    }

    window.requestAnimationFrame(() => {
      document.getElementById(LEASE_MANAGEMENT_ANCHOR)?.scrollIntoView({ block: "start" });
    });
  }, [activeTab, location.hash]);

  const invalidatePlatform = async (id: string) => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ["platforms"] }),
      queryClient.invalidateQueries({ queryKey: ["platform", id] }),
    ]);
  };

  const updateMutation = useMutation({
    mutationFn: async (formData: PlatformFormValues) => {
      if (!platform) {
        throw new Error("平台不存在或已被删除");
      }

      const updated = await updatePlatform(platform.id, toPlatformUpdateInput(formData));
      const nextFixedIP = fixedIPInput.trim();
      const fixedChanged = nextFixedIP !== currentFixedIP || (nextFixedIP !== "" && fixedIPFallback !== currentFixedFallback);
      if (fixedChanged) {
        if (nextFixedIP === "") {
          await clearPlatformFixedEgressIP(platform.id);
        } else {
          await setPlatformFixedEgressIP(platform.id, nextFixedIP, fixedIPFallback, true);
        }
      }
      return updated;
    },
    onSuccess: async (updated) => {
      await invalidatePlatform(updated.id);
      await queryClient.invalidateQueries({ queryKey: ["platform-fixed-egress-ip", updated.id] });
      editForm.reset(platformToFormValues(updated));
      showToast("success", t("平台 {{name}} 已更新", { name: updated.name }));
    },
    onError: (error) => {
      showToast("error", formatPlatformMutationError(error));
    },
  });

  const resetMutation = useMutation({
    mutationFn: async () => {
      if (!platform) {
        throw new Error("平台不存在或已被删除");
      }
      return resetPlatform(platform.id);
    },
    onSuccess: async (updated) => {
      await invalidatePlatform(updated.id);
      editForm.reset(platformToFormValues(updated));
      showToast("success", t("平台 {{name}} 已重置为默认配置", { name: updated.name }));
    },
    onError: (error) => {
      showToast("error", formatPlatformMutationError(error));
    },
  });

  const clearLeasesMutation = useMutation({
    mutationFn: async () => {
      if (!platform) {
        throw new Error("平台不存在或已被删除");
      }
      await clearAllPlatformLeases(platform.id);
      return platform;
    },
    onSuccess: async (updated) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["platform-monitor"] }),
        queryClient.invalidateQueries({ queryKey: ["platform-leases", updated.id] }),
      ]);
      showToast("success", t("平台 {{name}} 的所有租约已清除", { name: updated.name }));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const releaseLeaseMutation = useMutation({
    mutationFn: async (lease: PlatformLease) => {
      if (!platform) {
        throw new Error("平台不存在或已被删除");
      }
      await deletePlatformLease(platform.id, lease.account);
      return lease;
    },
    onSuccess: async (lease) => {
      if (platform) {
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: ["platform-monitor"] }),
          queryClient.invalidateQueries({ queryKey: ["platform-leases", platform.id] }),
        ]);
      }
      showToast("success", t("账号 {{account}} 的租约已释放", { account: lease.account }));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: async () => {
      if (!platform) {
        throw new Error("平台不存在或已被删除");
      }
      await deletePlatform(platform.id);
      return platform;
    },
    onSuccess: async (deleted) => {
      await queryClient.invalidateQueries({ queryKey: ["platforms"] });
      showToast("success", t("平台 {{name}} 已删除", { name: deleted.name }));
      navigate("/platforms", { replace: true });
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const onEditSubmit = editForm.handleSubmit(async (values) => {
    await updateMutation.mutateAsync(values);
  });

  const handleDelete = async () => {
    if (!platform) {
      return;
    }
    if (platform.id === ZERO_UUID) {
      return;
    }
    const confirmed = window.confirm(t("确认删除平台 {{name}}？该操作不可撤销。", { name: platform.name }));
    if (!confirmed) {
      return;
    }
    await deleteMutation.mutateAsync();
  };

  const handleClearAllLeases = async () => {
    if (!platform) {
      return;
    }
    const confirmed = window.confirm(t("确认清除平台 {{name}} 的所有租约？", { name: platform.name }));
    if (!confirmed) {
      return;
    }
    await clearLeasesMutation.mutateAsync();
  };

  const handleReleaseLease = async (lease: PlatformLease) => {
    const confirmed = window.confirm(t("确认释放账号 {{account}} 的租约？", { account: lease.account }));
    if (!confirmed) {
      return;
    }
    await releaseLeaseMutation.mutateAsync(lease);
  };

  const changeLeasePageSize = (next: number) => {
    savePageSize("platform-leases", next);
    setLeasePageSize(next);
    setLeasePage(0);
  };

  const leaseColumns: ColumnDef<PlatformLease>[] = [
    {
      accessorKey: "account",
      header: t("账号"),
      cell: ({ row }) => (
        <span className="lease-account-cell" title={row.original.account}>
          {row.original.account || "-"}
        </span>
      ),
    },
    {
      id: "node",
      header: t("节点"),
      cell: ({ row }) => {
        const lease = row.original;
        return (
          <span className="lease-node-cell" title={lease.node_tag || lease.node_hash}>
            <strong>{lease.node_tag || "-"}</strong>
            <small>{lease.node_hash || "-"}</small>
          </span>
        );
      },
    },
    {
      accessorKey: "egress_ip",
      header: t("出口 IP"),
      cell: ({ row }) => row.original.egress_ip || "-",
    },
    {
      accessorKey: "expiry",
      header: t("过期时间"),
      cell: ({ row }) => formatDateTime(row.original.expiry),
    },
    {
      accessorKey: "last_accessed",
      header: t("最后访问"),
      cell: ({ row }) => formatDateTime(row.original.last_accessed),
    },
    {
      id: "actions",
      header: t("操作"),
      cell: ({ row }) => {
        const lease = row.original;
        const releasing = releaseLeaseMutation.isPending && releaseLeaseMutation.variables?.account === lease.account;
        return (
          <div className="lease-row-actions" onClick={(event) => event.stopPropagation()}>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => void handleReleaseLease(lease)}
              disabled={releasing || clearLeasesMutation.isPending}
              title={t("释放租约")}
              aria-label={t("释放账号 {{account}} 的租约", { account: lease.account })}
              style={{ color: "var(--delete-btn-color, #c27070)" }}
            >
              <Trash2 size={14} />
            </Button>
          </div>
        );
      },
    },
  ];

  const stickyTTL = platform ? formatGoDuration(platform.sticky_ttl, t("默认")) : t("默认");
  const regionCount = platform?.region_filters.length ?? 0;
  const regexCount = platform?.regex_filters.length ?? 0;
  const deleteDisabled = !platform || platform.id === ZERO_UUID || deleteMutation.isPending;

  return (
    <section className="platform-page platform-detail-page">
      <header className="module-header">
        <div>
          <h2>{t("平台详情")}</h2>
          <p className="module-description">{t("调整当前平台策略，并执行维护操作。")}</p>
        </div>
        <div className="platform-detail-toolbar">
          <Button variant="secondary" size="sm" onClick={() => navigate("/platforms")}>
            <ArrowLeft size={16} />
            {t("返回列表")}
          </Button>
          <Button variant="secondary" size="sm" onClick={() => platformQuery.refetch()} disabled={!platformId || platformQuery.isFetching}>
            <RefreshCw size={16} className={platformQuery.isFetching ? "spin" : undefined} />
            {t("刷新")}
          </Button>
        </div>
      </header>

      <ToastContainer toasts={toasts} onDismiss={dismissToast} />

      {!platformId ? (
        <div className="callout callout-error">
          <AlertTriangle size={14} />
          <span>{t("平台 ID 缺失，无法加载详情。")}</span>
        </div>
      ) : null}

      {platformQuery.isError && !platform ? (
        <div className="callout callout-error">
          <AlertTriangle size={14} />
          <span>{formatApiErrorMessage(platformQuery.error, t)}</span>
        </div>
      ) : null}

      {platformQuery.isLoading && !platform ? (
        <Card className="platform-cards-container">
          <p className="muted">{t("正在加载平台详情...")}</p>
        </Card>
      ) : null}

      {platform ? (
        <>
          <Card className="platform-directory-card platform-detail-header-card">
            <div className="platform-detail-header-main">
              <div>
                <h3>{platform.name}</h3>
                <p>{platform.id}</p>
              </div>
              <div className="platform-detail-header-meta">
                <Badge variant={platform.id === ZERO_UUID ? "warning" : "success"}>
                  {platform.id === ZERO_UUID ? t("内置平台") : t("自定义平台")}
                </Badge>
                <span>{t("更新于 {{time}}", { time: formatRelativeTime(platform.updated_at) })}</span>
              </div>
            </div>
            <div className="platform-detail-header-footer">
              <div className="platform-tile-facts">
                <span className="platform-fact">
                  <span>{t("区域")}</span>
                  <strong>{regionCount}</strong>
                </span>
                <span className="platform-fact">
                  <span>{t("正则")}</span>
                  <strong>{regexCount}</strong>
                </span>
                <span className="platform-fact">
                  <span>{t("租约时长")}</span>
                  <strong>{stickyTTL}</strong>
                </span>
                <span className="platform-fact">
                  <span>{t("策略")}</span>
                  <strong>{t(allocationPolicyLabel[platform.allocation_policy])}</strong>
                </span>
                <span className="platform-fact">
                  <span>{t("未命中策略")}</span>
                  <strong>{t(missActionLabel[platform.reverse_proxy_miss_action])}</strong>
                </span>
                <span className="platform-fact">
                  <span>{t("空账号行为")}</span>
                  <strong>{t(emptyAccountBehaviorLabel[platform.reverse_proxy_empty_account_behavior])}</strong>
                </span>
                <span className="platform-fact">
                  <span>{t("请求失败熔断")}</span>
                  <strong>{platform.passive_circuit_breaker_disabled ? t("已关闭") : t("已开启")}</strong>
                </span>
                {currentFixedIP ? (
                  <span className="platform-fact">
                    <span>{t("固定出口 IP")}</span>
                    <strong>
                      {currentFixedIP}
                      {currentFixedFallbackActive ? ` (${t("已回退")})` : ""}
                    </strong>
                  </span>
                ) : null}
              </div>
            </div>
          </Card>

          <Card className="platform-cards-container platform-detail-main-card">
            <div className="segmented-control platform-detail-tabs" role="tablist" aria-label={t("平台详情板块")}>
              {DETAIL_TABS.map((tab) => {
                const selected = activeTab === tab.key;
                return (
                  <button
                    key={tab.key}
                    id={`platform-tab-${tab.key}`}
                    type="button"
                    role="tab"
                    aria-selected={selected}
                    aria-controls={`platform-tabpanel-${tab.key}`}
                    className="segmented-control-option platform-detail-tab"
                    title={t(tab.hint)}
                    onClick={() => setActiveTab(tab.key)}
                  >
                    <span>{t(tab.label)}</span>
                  </button>
                );
              })}
            </div>

            {activeTab === "monitor" ? (
              <div
                id="platform-tabpanel-monitor"
                role="tabpanel"
                aria-labelledby="platform-tab-monitor"
                className="platform-detail-panel"
              >
                <PlatformMonitorPanel platform={platform} />
              </div>
            ) : null}

            {activeTab === "access" ? (
              <div
                id="platform-tabpanel-access"
                role="tabpanel"
                aria-labelledby="platform-tab-access"
                className="platform-detail-panel"
              >
                <PlatformAccessPanel platformName={platform.name} />
              </div>
            ) : null}

            {activeTab === "config" ? (
              <section
                id="platform-tabpanel-config"
                role="tabpanel"
                aria-labelledby="platform-tab-config"
                className="platform-detail-tabpanel"
              >
                <div className="platform-drawer-section-head">
                  <h4>{t("平台配置")}</h4>
                  <p>{t("修改过滤策略与路由策略后点击保存。")}</p>
                </div>

                <form className="form-grid platform-config-form" onSubmit={onEditSubmit}>
                  <div className="field-group">
                    <label className="field-label" htmlFor="detail-edit-name">
                      {t("名称")}
                    </label>
                    <Input id="detail-edit-name" invalid={Boolean(editForm.formState.errors.name)} {...editForm.register("name")} />
                    {editForm.formState.errors.name?.message ? (
                      <p className="field-error">{t(editForm.formState.errors.name.message)}</p>
                    ) : null}
                    <p className="muted" style={{ marginTop: 4, fontSize: 12 }}>
                      {t(platformNameRuleHint)}
                    </p>
                  </div>

                  <div className="field-group">
                    <label className="field-label" htmlFor="detail-edit-sticky">
                      {t("租约保持时长")}
                    </label>
                    <Input
                      id="detail-edit-sticky"
                      placeholder={t("例如 168h")}
                      invalid={Boolean(editForm.formState.errors.sticky_ttl)}
                      {...editForm.register("sticky_ttl")}
                    />
                  </div>

                  <div className="field-group">
                    <label className="field-label" htmlFor="detail-edit-miss-action">
                      {t("反向代理账号解析出错策略")}
                    </label>
                    <Select id="detail-edit-miss-action" {...editForm.register("reverse_proxy_miss_action")}>
                      {missActions.map((item) => (
                        <option key={item} value={item}>
                          {t(missActionLabel[item])}
                        </option>
                      ))}
                    </Select>
                  </div>

                  <div className="field-group">
                    <label className="field-label" htmlFor="detail-edit-policy">
                      {t("节点分配策略")}
                    </label>
                    <Select id="detail-edit-policy" {...editForm.register("allocation_policy")}>
                      {allocationPolicies.map((item) => (
                        <option key={item} value={item}>
                          {t(allocationPolicyLabel[item])}
                        </option>
                      ))}
                    </Select>
                  </div>

                  <div className="field-group">
                    <label className="field-label" htmlFor="detail-edit-passive-circuit-breaker" style={{ visibility: "hidden" }}>
                      {t("禁用请求失败熔断")}
                    </label>
                    <div className="subscription-switch-item">
                      <label className="subscription-switch-label" htmlFor="detail-edit-passive-circuit-breaker">
                        <span>{t("禁用请求失败熔断")}</span>
                        <span
                          className="subscription-info-icon"
                          title={t("开启后，此平台的代理请求失败不会增加节点熔断计数；主动探测不受影响。")}
                          aria-label={t("开启后，此平台的代理请求失败不会增加节点熔断计数；主动探测不受影响。")}
                          tabIndex={0}
                        >
                          <Info size={13} />
                        </span>
                      </label>
                      <Switch id="detail-edit-passive-circuit-breaker" {...editForm.register("passive_circuit_breaker_disabled")} />
                    </div>
                  </div>

                  <div className="field-group">
                    <label className="field-label" htmlFor="detail-edit-empty-account-behavior">
                      {t("反向代理账号为空行为")}
                    </label>
                    <Select id="detail-edit-empty-account-behavior" {...editForm.register("reverse_proxy_empty_account_behavior")}>
                      {emptyAccountBehaviors.map((item) => (
                        <option key={item} value={item}>
                          {t(emptyAccountBehaviorLabel[item])}
                        </option>
                      ))}
                    </Select>
                  </div>

                  <div className="field-group">
                    <label
                      className="field-label"
                      htmlFor="detail-edit-fixed-egress-ip"
                      style={{ display: "inline-flex", alignItems: "center", gap: 6 }}
                    >
                      <span>{t("固定出口 IP")}</span>
                      {currentFixedIP && currentFixedFallbackActive ? (
                        <Badge variant="danger">{t("已回退")}</Badge>
                      ) : null}
                    </label>
                    <SearchableSelect
                      id="detail-edit-fixed-egress-ip"
                      value={fixedIPInput}
                      allowClear
                      clearLabel={t("不固定（使用全部可用节点）")}
                      placeholder={t("不固定（使用全部可用节点）")}
                      searchPlaceholder={t("搜索候选出口 IP 或地区代码")}
                      emptyText={t("无匹配项")}
                      options={[
                        ...(currentFixedIP && !candidateEgressIPs.some((item) => item.egress_ip === currentFixedIP)
                          ? [
                              {
                                value: currentFixedIP,
                                label: `${currentFixedIP} (${t("当前已固定 · 暂无可用节点")})`,
                                keywords: currentFixedIP,
                              },
                            ]
                          : []),
                        ...candidateEgressIPs.map((item) => {
                          const regionUpper = (item.region || "").toUpperCase();
                          const flag =
                            regionUpper.length === 2 && /^[A-Z]{2}$/.test(regionUpper)
                              ? String.fromCodePoint(...[...regionUpper].map((c) => c.charCodeAt(0) + 127397)) + " "
                              : "";
                          return {
                            value: item.egress_ip,
                            label: `${flag}${item.egress_ip}${regionUpper ? ` [${regionUpper}]` : ""} · ${t("{{count}} 个节点", { count: item.node_count })}`,
                            keywords: `${item.egress_ip} ${regionUpper}`,
                          };
                        }),
                      ]}
                      onChange={(next) => setFixedIPInput(next)}
                    />
                    <p className="muted" style={{ marginTop: 4, fontSize: 12 }}>
                      {t("可选。留空则按平台全部可用节点正常分配；切换或清空后点击保存生效并自动释放旧租约。")}
                    </p>
                  </div>

                  <div className="field-group">
                    <label className="field-label" htmlFor="detail-edit-fixed-egress-fallback" style={{ visibility: "hidden" }}>
                      {t("固定 IP 失效时自动切换")}
                    </label>
                    <div className="subscription-switch-item">
                      <label className="subscription-switch-label" htmlFor="detail-edit-fixed-egress-fallback">
                        <span>{t("固定 IP 失效时自动切换")}</span>
                        <span
                          className="subscription-info-icon"
                          title={t("开启后，当固定出口 IP 对应的全部节点不可用时，自动切换到下一个健康出口 IP 并锁定为新的唯一出口（不再切回旧 IP）。")}
                          aria-label={t("开启后，当固定出口 IP 对应的全部节点不可用时，自动切换到下一个健康出口 IP 并锁定为新的唯一出口（不再切回旧 IP）。")}
                          tabIndex={0}
                        >
                          <Info size={13} />
                        </span>
                      </label>
                      <Switch
                        id="detail-edit-fixed-egress-fallback"
                        checked={fixedIPFallback}
                        onChange={(e) => setFixedIPFallback(e.target.checked)}
                      />
                    </div>
                  </div>

                  <div
                    className={`account-headers-collapse ${detailEmptyAccountBehavior === "FIXED_HEADER" ? "account-headers-collapse-open" : ""}`}
                    aria-hidden={detailEmptyAccountBehavior !== "FIXED_HEADER"}
                  >
                    <div className="field-group">
                      <label className="field-label" htmlFor="detail-edit-fixed-account-header">
                        {t("用于提取 Account 的 Headers（每行一个）")}
                      </label>
                      <Textarea
                        id="detail-edit-fixed-account-header"
                        rows={4}
                        placeholder={t("每行一个，例如 Authorization 或 X-Account-Id")}
                        {...editForm.register("reverse_proxy_fixed_account_header")}
                      />
                      {editForm.formState.errors.reverse_proxy_fixed_account_header?.message ? (
                        <p className="field-error">{t(editForm.formState.errors.reverse_proxy_fixed_account_header.message)}</p>
                      ) : null}
                    </div>
                  </div>

                  <div className="field-group">
                    <label className="field-label" htmlFor="detail-edit-regex">
                      {t("节点名正则过滤规则")}
                    </label>
                    <Textarea
                      id="detail-edit-regex"
                      rows={6}
                      placeholder={t("每行一条正则表达式，例如：\n\n香港\n日本\n*专线\n!过期\n!失效\n\n表示：选择【香港】或【日本】的【专线】节点，并排除包含【过期】或【失效】的节点。")}
                      {...editForm.register("regex_filters_text")}
                    />
                    <div className="muted" style={{ marginTop: 4, fontSize: 12 }}>
                      <div>{t("普通正则表达式表示满足其一，* 开头表示必须包含，! 开头表示排除。")}</div>
                      <div>{t("技巧：^<订阅名>/ 可筛选来自该订阅的节点。")}</div>
                    </div>
                  </div>

                  <div className="field-group">
                    <label className="field-label" htmlFor="detail-edit-region">
                      {t("地区过滤规则")}
                    </label>
                    <Textarea
                      id="detail-edit-region"
                      rows={6}
                      placeholder={t("每行一条，如 hk / us / !hk")}
                      {...editForm.register("region_filters_text")}
                    />
                    <p className="muted" style={{ marginTop: 4, fontSize: 12 }}>
                      {t("支持反选：以 ! 开头可排除地区（如 !hk）。可与正选混用，最终结果为“先正选再排除”。")}
                    </p>
                  </div>

                  <div className="platform-config-actions">
                    <Button type="submit" disabled={updateMutation.isPending}>
                      {updateMutation.isPending ? t("保存中...") : t("保存配置")}
                    </Button>
                  </div>
                </form>
              </section>
            ) : null}

            {activeTab === "ops" ? (
              <div
                id="platform-tabpanel-ops"
                role="tabpanel"
                aria-labelledby="platform-tab-ops"
                className="platform-detail-tabpanel platform-ops-tabpanel"
              >
                <section className="platform-ops-section">
                  <div className="platform-drawer-section-head">
                    <h4>{t("运维操作")}</h4>
                    <p>{t("以下操作会直接作用于当前平台，请谨慎执行。")}</p>
                  </div>

                  <div className="platform-ops-list">
                    <div className="platform-op-item">
                      <div className="platform-op-copy">
                        <h5>{t("重置为默认配置")}</h5>
                        <p className="platform-op-hint">{t("恢复默认设置，并覆盖当前修改。")}</p>
                      </div>
                      <Button variant="secondary" onClick={() => void resetMutation.mutateAsync()} disabled={resetMutation.isPending}>
                        {resetMutation.isPending ? t("重置中...") : t("重置为默认配置")}
                      </Button>
                    </div>

                    <div className="platform-op-item">
                      <div className="platform-op-copy">
                        <h5>{t("清除所有租约")}</h5>
                        <p className="platform-op-hint">{t("立即清除当前平台的全部租约，下次请求将重新分配出口。")}</p>
                      </div>
                      <Button variant="danger" onClick={() => void handleClearAllLeases()} disabled={clearLeasesMutation.isPending}>
                        {clearLeasesMutation.isPending ? t("清除中...") : t("清除所有租约")}
                      </Button>
                    </div>

                    <div className="platform-op-item">
                      <div className="platform-op-copy">
                        <h5>{t("删除平台")}</h5>
                        <p className="platform-op-hint">{t("永久删除当前平台及其配置，操作不可撤销。")}</p>
                      </div>
                      <Button variant="danger" onClick={() => void handleDelete()} disabled={deleteDisabled}>
                        {deleteMutation.isPending ? t("删除中...") : t("删除平台")}
                      </Button>
                    </div>
                  </div>
                </section>

                <section id={LEASE_MANAGEMENT_ANCHOR} className="platform-lease-section">
                  <div className="platform-drawer-section-head platform-lease-head">
                    <div className="platform-lease-heading">
                      <h4>{t("租约管理")}</h4>
                      <p>{t("查看当前平台的租约绑定，并按账号释放单个租约。")}</p>
                    </div>
                    <div className="platform-lease-toolbar">
                      <label className="search-box platform-lease-search" htmlFor="platform-lease-search">
                        <Search size={16} />
                        <Input
                          id="platform-lease-search"
                          type="search"
                          placeholder={t("搜索账号")}
                          aria-label={t("搜索账号")}
                          value={leaseSearch}
                          onChange={(event) => setLeaseSearch(event.target.value)}
                        />
                      </label>
                      <Button
                        variant="secondary"
                        size="sm"
                        onClick={() => void leaseQuery.refetch()}
                        disabled={leaseQuery.isFetching}
                      >
                        <RefreshCw size={16} className={leaseQuery.isFetching ? "spin" : undefined} />
                        {t("刷新")}
                      </Button>
                    </div>
                  </div>

                  {leaseQuery.isLoading || isLeasePageTransitioning ? <p className="muted">{t("正在加载租约数据...")}</p> : null}

                  {leaseQuery.isError ? (
                    <div className="callout callout-error">
                      <AlertTriangle size={14} />
                      <span>{formatApiErrorMessage(leaseQuery.error, t)}</span>
                    </div>
                  ) : null}

                  {!leaseQuery.isLoading && !leaseQuery.isError && !isLeasePageTransitioning && !visibleLeases.length ? (
                    <div className="empty-box">
                      <Sparkles size={16} />
                      <p>{debouncedLeaseSearch ? t("没有匹配的租约") : t("当前平台暂无租约")}</p>
                    </div>
                  ) : null}

                  {visibleLeases.length ? (
                    <DataTable
                      data={visibleLeases}
                      columns={leaseColumns}
                      getRowId={(lease) => lease.account}
                      className="data-table-leases"
                      wrapClassName="platform-lease-table-wrap"
                    />
                  ) : null}

                  <OffsetPagination
                    page={leasePage}
                    totalPages={leaseTotalPages}
                    totalItems={leasesPage.total}
                    pageSize={leasePageSize}
                    pageSizeOptions={LEASE_PAGE_SIZE_OPTIONS}
                    disabled={isLeasePageTransitioning}
                    onPageChange={setLeasePage}
                    onPageSizeChange={changeLeasePageSize}
                  />
                </section>
              </div>
            ) : null}
          </Card>
        </>
      ) : null}
    </section>
  );
}
