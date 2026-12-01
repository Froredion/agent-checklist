// Narrow service-role access to Supabase through PostgREST. Only the Worker holds the secret key, and it only calls
// the security-definer RPCs and the few table writes listed in docs/PLAN.md §6.

export interface SupabaseEnv {
  SUPABASE_URL?: string;
  SUPABASE_SECRET_KEY?: string;
}

export class SupabaseError extends Error {
  constructor(readonly status: number, readonly body: string) {
    super(`supabase ${status}: ${body.slice(0, 200)}`);
  }
}

export function supabaseConfigured(env: SupabaseEnv): boolean {
  return Boolean(env.SUPABASE_URL && env.SUPABASE_SECRET_KEY);
}

export async function rpc<T>(env: SupabaseEnv, fn: string, args: Record<string, unknown>): Promise<T> {
  return request<T>(env, "POST", `rpc/${fn}`, args);
}

export async function insert(env: SupabaseEnv, table: string, row: Record<string, unknown>): Promise<void> {
  await request(env, "POST", table, row, { prefer: "return=minimal" });
}

export async function patch(env: SupabaseEnv, table: string, filter: string, values: Record<string, unknown>)
  : Promise<number> {
  const rows = await request<unknown[]>(env, "PATCH", `${table}?${filter}`, values,
    { prefer: "return=representation" });
  return rows.length;
}

async function request<T>(env: SupabaseEnv, method: string, path: string, body: unknown,
  extra: Record<string, string> = {}): Promise<T> {
  const res = await fetch(`${env.SUPABASE_URL}/rest/v1/${path}`, {
    method,
    headers: { apikey: env.SUPABASE_SECRET_KEY!, "content-type": "application/json", ...extra },
    body: JSON.stringify(body),
  });
  const text = await res.text();
  if (!res.ok) throw new SupabaseError(res.status, text);
  return (text ? JSON.parse(text) : null) as T;
}
