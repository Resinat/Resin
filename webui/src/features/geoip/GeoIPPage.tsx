import { useMutation, useQuery } from "@tanstack/react-query";
import { AlertTriangle, ArrowDownToLine, Database, RefreshCw, Search, Sparkles } from "lucide-react";
import { useMemo, useState } from "react";
import { Badge } from "../../components/ui/Badge";
import { Button } from "../../components/ui/Button";
import { Card } from "../../components/ui/Card";
import { Input } from "../../components/ui/Input";
import { ToastContainer } from "../../components/ui/Toast";
import { useToast } from "../../hooks/useToast";
import { useI18n } from "../../i18n";
import { formatApiErrorMessage } from "../../lib/error-message";
import { formatDateTime } from "../../lib/time";
import { getRegionName } from "../nodes/regions";
import {
  getBlocklistsStatus,
  getOpenASNStatus,
  getResidentialASNStatus,
  refreshBlocklistsNow,
  refreshOpenASNNow,
  refreshResidentialASNNow,
} from "../blockedIPs/api";
import { getGeoIPStatus, lookupIP, updateGeoIPNow } from "./api";
import type { GeoIPLookupResult } from "./types";

function getFlagEmoji(countryCode: string) {
  if (!countryCode || countryCode.length !== 2) return "";
  const codePoints = countryCode
    .toUpperCase()
    .split("")
    .map((char) => 127397 + char.charCodeAt(0));
  return String.fromCodePoint(...codePoints);
}

function statusVariant(hasValue: boolean): "success" | "warning" {
  return hasValue ? "success" : "warning";
}

