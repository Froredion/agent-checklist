import { isComputer } from './device';
import { supabase } from './supabase';

/** What my_billing returns (migrations 20261105020000, 20261112000000, 20261203010000): the user's seat, today's free
 * alerts, the
 * free tier's computer and phone limits (null with a seat) and organizations. */
export type Billing = {
  has_seat: boolean;
  email_on: boolean;
  free_used: number;
  free_limit: number;
  /** 'day' since 20261203010000 (250 a day); missing before, when it was 1,000 a month. */
  free_period?: 'day' | 'month';
  /** When the free alerts start again (the next midnight UTC; the first of the month before 20261203010000). */
  free_resets_at?: string;
  machine_limit?: number | null;
  phone_limit?: number | null;
  orgs: { id: string; name: string; personal: boolean; role: string; has_seat: boolean; paid: boolean }[];
};

export async function loadBilling(): Promise<{ data: Billing | null; error: string | null }> {
  const { data, error } = await supabase.rpc('my_billing');
  return { data: (data as Billing | null) ?? null, error: error?.message ?? null };
}

export function freeLeft(b: Billing): number {
  return Math.max(0, b.free_limit - b.free_used);
}

/** "today" or "this month": the period the free alerts are counted over. */
export function freePeriod(b: Billing): string {
  return b.free_period === 'month' ? 'this month' : 'today';
}

/** When the free alerts start again: "4:00 PM" (local time) for a daily count, "Dec 1" for a monthly one. */
export function freeResetDay(b: Billing): string {
  const at = b.free_resets_at ? new Date(b.free_resets_at) : null;
  if (!at) return b.free_period === 'month' ? 'next month' : 'tomorrow';
  if (b.free_period !== 'month') return at.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
  return at.toLocaleDateString(undefined, { month: 'short', day: 'numeric', timeZone: 'UTC' });
}

/** "at 4:00 PM" or "on Dec 1". */
function freeResetPhrase(b: Billing): string {
  return `${b.free_period === 'month' ? 'on' : 'at'} ${freeResetDay(b)}`;
}

/** Whether a free account already has as many computers or phones as it may (Free: 1 of each). */
export function atLimit(b: Billing | null, kind: 'machine' | 'phone', count: number): boolean {
  const limit = kind === 'machine' ? b?.machine_limit : b?.phone_limit;
  return b != null && !b.has_seat && limit != null && count >= limit;
}

/** Where seats are bought. Only the computer (browser or desktop app) says so or links there: the phone apps may say
 * alerts are paused, never where to pay (App Store 3.1.3(f), Play's payments policy; docs/PLAN.md §10). */
export const billingUrl = 'https://agent-ping.com/billing';

/** Below this many free alerts left, the alert list says they're running out. */
export const lowFreeAlerts = 20;

/** What to do about running out, for text after "You've used today's free alerts" or "12 left". On a
 * computer: a team's owner or admin can give themselves one of its seats, a member can ask for one, and anyone can buy
 * one of their own ("Just me" on the billing page). On a phone, only asking an admin, which isn't a purchase. */
export function seatHint(b: Billing, paused: boolean): string {
  const teams = b.orgs.filter((o) => !o.personal);
  const admin = teams.some((o) => o.role === 'owner' || o.role === 'admin');
  if (!isComputer) {
    if (teams.length > 0 && !admin) return 'Ask your team’s admin for a seat.';
    return paused ? `They start again ${freeResetPhrase(b)}, or once you have a seat.` : '';
  }
  if (admin) return 'Give yourself one of your team’s seats, or buy one.';
  if (teams.length > 0) return 'Ask your team’s admin for a seat, or get one of your own.';
  return paused ? `They start again ${freeResetPhrase(b)}, or get a seat now.` : 'Get a seat to keep them coming.';
}

/** The Plan row in Settings. Nothing about where to pay on the phone (see billingUrl). */
export function planText(b: Billing): { title: string; detail: string } {
  if (b.has_seat) {
    const org = b.orgs.find((o) => o.has_seat && o.paid);
    return { title: 'Paid seat', detail: org && !org.personal ? `From ${org.name}` : 'Unlimited alerts' };
  }
  const left = freeLeft(b);
  if (left === 0) {
    return { title: 'Free alerts used up', detail: `Paused until ${freeResetDay(b)}, or until you have a seat.` };
  }
  return {
    title: 'Free',
    detail: `${left.toLocaleString()} of ${b.free_limit.toLocaleString()} alerts left ${freePeriod(b)} · push only`,
  };
}
