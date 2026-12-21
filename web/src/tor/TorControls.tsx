import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { diagnoseTor, getTorStatus, installTor, type TorStatus as Status } from "../api";
import { errMessage, notifyError } from "../notify";
import { Button, Code, useConfirm } from "../ui";
import { TorBridges, validBridges } from "./TorBridges";
import { TorDiagnostics } from "./TorDiagnostics";
import { TorStatus } from "./TorStatus";

const VERIFICATION_TTL_SECONDS = 10 * 60;

export type TorCheck = "unverified" | "ready" | "waiting" | "draft";

export function TorControls({
  serverId, name, onCheck,
}: {
  serverId: number;
  name: string;
  onCheck?: (check: TorCheck) => void;
}) {
  const { t } = useTranslation();
  const { confirm, confirmNode } = useConfirm();
  const [status, setStatus] = useState<Status>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [bridgeAction, setBridgeAction] = useState<"preserve" | "replace" | "requested">("preserve");
  const [bridges, setBridges] = useState("");
  const state = status?.state;
  const waiting = state === "pending" || state === "installing" || !!status?.diagnosing;
  const locked = !!status?.lock_pid;
  // Older agents only report state. New agents also timestamp exit checks.
  const checkedAt = status?.verified_at ?? status?.diagnostics?.checked_at;
  const [expiredAt, setExpiredAt] = useState<number>();
  useEffect(() => {
    if (!checkedAt) return;
    const remaining = (checkedAt + VERIFICATION_TTL_SECONDS) * 1000 - Date.now();
    const timer = window.setTimeout(() => setExpiredAt(checkedAt), Math.max(0, remaining));
    return () => window.clearTimeout(timer);
  }, [checkedAt]);
  const fresh = checkedAt == null || (expiredAt !== checkedAt && checkedAt + VERIFICATION_TTL_SECONDS > Date.now() / 1000);
  const verified = state === "ready" && fresh && !waiting && !locked && !error &&
    (!status?.diagnostics?.exit || status.diagnostics.exit === "ok");
  const canDiagnose = status?.diagnostics_supported && !!status.mode && !waiting;
  const active = status?.mode === "webtunnel";
  // Forget submitted addresses, retaining only enough context to offer the
  // correct manual command if the host rolls back or goes offline.
  const editBridges = bridgeAction === "replace" ||
    (bridgeAction === "requested" && !waiting && state !== "ready" && state !== "running");
  const replaceOnly = editBridges && active && !!status?.diagnostics_supported;
  const lines = bridges.split("\n").map((line) => line.trim()).filter(Boolean);
  const invalid = editBridges && !validBridges(lines);
  const command = editBridges ? status?.webtunnel_command : status?.install_command;
  const manual = !!status && (["unsupported", "offline", "unknown", "external"].includes(status.state) ||
    (editBridges && !status.webtunnel_supported));
  const check: TorCheck = (waiting && !error) || busy ? "waiting" : bridges.trim() ? "draft" :
    !editBridges && verified ? "ready" : "unverified";

  useEffect(() => {
    onCheck?.(check);
    return () => onCheck?.("unverified");
  }, [check, onCheck]);

  const refresh = useCallback(async () => {
    setBusy(true);
    try {
      setStatus(await getTorStatus(serverId));
      setError("");
    } catch (e) {
      setError(errMessage(e));
    } finally {
      setBusy(false);
    }
  }, [serverId]);

  useEffect(() => { void refresh(); }, [refresh]);
  useEffect(() => {
    if (busy || (!waiting && !locked && state !== "running" && state !== "ready")) return;
    const timer = window.setTimeout(refresh, waiting || locked ? 5000 : 15000);
    return () => window.clearTimeout(timer);
  }, [busy, locked, refresh, state, waiting]);

  const diagnose = async () => {
    if (!canDiagnose || busy) return;
    setBusy(true);
    try {
      setStatus(await diagnoseTor(serverId));
      setError("");
    } catch (e) {
      setError(errMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const action = t(replaceOnly ? "inb.torDiag.replace" : editBridges ? "inb.torApplyBridges" :
    state === "running" || state === "ready" ? "inb.torVerify" : "inb.torInstall");
  const install = async () => {
    if (invalid || manual || busy || waiting || locked) return;
    setBusy(true);
    try {
      const confirmed = await confirm({
        title: action,
        body: t(replaceOnly ? "inb.torDiag.confirm" : editBridges ? "inb.torBridgeConfirm" : "inb.torConfirm", { name }),
        confirmLabel: action,
      });
      if (!confirmed) return;
      const next = await installTor(serverId, editBridges ? lines.join("\n") : undefined, replaceOnly);
      setStatus(next);
      if (next.state === "installing" || next.state === "pending") {
        setBridges("");
        setBridgeAction(editBridges ? "requested" : "preserve");
      }
    } catch (e) {
      notifyError(errMessage(e));
      await refresh();
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex min-w-0 flex-col gap-2 rounded-lg border border-gray-200 p-3">
      <TorStatus status={status} error={error} busy={busy} refresh={refresh} verified={verified} />
      {canDiagnose && (
        <TorDiagnostics
          active={active}
          busy={busy || !!error}
          diagnose={diagnose}
          result={error || (status.diagnostics?.exit === "ok" && !verified) ? undefined : status.diagnostics}
        />
      )}
      {status && (!waiting || error) && (
        <>
          <TorBridges
            active={active}
            busy={busy}
            editBridges={editBridges}
            replaceOnly={replaceOnly}
            manual={manual}
            bridges={bridges}
            invalid={invalid}
            setBridges={setBridges}
            onToggle={(enabled) => {
              setBridgeAction(enabled ? "replace" : "preserve");
              if (!enabled) setBridges("");
            }}
          />
          {!error && !manual && (
            <Button className="self-start max-w-full" size="sm" disabled={busy || invalid || locked} onClick={install}>
              {action}
            </Button>
          )}
          {command && (
            <details className="text-sm" open={manual || state === "failed"}>
              <summary className="cursor-pointer">{t("inb.torManual")}</summary>
              <p className="my-2 text-xs text-ink-muted">{t("inb.torManualHint", { name })}</p>
              {editBridges && <p className="mb-2 text-xs text-ink-muted">{t("inb.torBridgeManual")}</p>}
              <Code block copy className="max-h-48 overflow-y-auto">{command}</Code>
              {status.webtunnel_supported && (
                <>
                  <p className="my-2 text-xs text-ink-muted">{t("inb.torCheckOnly")}</p>
                  <Code block copy>sudo /usr/local/bin/rospanel tor check</Code>
                </>
              )}
            </details>
          )}
        </>
      )}
      {confirmNode}
    </div>
  );
}
