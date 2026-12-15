// Go handlers check len(body.Password), which counts UTF-8 bytes. A native
// minlength would reject valid passwords because it counts UTF-16 code units.
export const MIN_PASSWORD_BYTES = 12;
export const MAX_SETUP_BYTES = 1024;

export function passwordBytes(value: string) {
  return new TextEncoder().encode(value).length;
}
