// Retry-After can be delta seconds or an HTTP date. Large delays must not
// overflow the browser timer and cause an immediate retry.
export function retryAfterMs(header: string | null, minimum: number): number {
  const value = header?.trim();
  const ms = !value ? 0 : /^\d+$/.test(value) ? Number(value) * 1_000 : Date.parse(value) - Date.now();
  return Math.min(2_147_483_647, Math.max(minimum, Number.isNaN(ms) ? 0 : ms));
}
