import { useTranslation } from "react-i18next";
import type { TorDiagnostics as Report } from "../api";
import { fmtStamp } from "../format";
import { Button, cn } from "../ui";

export function TorDiagnostics({ active, busy, diagnose, result }: {
  active: boolean;
  busy: boolean;
  diagnose: () => void;
  result?: Report;
}) {
  const { t } = useTranslation();
  return (
    <>
      <Button className="self-start" size="sm" variant="light" disabled={busy} onClick={diagnose}>
        {t("inb.torDiag.run")}
      </Button>
      <p className="text-xs text-ink-muted">{t(active ? "inb.torDiag.notice" : "inb.torDiag.direct")}</p>
      {result && <TorResults result={result} />}
    </>
  );
}

function TorResults({ result }: { result: Report }) {
  const { t } = useTranslation();
  const elapsed = (ms?: number) => ms != null ? ` · ${t("reach.probeOk", { ms })}` : "";
  return (
    <div className="space-y-1.5 rounded-lg border border-gray-200 p-2 text-xs" aria-live="polite">
      {!!result.checked_at && (
        <p className="text-ink-muted">{t("inb.torDiag.checked", { time: fmtStamp(result.checked_at) })}</p>
      )}
      {result.exit && (
        <p className={result.exit === "ok" ? "text-emerald-600" : "text-danger"}>
          {t(`inb.torDiag.exit.${result.exit}`)}{" "}
          <bdi dir="ltr" className="break-all font-mono">{result.exit_ip}</bdi>
          {elapsed(result.latency_ms)}
        </p>
      )}
      {result.apparmor && (
        <p className={cn(result.apparmor === "exec" ? "text-danger" :
          ["mountinfo", "denied"].includes(result.apparmor) && "text-amber-600")}>
          {t(`inb.torDiag.apparmor.${result.apparmor}`)}
        </p>
      )}
      {!!result.bridges?.length && (
        <ol className="space-y-1">
          {result.bridges.map((bridge, index) => {
            const label = t("inb.torDiag.bridge", { number: index + 1 });
            return (
              <li key={label} className="flex flex-wrap justify-between gap-x-2">
                <span>{label}</span>
                <span className={bridge.state === "ok" ? "text-emerald-600" : "text-danger"}>
                  {t(`inb.torDiag.probe.${bridge.state}`)}{elapsed(bridge.latency_ms)}
                </span>
              </li>
            );
          })}
        </ol>
      )}
    </div>
  );
}
