import { useTranslation } from "react-i18next";
import type { TorBridgeActivity, TorStatus as Status } from "../api";
import { fmtStamp } from "../format";
import { Badge, Button, cn } from "../ui";

export function TorStatus({ status, error, busy, refresh, verified }: {
  status?: Status;
  error: string;
  busy: boolean;
  refresh: () => void;
  verified: boolean;
}) {
  const { t } = useTranslation();
  const state = status?.state;
  const running = state === "ready" || state === "running";
  const progress = !error && (running || state === "installing")
    ? status?.bootstrap ?? status?.diagnostics?.bootstrap : undefined;
  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        {status?.mode && !error && <Badge>{status.mode === "webtunnel" ? "WebTunnel" : t("inb.torDirect")}</Badge>}
        <span role="status" className={cn("min-w-32 flex-1 text-sm", (error || state === "failed") && "text-danger")}>
          {error || (state ? t(`inb.torStatus.${running ? "running" : state}`) : t("common.loading"))}
        </span>
        <Button size="sm" variant="light" color="gray" disabled={busy} onClick={refresh}>
          {t("common.refresh")}
        </Button>
      </div>
      {!!status?.lock_pid && (
        <p role="status" className={status?.lock_paused ? "text-sm text-danger" : "text-xs text-ink-muted"}>
          {t(status?.lock_paused ? "inb.torDiag.paused" : "inb.torDiag.locked", { pid: status?.lock_pid })}
        </p>
      )}
      {progress != null && progress >= 0 && (
        <label className="flex items-center gap-2 text-xs">
          {t("inb.torBootstrap")} {progress}%
          <progress className="h-2 min-w-0 flex-1 accent-brand-600" value={progress} max={100} />
        </label>
      )}
      {!error && status?.diagnosing ? (
        <p role="status" className="text-xs text-ink-muted">{t("inb.torDiag.running")}</p>
      ) : !error && running && (
        <p role="status" className={verified ? "text-xs text-success" : "text-xs text-ink-muted"}>
          {t(verified ? "inb.torStatus.ready" : "inb.torDiag.exit.failed")}
        </p>
      )}
      {!error && status?.mode === "webtunnel" && status.bridge_activity && (
        <BridgeActivity activity={status.bridge_activity} />
      )}
      <p className="text-xs text-ink-muted">{t("inb.torHint")}</p>
    </>
  );
}

function BridgeActivity({ activity }: { activity: TorBridgeActivity }) {
  const { t } = useTranslation();
  if (!activity.available) {
    return <p className="text-xs text-ink-muted">{t("inb.torActivity.unavailable")}</p>;
  }
  const { active, in_use, last_used_at, switched_at, failures } = activity;
  return (
    <div className="space-y-1 text-xs text-ink-muted">
      {in_use?.length ? (
        <p className="text-ink">
          {t("inb.torActivity.inUse")} · <bdi dir="ltr">{in_use.join(", ")}</bdi>
        </p>
      ) : active ? (
        <p>{t("inb.torActivity.idle")}</p>
      ) : null}
      {active ? (
        <p>
          {t("inb.torActivity.last", { number: active })}
          {!!last_used_at && <> · <bdi>{fmtStamp(last_used_at)}</bdi></>}
        </p>
      ) : !in_use?.length ? (
        <p>{t("inb.torActivity.none")}</p>
      ) : null}
      {!!switched_at && <p>{t("inb.torActivity.switched")} · <bdi>{fmtStamp(switched_at)}</bdi></p>}
      {!!failures?.length && (
        <details>
          <summary className="cursor-pointer text-ink">{t("inb.torActivity.history")} ({failures.length})</summary>
          <ol className="mt-1 max-h-40 space-y-1 overflow-y-auto">
            {failures.map((item, index) => (
              // Multiple identical events can occur in the same second. Rows have no local state.
              // biome-ignore lint/suspicious/noArrayIndexKey: events have no distinct id
              <li key={index} className="flex flex-wrap justify-between gap-x-2">
                <span>
                  {t("inb.torDiag.bridge", { number: item.bridge })} ·{" "}
                  {t(item.reason === "disconnected" ? "inb.torActivity.disconnected" : "inb.torActivity.failed")}
                </span>
                <bdi>{fmtStamp(item.at)}</bdi>
              </li>
            ))}
          </ol>
        </details>
      )}
    </div>
  );
}