export function GeoIPPage() {
  const { t } = useI18n();
  const [singleIP, setSingleIP] = useState("");
  const [singleResult, setSingleResult] = useState<GeoIPLookupResult | null>(null);
  const { toasts, showToast, dismissToast } = useToast();

  const statusQuery = useQuery({
    queryKey: ["geoip-status"],
    queryFn: getGeoIPStatus,
    refetchInterval: 60_000,
  });

  const blocklistsQuery = useQuery({
    queryKey: ["risk-blocklists-status"],
    queryFn: getBlocklistsStatus,
    refetchInterval: 60_000,
  });

  const updateBlocklistsMutation = useMutation({
    mutationFn: refreshBlocklistsNow,
    onSuccess: async () => {
      await blocklistsQuery.refetch();
      showToast("success", t("开源黑名单库更新完成"));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const openASNQuery = useQuery({
    queryKey: ["risk-openasn-status"],
    queryFn: getOpenASNStatus,
    refetchInterval: 60_000,
  });

  const updateOpenASNMutation = useMutation({
    mutationFn: refreshOpenASNNow,
    onSuccess: async () => {
      await openASNQuery.refetch();
      showToast("success", t("OpenASN 离线分类库更新完成"));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const resASNQuery = useQuery({
    queryKey: ["risk-residential-asn-status"],
    queryFn: getResidentialASNStatus,
    refetchInterval: 60_000,
  });

  const updateResASNMutation = useMutation({
    mutationFn: refreshResidentialASNNow,
    onSuccess: async () => {
      await resASNQuery.refetch();
      showToast("success", t("家宽 ASN 白名单库更新完成"));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const lookupMutation = useMutation({
    mutationFn: async () => {
      const ip = singleIP.trim();
      if (!ip) {
        throw new Error(t("请输入 IP 地址"));
      }
      return lookupIP(ip);
    },
    onSuccess: (result) => {
      setSingleResult(result);
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const updateMutation = useMutation({
    mutationFn: updateGeoIPNow,
    onSuccess: async () => {
      await statusQuery.refetch();
      showToast("success", t("GeoIP 数据库更新任务已执行"));
    },
    onError: (error) => {
      showToast("error", formatApiErrorMessage(error, t));
    },
  });

  const status = statusQuery.data;
  const hasDBTime = Boolean(status?.db_mtime);
  const hasNextSchedule = Boolean(status?.next_scheduled_update);

  const singleRegion = useMemo(() => {
    if (!singleResult || !singleResult.region) {
      return t("（空）");
    }
    const code = singleResult.region.toUpperCase();
    const name = getRegionName(code);
    if (!name) {
      return code;
    }
    const emoji = getFlagEmoji(code);
    return `${emoji} ${code} ${name}`;
  }, [singleResult, t]);

  return (
    <section className="geoip-page">
      <header className="module-header">
        <div>
          <h2>{t("资源")}</h2>
          <p className="module-description">{t("查询 IP 所在地区，并维护 GeoIP 数据库。")}</p>
        </div>
      </header>

      <ToastContainer toasts={toasts} onDismiss={dismissToast} />

      <Card className="platform-cards-container platform-directory-card" style={{ display: "flex", flexDirection: "column", gap: "1rem" }}>
        <div className="list-card-header">
          <div>
            <h3>GeoIP</h3>
            <p>{t("可查看数据库状态并进行 IP 查询。")}</p>
          </div>
          <Button variant="secondary" size="sm" onClick={() => void statusQuery.refetch()} disabled={statusQuery.isFetching}>
            <RefreshCw size={16} className={statusQuery.isFetching ? "spin" : undefined} />
            {t("刷新")}
          </Button>
        </div>

        <div className="geoip-layout">
          <Card className="geoip-status-card">
            <div className="detail-header">
              <div>
                <h3>{t("数据库状态")}</h3>
                <p>{t("当前加载时间与下一次计划更新时间")}</p>
              </div>
              <Database size={16} />
            </div>

            {statusQuery.isError ? (
              <div className="callout callout-error">
                <AlertTriangle size={14} />
                <span>{formatApiErrorMessage(statusQuery.error, t)}</span>
              </div>
            ) : null}

            <div className="geoip-status-grid">
              <div className="geoip-kv">
                <span>{t("数据库更新时间")}</span>
                <p>{hasDBTime ? formatDateTime(status?.db_mtime || "") : "-"}</p>
              </div>
              <div className="geoip-kv">
                <span>{t("下次计划更新")}</span>
                <p>{hasNextSchedule ? formatDateTime(status?.next_scheduled_update || "") : "-"}</p>
              </div>
            </div>

            <div className="geoip-actions">
              <Badge variant={statusVariant(hasDBTime)}>
                {hasDBTime ? t("数据库已加载") : t("数据库未加载")}
              </Badge>
              <Button size="sm" variant="secondary" onClick={() => void updateMutation.mutateAsync()} disabled={updateMutation.isPending}>
                <ArrowDownToLine size={14} className={updateMutation.isPending ? "spin" : undefined} />
                {updateMutation.isPending ? t("更新中...") : t("立即更新")}
              </Button>
            </div>
          </Card>

          <Card className="geoip-single-card">
            <div className="detail-header">
              <div>
                <h3>{t("单 IP 查询")}</h3>
                <p>{t("输入 IP 后点击查询。")}</p>
              </div>
            </div>

            <div className="form-grid single-column" style={{ marginTop: "16px", marginBottom: "16px" }}>
              <div className="field-group">
                <div style={{ display: "flex", gap: "8px" }}>
                  <Input
                    id="geoip-single-ip"
                    placeholder={t("输入 IP 地址例如 8.8.8.8")}
                    value={singleIP}
                    onChange={(event) => setSingleIP(event.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault();
                        void lookupMutation.mutateAsync();
                      }
                    }}
                  />
                  <Button
                    variant="secondary"
                    onClick={() => void lookupMutation.mutateAsync()}
                    disabled={lookupMutation.isPending}
                    style={{ padding: "0 12px" }}
                    title={t("查询")}
                  >
                    <Search size={16} className={lookupMutation.isPending ? "spin" : undefined} />
                  </Button>
                </div>
              </div>
            </div>

            {singleResult ? (
              <div className="geoip-result">
                <div>
                  <span>IP</span>
                  <p>{singleResult.ip}</p>
                </div>
                <div>
                  <span>{t("区域")}</span>
                  <p>{singleRegion}</p>
                </div>
              </div>
            ) : (
              <div className="empty-box">
                <Sparkles size={16} />
                <p>{t("输入 IP 执行查询")}</p>
              </div>
            )}
          </Card>
        </div>
      </Card>

      <Card
        className="platform-cards-container platform-directory-card"
        style={{ display: "flex", flexDirection: "column", gap: "1rem", marginTop: "1rem" }}
      >
        <div className="list-card-header">
          <div>
            <h3>{t("开源黑名单 IP 库")}</h3>
            <p>{t("用于高风险 IP 秒级检测的公开 IP/CIDR 威胁与代理名单，每日自动更新。")}</p>
          </div>
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void blocklistsQuery.refetch()}
            disabled={blocklistsQuery.isFetching}
          >
            <RefreshCw size={16} className={blocklistsQuery.isFetching ? "spin" : undefined} />
            {t("刷新")}
          </Button>
        </div>

        <div className="geoip-layout">
          <Card className="geoip-status-card">
            <div className="detail-header">
              <div>
                <h3>{t("黑名单库状态")}</h3>
                <p>{t("当前加载时间、条目规模与下次自动更新时间")}</p>
              </div>
              <Database size={16} />
            </div>

            {blocklistsQuery.isError ? (
              <div className="callout callout-error">
                <AlertTriangle size={14} />
                <span>{formatApiErrorMessage(blocklistsQuery.error, t)}</span>
              </div>
            ) : null}

            <div className="geoip-status-grid">
              <div className="geoip-kv">
                <span>{t("库更新时间")}</span>
                <p>{blocklistsQuery.data?.refreshed_at ? formatDateTime(blocklistsQuery.data.refreshed_at) : "-"}</p>
              </div>
              <div className="geoip-kv">
                <span>{t("下次计划更新")}</span>
                <p>
                  {blocklistsQuery.data?.next_scheduled_update
                    ? formatDateTime(blocklistsQuery.data.next_scheduled_update)
                    : "-"}
                </p>
              </div>
              <div className="geoip-kv">
                <span>{t("已加载数据源")}</span>
                <p>
                  {blocklistsQuery.data?.loaded_feeds ?? 0} / {blocklistsQuery.data?.total_feeds ?? 0}
                </p>
              </div>
              <div className="geoip-kv">
                <span>{t("收录条目")}</span>
                <p>
                  {(blocklistsQuery.data?.ip_count ?? 0).toLocaleString()} IP ·{" "}
                  {(blocklistsQuery.data?.cidr_count ?? 0).toLocaleString()} CIDR
                </p>
              </div>
            </div>

            <div className="geoip-actions">
              <Badge variant={statusVariant(Boolean(blocklistsQuery.data?.loaded))}>
                {blocklistsQuery.data?.loaded ? t("黑名单库已加载") : t("尚未加载（首次扫描或点击更新时拉取）")}
              </Badge>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => void updateBlocklistsMutation.mutateAsync()}
                disabled={updateBlocklistsMutation.isPending}
              >
                <ArrowDownToLine size={14} className={updateBlocklistsMutation.isPending ? "spin" : undefined} />
                {updateBlocklistsMutation.isPending ? t("更新中...") : t("立即更新")}
              </Button>
            </div>
          </Card>

          <Card className="geoip-single-card">
            <div className="detail-header">
              <div>
                <h3>{t("数据源明细")}</h3>
                <p>{t("各开源威胁/代理名单的加载状态与条目数")}</p>
              </div>
            </div>

            <div style={{ display: "flex", flexDirection: "column", gap: 8, marginTop: 12 }}>
              {(blocklistsQuery.data?.feeds ?? []).map((feed) => (
                <div
                  key={feed.name}
                  style={{
                    display: "flex",
                    alignItems: "center",
                    justifyContent: "space-between",
                    gap: 8,
                    padding: "8px 10px",
                    borderRadius: 10,
                    border: "1px solid var(--border)",
                    background: "var(--surface-strong)",
                    fontSize: 13,
                  }}
                >
                  <div style={{ minWidth: 0 }}>
                    <div style={{ fontWeight: 600 }}>{feed.name}</div>
                    {feed.error ? (
                      <div className="muted" style={{ fontSize: 11, color: "#b42318" }}>
                        {feed.error}
                      </div>
                    ) : null}
                  </div>
                  <div style={{ display: "inline-flex", alignItems: "center", gap: 6, flexShrink: 0 }}>
                    {feed.loaded ? (
                      <span className="muted" style={{ fontSize: 12 }}>
                        {feed.ips > 0 ? `${feed.ips.toLocaleString()} IP` : ""}
                        {feed.ips > 0 && feed.cidrs > 0 ? " · " : ""}
                        {feed.cidrs > 0 ? `${feed.cidrs.toLocaleString()} CIDR` : ""}
                      </span>
                    ) : null}
                    <Badge variant={feed.loaded ? "success" : feed.error ? "danger" : "neutral"}>
                      {feed.loaded ? t("已加载") : feed.error ? t("失败") : t("待拉取")}
                    </Badge>
                  </div>
                </div>
              ))}
            </div>
          </Card>
        </div>
      </Card>

      <Card
        className="platform-cards-container platform-directory-card"
        style={{ display: "flex", flexDirection: "column", gap: "1rem", marginTop: "1rem" }}
      >
        <div className="list-card-header">
          <div>
            <h3>{t("OpenASN 离线分类库")}</h3>
            <p>{t("本地 0ms 识别出口 IP 归属类型（住宅家宽 / 移动网络 / 机房 / VPN），无需消耗外部 API 额度。")}</p>
          </div>
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void openASNQuery.refetch()}
            disabled={openASNQuery.isFetching}
          >
            <RefreshCw size={16} className={openASNQuery.isFetching ? "spin" : undefined} />
            {t("刷新")}
          </Button>
        </div>

        <Card className="geoip-status-card">
          <div className="detail-header">
            <div>
              <h3>{t("OpenASN MMDB 状态")}</h3>
              <p>{t("磁盘映射读取，几乎不占内存，文件约 13 MB")}</p>
            </div>
            <Database size={16} />
          </div>

          {openASNQuery.data?.last_error ? (
            <div className="callout callout-error">
              <AlertTriangle size={14} />
              <span>{openASNQuery.data.last_error}</span>
            </div>
          ) : null}

          <div className="geoip-status-grid">
            <div className="geoip-kv">
              <span>{t("库更新时间")}</span>
              <p>{openASNQuery.data?.db_mtime ? formatDateTime(openASNQuery.data.db_mtime) : "-"}</p>
            </div>
            <div className="geoip-kv">
              <span>{t("下次计划更新")}</span>
              <p>
                {openASNQuery.data?.next_scheduled_update
                  ? formatDateTime(openASNQuery.data.next_scheduled_update)
                  : "-"}
              </p>
            </div>
            <div className="geoip-kv">
              <span>{t("文件大小")}</span>
              <p>
                {openASNQuery.data?.file_size_bytes
                  ? `${(openASNQuery.data.file_size_bytes / (1024 * 1024)).toFixed(2)} MB`
                  : "-"}
              </p>
            </div>
          </div>

          <div className="geoip-actions">
            <Badge variant={statusVariant(Boolean(openASNQuery.data?.loaded))}>
              {openASNQuery.data?.loaded ? t("数据库已加载") : t("尚未下载（点击右侧立即更新下载）")}
            </Badge>
            <Button
              size="sm"
              variant="secondary"
              onClick={() => void updateOpenASNMutation.mutateAsync()}
              disabled={updateOpenASNMutation.isPending}
            >
              <ArrowDownToLine size={14} className={updateOpenASNMutation.isPending ? "spin" : undefined} />
              {updateOpenASNMutation.isPending ? t("更新中...") : t("立即更新")}
            </Button>
          </div>
        </Card>
      </Card>

      <Card
        className="platform-cards-container platform-directory-card"
        style={{ display: "flex", flexDirection: "column", gap: "1rem", marginTop: "1rem" }}
      >
        <div className="list-card-header">
          <div>
            <h3>{t("家宽 ASN 白名单库")}</h3>
            <p>
              {t("自动拉取开源 residential-asn-dataset（剔除卫星与云机房）并与内置精选家宽 ASN 合并，每日自动更新并落盘缓存。")}
            </p>
          </div>
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void resASNQuery.refetch()}
            disabled={resASNQuery.isFetching}
          >
            <RefreshCw size={16} className={resASNQuery.isFetching ? "spin" : undefined} />
            {t("刷新")}
          </Button>
        </div>

        <Card className="geoip-status-card">
          <div className="detail-header">
            <div>
              <h3>{t("家宽 ASN 库状态")}</h3>
              <p>{t("用于家宽判断与 OpenASN 精准核验")}</p>
            </div>
            <Database size={16} />
          </div>

          {resASNQuery.data?.last_error ? (
            <div className="callout callout-error">
              <AlertTriangle size={14} />
              <span>{resASNQuery.data.last_error}</span>
            </div>
          ) : null}

          <div className="geoip-status-grid">
            <div className="geoip-kv">
              <span>{t("库更新时间")}</span>
              <p>{resASNQuery.data?.refreshed_at ? formatDateTime(resASNQuery.data.refreshed_at) : t("内置基线")}</p>
            </div>
            <div className="geoip-kv">
              <span>{t("下次计划更新")}</span>
              <p>
                {resASNQuery.data?.next_scheduled_update
                  ? formatDateTime(resASNQuery.data.next_scheduled_update)
                  : "-"}
              </p>
            </div>
            <div className="geoip-kv">
              <span>{t("覆盖规模")}</span>
              <p>
                {resASNQuery.data?.country_count ?? 0} {t("国")} ·{" "}
                {(resASNQuery.data?.asn_count ?? 0).toLocaleString()} ASN
              </p>
            </div>
            <div className="geoip-kv">
              <span>{t("数据来源")}</span>
              <p>{resASNQuery.data?.source || "-"}</p>
            </div>
          </div>

          <div className="geoip-actions">
            <Badge variant={statusVariant(Boolean(resASNQuery.data?.loaded))}>
              {resASNQuery.data?.loaded ? t("白名单库已加载") : t("尚未加载")}
            </Badge>
            <Button
              size="sm"
              variant="secondary"
              onClick={() => void updateResASNMutation.mutateAsync()}
              disabled={updateResASNMutation.isPending}
            >
              <ArrowDownToLine size={14} className={updateResASNMutation.isPending ? "spin" : undefined} />
              {updateResASNMutation.isPending ? t("更新中...") : t("立即更新")}
            </Button>
          </div>
        </Card>
      </Card>
    </section>
  );
}
