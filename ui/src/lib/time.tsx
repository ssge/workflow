import { createContext, useContext, useId, useMemo, useState, type ReactNode } from 'react';
import { Switch } from '@/components/ui/switch';

// API timestamps are RFC 3339 UTC. Views show them in the browser's locale and
// time zone, name that zone once, and operator views can reveal the exact UTC.
const UTCContext = createContext<{ utc: boolean; setUTC: (value: boolean) => void }>({ utc: false, setUTC: () => {} });

export function UTCProvider({ children }: { children: ReactNode }) {
  const [utc, setUTC] = useState(false);
  const value = useMemo(() => ({ utc, setUTC }), [utc]);
  return <UTCContext.Provider value={value}>{children}</UTCContext.Provider>;
}

export const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const locales = typeof navigator === 'undefined' ? undefined : [...navigator.languages];
const minutes = new Intl.DateTimeFormat(locales, { timeZone: localZone, dateStyle: 'medium', timeStyle: 'short' });
const seconds = new Intl.DateTimeFormat(locales, { timeZone: localZone, dateStyle: 'medium', timeStyle: 'medium' });

export function Time({ value, empty = '—', withSeconds = false }: { value: string | null | undefined; empty?: string; withSeconds?: boolean }) {
  const { utc } = useContext(UTCContext);
  if (!value) return <>{empty}</>;
  const date = new Date(value);
  const text = utc || Number.isNaN(date.getTime()) ? value : (withSeconds ? seconds : minutes).format(date);
  return <time dateTime={value} title={utc ? undefined : value}>{text}</time>;
}

export function ZoneName() {
  const { utc } = useContext(UTCContext);
  return <>{utc ? 'UTC' : localZone}</>;
}

// "Times shown in <zone>" plus, on operator screens, the exact-UTC switch.
export function ZoneHint({ exactToggle = false, prefix = 'Times shown in' }: { exactToggle?: boolean; prefix?: string }) {
  const { utc, setUTC } = useContext(UTCContext);
  const id = useId();
  return (
    <p className="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-muted-foreground">
      <span>{prefix} <ZoneName /></span>
      {exactToggle && (
        <span className="inline-flex items-center gap-2">
          <Switch id={id} size="sm" checked={utc} onCheckedChange={setUTC} />
          <label htmlFor={id}>Show exact UTC</label>
        </span>
      )}
    </p>
  );
}

// Local calendar day bounds as UTC instants; a day can be 23 or 25 hours long.
export function localDayBounds(now: Date): { from: string; before: string } {
  const start = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const next = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);
  return { from: start.toISOString(), before: next.toISOString() };
}
