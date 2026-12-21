import { useTranslation } from "react-i18next";
import { Switch, Textarea } from "../ui";

// The server validates addresses, hostnames and ports. Catch pasted command blocks
// and incomplete bridges before asking the operator to confirm a host-wide change.
export function validBridges(lines: string[]) {
  const format = /^(?:Bridge\s+)?webtunnel\s+(?:\[[a-fA-F0-9:]+\]|[\d.]+):\d{1,5}\s+[a-fA-F0-9]{40}\s+url=https:\/\/[^/\s]+\/\S+(?:\s+ver=\d+\.\d+\.\d+)?$/;
  return lines.length > 0 && lines.length <= 16 && lines.join("\n").length <= 32768 &&
    lines.every((line) => line.length <= 2048 && format.test(line));
}

export function TorBridges({
  active, busy, editBridges, replaceOnly, manual, bridges, invalid, onToggle, setBridges,
}: {
  active: boolean;
  busy: boolean;
  editBridges: boolean;
  replaceOnly: boolean;
  manual: boolean;
  bridges: string;
  invalid: boolean;
  onToggle: (enabled: boolean) => void;
  setBridges: (value: string) => void;
}) {
  const { t } = useTranslation();
  return (
    <>
      <label className="flex items-center justify-between gap-3 text-sm">
        {t(active ? "inb.torReplace" : "inb.torUseBridges")}
        <Switch
          checked={editBridges}
          disabled={busy}
          onChange={onToggle}
        />
      </label>
      {editBridges && (
        <>
          <a className="self-start text-xs text-accent underline" href="https://bridges.torproject.org/"
            target="_blank" rel="noreferrer">{t("inb.torGetBridges")}</a>
          <p className="text-xs text-ink-muted">{t(replaceOnly ? "inb.torDiag.replaceHint" : "inb.torRepo")}</p>
          {!manual && (
            <div spellCheck={false} translate="no" className="[&_textarea]:[direction:ltr]">
              <Textarea
                label={t("inb.torBridges")}
                value={bridges}
                onChange={setBridges}
                mono
                placeholder="webtunnel [IPv6]:443 … url=https://… ver=0.0.7"
              />
              {invalid && bridges.trim() && (
                <p className="mt-1 text-xs text-danger">{t("inb.torInvalidBridges")}</p>
              )}
            </div>
          )}
        </>
      )}
    </>
  );
}
